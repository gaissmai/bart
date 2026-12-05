// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

// Package oracle is a fast reference for the tests with real routes.
//
// The tests with real routing tables (a million tier1 prefixes, 100.000
// queries) need a reference that is obviously correct and fast. The golden
// model in internal/tests/golden is obviously correct, but it scans all
// prefixes for every query: far too slow for these sizes. The oracle
// answers the same questions with a few map lookups per query, using two
// simple facts about prefixes.
//
// Fact 1: the candidates for a longest prefix match are known in advance.
//
// An IPv4 address is covered by at most one prefix of each length, the
// address masked to that length:
//
//	10.1.2.3 is covered by 10.1.2.3/32, 10.1.2.2/31, 10.1.2.0/30, ...,
//	10.0.0.0/8, ..., 0.0.0.0/0
//
// 33 candidates for IPv4, 129 for IPv6. So instead of searching the stored
// prefixes, the oracle looks up the candidates in a map, from the longest
// to the shortest. The first one found is the longest match. That costs at
// most 33 or 129 map lookups, independent of the size of the table.
//
// The same works for a prefix query q: a stored prefix covers all of q if
// it is q masked to the same or a shorter length. So the candidates are
// q masked to q.Bits(), q.Bits()-1, ..., 0. Longer prefixes can't cover
// all of q. Collecting all hits instead of the first gives the supernets,
// already ordered from the longest to the shortest.
//
// Fact 2: the subnets of a prefix are neighbors in sorted order.
//
// Sorted by address and then by length (the canonical CIDR order), all
// prefixes inside q form one block: they start at the address of q and end
// with the last address of q. Example, sorted:
//
//	10.0.0.0/8       a supernet of the query 10.1.0.0/16
//	10.1.0.0/16      the query itself, if stored
//	10.1.2.0/24      a subnet
//	10.1.3.0/24      a subnet
//	10.2.0.0/16      after the block: not inside 10.1.0.0/16
//
// So a binary search finds the first prefix with an address >= q.Addr(),
// then the oracle reads on while q contains the address. One detail: a
// prefix with the same address but shorter than q (10.1.0.0/15 for the
// query 10.1.0.0/16) is sorted into the block, but it is a supernet. So
// only prefixes with at least q.Bits() bits are kept.
//
// Two prefixes overlap if and only if one covers the other: q overlaps the
// table if a stored prefix covers q (fact 1) or q covers a stored prefix
// (fact 2).
package oracle

import (
	"maps"
	"net/netip"
	"slices"
	"sort"

	"github.com/gaissmai/bart/internal/tests/golden"
)

// PV is a prefix with its value.
type PV struct {
	Pfx netip.Prefix
	Val int
}

// Table holds the prefixes in a map for fact 1 and, built on demand, in a
// sorted slice for fact 2. The zero value is not usable, see New.
type Table struct {
	m      map[netip.Prefix]int
	sorted []netip.Prefix // nil until needed, reset on every change
}

// New returns an oracle with the given prefixes and their values,
// routes may be nil.
func New(routes map[netip.Prefix]int) *Table {
	m := maps.Clone(routes)
	if m == nil {
		m = map[netip.Prefix]int{}
	}
	return &Table{m: m}
}

// Insert adds or updates pfx, it must be masked.
func (o *Table) Insert(pfx netip.Prefix, val int) {
	o.m[pfx] = val
	o.sorted = nil
}

// Delete removes pfx, it must be masked.
func (o *Table) Delete(pfx netip.Prefix) {
	delete(o.m, pfx)
	o.sorted = nil
}

// Size returns the number of IPv4 and of IPv6 prefixes.
func (o *Table) Size() (n4, n6 int) {
	for pfx := range o.m {
		if pfx.Addr().Is4() {
			n4++
		} else {
			n6++
		}
	}
	return n4, n6
}

// Lookup is the longest prefix match for ip, by fact 1: the candidates
// ip/32, ip/31, ..., ip/0 (or /128 down to /0), the first stored one wins.
func (o *Table) Lookup(ip netip.Addr) (lpm netip.Prefix, val int, ok bool) {
	return o.longestFrom(ip, ip.BitLen())
}

// LookupPrefix is the longest stored prefix covering all of q, by fact 1:
// the candidates start at the length of q, longer ones can't cover q.
func (o *Table) LookupPrefix(q netip.Prefix) (lpm netip.Prefix, val int, ok bool) {
	q = q.Masked()
	return o.longestFrom(q.Addr(), q.Bits())
}

// longestFrom tries the candidates ip masked to bits, bits-1, ..., 0 and
// returns the first stored one.
func (o *Table) longestFrom(ip netip.Addr, bits int) (lpm netip.Prefix, val int, ok bool) {
	for ; bits >= 0; bits-- {
		cand, _ := ip.Prefix(bits) // ip masked to bits
		if v, found := o.m[cand]; found {
			return cand, v, true
		}
	}
	return lpm, val, false
}

// Supernets returns all stored prefixes covering all of q, the longest
// first: all hits of the candidates of LookupPrefix.
func (o *Table) Supernets(q netip.Prefix) (out []PV) {
	q = q.Masked()
	for bits := q.Bits(); bits >= 0; bits-- {
		cand, _ := q.Addr().Prefix(bits)
		if v, found := o.m[cand]; found {
			out = append(out, PV{cand, v})
		}
	}
	return out
}

// Parent returns the longest stored strict supernet of pfx, the prefix
// under which pfx is shown in a tree diagram: the candidates of
// LookupPrefix without pfx itself.
func (o *Table) Parent(pfx netip.Prefix) (netip.Prefix, bool) {
	if pfx.Bits() == 0 {
		return netip.Prefix{}, false // the default route has no supernet
	}
	lpm, _, ok := o.longestFrom(pfx.Addr(), pfx.Bits()-1)
	return lpm, ok
}

// sortedPrefixes returns the prefixes in canonical CIDR order, IPv4 before
// IPv6, built once after a change.
func (o *Table) sortedPrefixes() []netip.Prefix {
	if o.sorted == nil {
		o.sorted = slices.SortedFunc(maps.Keys(o.m), golden.CmpPrefix)
	}
	return o.sorted
}

// subnetStart returns the index of the first prefix in the sorted slice
// whose address is >= the address of q, fact 2: from there on the prefixes
// inside q form one contiguous block. IPv4 and IPv6 don't mix, Addr.Compare
// sorts all IPv4 addresses before all IPv6 ones.
func (o *Table) subnetStart(q netip.Prefix) (sorted []netip.Prefix, i int) {
	sorted = o.sortedPrefixes()
	i = sort.Search(len(sorted), func(i int) bool {
		return sorted[i].Addr().Compare(q.Addr()) >= 0
	})
	return sorted, i
}

// Subnets returns all stored prefixes inside q, in CIDR order, by fact 2:
// a binary search to the address of q, then the block of prefixes whose
// address lies in q, without the shorter ones with the same address.
func (o *Table) Subnets(q netip.Prefix) (out []PV) {
	q = q.Masked()
	sorted, i := o.subnetStart(q)
	for ; i < len(sorted) && q.Contains(sorted[i].Addr()); i++ {
		if p := sorted[i]; p.Bits() >= q.Bits() {
			out = append(out, PV{p, o.m[p]})
		}
	}
	return out
}

// hasSubnet reports whether q covers a stored prefix, like
// len(Subnets(q)) > 0 but it stops at the first one. That matters: for
// short queries such as 0.0.0.0/1 the block holds half of the table.
func (o *Table) hasSubnet(q netip.Prefix) bool {
	q = q.Masked()
	sorted, i := o.subnetStart(q)
	for ; i < len(sorted) && q.Contains(sorted[i].Addr()); i++ {
		if sorted[i].Bits() >= q.Bits() {
			return true
		}
	}
	return false
}

// OverlapsPrefix reports whether a stored prefix overlaps q: one covers
// the other, so a stored prefix covers q (fact 1) or q covers a stored
// prefix (fact 2).
func (o *Table) OverlapsPrefix(q netip.Prefix) bool {
	if _, _, ok := o.LookupPrefix(q); ok {
		return true
	}
	return o.hasSubnet(q)
}

// All returns all prefixes with their values in canonical CIDR order.
func (o *Table) All() []PV {
	out := make([]PV, 0, len(o.m))
	for _, p := range o.sortedPrefixes() {
		out = append(out, PV{p, o.m[p]})
	}
	return out
}
