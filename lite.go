// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"io"
	"iter"
	"net/netip"

	"github.com/gaissmai/bart/internal/nodes"
)

// Lite is a routing table without payload, for IP ACLs (access control
// lists) and other sets of prefixes with plain true/false answers.
//
// Lite is a thin wrapper around Table[struct{}]: the same trie with
// internal path compression, the same performance, with an API without
// values. Use it when the prefixes are all you need.
//
// The zero value is ready to use.
//
// A Lite table must not be copied by value; always pass by pointer.
// Nil pointers as receivers or arguments are forbidden and will panic.
//
// The Lite table is safe for concurrent reads, but concurrent reads and
// writes must be externally synchronized, or use persistent updates: the
// ...Persist methods and transactions ([Lite.Txn]) return a new table and
// leave the receiver unchanged, see Persistent updates in [Table]. Don't
// mix them with the in place updates (Insert, Delete, Modify, Union) on
// tables that share nodes.
//
// IPv4-mapped IPv6 addresses and prefixes, e.g. ::ffff:192.0.2.0/120, are
// IPv6 for the table, they are not unmapped. Unmap them before use if they
// should match IPv4 prefixes.
type Lite struct {
	tbl Table[struct{}]
}

// liteFrom wraps the table t, which is not used afterwards, as Lite.
func liteFrom(t *Table[struct{}]) *Lite {
	l := new(Lite)
	l.tbl.root4, l.tbl.root6 = t.root4, t.root6
	l.tbl.size4, l.tbl.size6 = t.size4, t.size6
	return l
}

// persistResult wraps the result of a persistent operation on l.tbl: l
// itself if nothing changed, otherwise a new Lite.
func (l *Lite) persistResult(t *Table[struct{}]) *Lite {
	if t == &l.tbl {
		return l
	}
	return liteFrom(t)
}

// Insert adds pfx; if it exists, nothing changes. Invalid prefixes are
// ignored. The prefix is canonicalized using pfx.Masked().
func (l *Lite) Insert(pfx netip.Prefix) {
	l.tbl.Insert(pfx, struct{}{})
}

// Delete removes the exact prefix pfx, if it exists. The prefix is
// canonicalized using pfx.Masked().
func (l *Lite) Delete(pfx netip.Prefix) {
	l.tbl.Delete(pfx)
}

// Get reports whether the exact prefix pfx is stored, no longest prefix
// match. The prefix is canonicalized using pfx.Masked().
//
// For longest prefix matches use Contains, LookupPrefix or LookupPrefixLPM.
func (l *Lite) Get(pfx netip.Prefix) bool {
	_, ok := l.tbl.Get(pfx)
	return ok
}

// Contains reports whether any stored prefix covers ip.
func (l *Lite) Contains(ip netip.Addr) bool {
	return l.tbl.Contains(ip)
}

// Lookup is the same as Contains, for symmetry with [Table.Lookup].
func (l *Lite) Lookup(ip netip.Addr) bool {
	return l.tbl.Contains(ip)
}

// LookupPrefix reports whether a stored prefix covers the whole query pfx:
// a stored prefix equal to pfx or a supernet of it, see
// [Table.LookupPrefix].
func (l *Lite) LookupPrefix(pfx netip.Prefix) bool {
	_, ok := l.tbl.LookupPrefix(pfx)
	return ok
}

// LookupPrefixLPM is like LookupPrefix, but also returns the longest stored
// prefix that covers the query pfx, see [Table.LookupPrefixLPM].
func (l *Lite) LookupPrefixLPM(pfx netip.Prefix) (lpmPfx netip.Prefix, ok bool) {
	lpmPfx, _, ok = l.tbl.LookupPrefixLPM(pfx)
	return lpmPfx, ok
}

// Modify inserts or deletes pfx in one descent. The callback gets whether
// pfx exists and returns whether it shall be deleted:
//
//	| exists | del   | result                 |
//	|--------|-------|------------------------|
//	| false  | false | insert                 |
//	| false  | true  | no-op                  |
//	| true   | false | no-op, pfx stays       |
//	| true   | true  | delete                 |
//
// Invalid prefixes are ignored, the callback isn't called. The prefix is
// canonicalized using pfx.Masked().
func (l *Lite) Modify(pfx netip.Prefix, cb func(exists bool) (del bool)) {
	l.tbl.Modify(pfx, liteModifyCallback(cb))
}

// liteModifyCallback adapts the callback of Lite.Modify to the one of
// Table.Modify. An existing prefix that stays and a missing one that is
// deleted are OpKeep: nothing to change, nothing to copy.
func liteModifyCallback(cb func(exists bool) (del bool)) func(struct{}, bool) (struct{}, Op) {
	return func(_ struct{}, exists bool) (struct{}, Op) {
		del := cb(exists)
		switch {
		case exists && del:
			return struct{}{}, OpDelete
		case !exists && !del:
			return struct{}{}, OpStore
		default:
			return struct{}{}, OpKeep
		}
	}
}

// InsertPersist is the persistent Insert: l isn't changed, it returns a new
// table with pfx, sharing all nodes off the path of pfx with l. If pfx is
// invalid, it returns l.
func (l *Lite) InsertPersist(pfx netip.Prefix) *Lite {
	return l.persistResult(l.tbl.InsertPersist(pfx, struct{}{}))
}

// DeletePersist is the persistent Delete. If pfx is invalid or doesn't
// exist, it returns l.
func (l *Lite) DeletePersist(pfx netip.Prefix) *Lite {
	return l.persistResult(l.tbl.DeletePersist(pfx))
}

// ModifyPersist is the persistent Modify. If nothing changes, see the
// table at Modify, it returns l without copying anything.
func (l *Lite) ModifyPersist(pfx netip.Prefix, cb func(exists bool) (del bool)) *Lite {
	pt, _, _ := l.tbl.ModifyPersist(pfx, liteModifyCallback(cb))
	return l.persistResult(pt)
}

// Union inserts all prefixes of o into l, in place.
func (l *Lite) Union(o *Lite) {
	l.tbl.Union(&o.tbl)
}

// UnionPersist is the persistent Union: l isn't changed, it returns a new
// table with all prefixes of l and o. If o is empty, it returns l.
func (l *Lite) UnionPersist(o *Lite) *Lite {
	return l.persistResult(l.tbl.UnionPersist(&o.tbl))
}

// Clone returns a copy of the table that shares nothing with l.
func (l *Lite) Clone() *Lite {
	return liteFrom(l.tbl.Clone())
}

// Equal reports whether l and o hold the same prefixes.
func (l *Lite) Equal(o *Lite) bool {
	return l.tbl.Equal(&o.tbl)
}

// Overlaps reports whether any prefix of l overlaps any prefix of o, see
// [Table.Overlaps].
func (l *Lite) Overlaps(o *Lite) bool {
	return l.tbl.Overlaps(&o.tbl)
}

// Overlaps4 is like [Lite.Overlaps] but only for the IPv4 prefixes.
func (l *Lite) Overlaps4(o *Lite) bool {
	return l.tbl.Overlaps4(&o.tbl)
}

// Overlaps6 is like [Lite.Overlaps] but only for the IPv6 prefixes.
func (l *Lite) Overlaps6(o *Lite) bool {
	return l.tbl.Overlaps6(&o.tbl)
}

// OverlapsPrefix reports whether any stored prefix overlaps the query pfx,
// see [Table.OverlapsPrefix].
func (l *Lite) OverlapsPrefix(pfx netip.Prefix) bool {
	return l.tbl.OverlapsPrefix(pfx)
}

// Supernets returns an iterator over all stored prefixes that cover the
// whole query pfx, the longest first, see [Table.Supernets].
func (l *Lite) Supernets(pfx netip.Prefix) iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.Supernets(pfx))
}

// Subnets returns an iterator over all stored prefixes covered by the query
// pfx, in canonical CIDR order, see [Table.Subnets].
func (l *Lite) Subnets(pfx netip.Prefix) iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.Subnets(pfx))
}

// All returns an iterator over all prefixes, IPv4 first, in no particular
// order. The table must not be modified during the iteration.
func (l *Lite) All() iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.All())
}

// All4 is like [Lite.All] but only for the IPv4 prefixes.
func (l *Lite) All4() iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.All4())
}

// All6 is like [Lite.All] but only for the IPv6 prefixes.
func (l *Lite) All6() iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.All6())
}

// AllSorted returns an iterator over all prefixes, IPv4 first, in canonical
// CIDR order, see [Table.AllSorted].
func (l *Lite) AllSorted() iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.AllSorted())
}

// AllSorted4 is like [Lite.AllSorted] but only for the IPv4 prefixes.
func (l *Lite) AllSorted4() iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.AllSorted4())
}

// AllSorted6 is like [Lite.AllSorted] but only for the IPv6 prefixes.
func (l *Lite) AllSorted6() iter.Seq[netip.Prefix] {
	return dropSeq2(l.tbl.AllSorted6())
}

// Size returns the prefix count.
func (l *Lite) Size() int {
	return l.tbl.Size()
}

// Size4 returns the IPv4 prefix count.
func (l *Lite) Size4() int {
	return l.tbl.Size4()
}

// Size6 returns the IPv6 prefix count.
func (l *Lite) Size6() int {
	return l.tbl.Size6()
}

// Fprint writes a tree diagram of the prefixes to w, see [Table.Fprint].
func (l *Lite) Fprint(w io.Writer) error {
	return l.tbl.Fprint(w)
}

// String returns the tree diagram of Fprint.
func (l *Lite) String() string {
	return l.tbl.String()
}

// Aggregate compresses the table in place to the minimal set of prefixes
// that covers the same addresses:
//
//  1. Overlapping: subnets covered by a stored supernet are removed, e.g.
//     10.1.0.0/16 next to 10.0.0.0/8.
//  2. Adjacent: two sibling prefixes of equal length that together form
//     their parent are replaced by it, e.g. 192.168.0.0/25 and
//     192.168.0.128/25 by 192.168.0.0/24, repeatedly.
//
// Aggregation keeps the results of Contains and Lookup, but not the stored
// prefixes: Get, Size, Subnets and Supernets see the aggregated ones.
//
// Aggregate builds the aggregated trie anew and replaces the content of l
// with it. Other tables that shared nodes with l stay unchanged.
func (l *Lite) Aggregate() {
	for _, is4 := range []bool{true, false} {
		seq := l.tbl.root(is4).AllSorted(is4)
		size := l.tbl.size4
		if !is4 {
			size = l.tbl.size6
		}

		agg := aggregateSorted(seq, size)
		if len(agg) == size {
			continue // nothing to aggregate, keep the trie
		}

		// a fresh trie, built in place: nobody else sees it yet
		root := new(nodes.Node[struct{}])
		for _, pfx := range agg {
			root.Insert(pfx, struct{}{})
		}
		*l.tbl.rootPtr(is4) = root
		if is4 {
			l.tbl.size4 = len(agg)
		} else {
			l.tbl.size6 = len(agg)
		}
	}
}

// aggregateSorted returns the aggregated prefixes of seq, which must be in
// canonical CIDR order, see Lite.Aggregate. size is the number of prefixes
// in seq, the result is often much smaller.
//
// One pass with a stack of disjoint prefixes in CIDR order:
//
//   - In CIDR order a supernet comes before its subnets, and everything
//     between them is inside the supernet as well. So a prefix covered by
//     any kept prefix is covered by the top of the stack: skip it.
//   - Otherwise push it. While the two top prefixes are siblings, replace
//     them by their parent; the parent may again be the sibling of the
//     prefix below.
func aggregateSorted(seq iter.Seq2[netip.Prefix, struct{}], size int) []netip.Prefix {
	// Not the full size: real tables aggregate to a fraction, a full sized
	// buffer would cost more to allocate and clear than growing.
	stack := make([]netip.Prefix, 0, min(size, 4096))
	for pfx := range seq {
		if n := len(stack); n > 0 {
			top := stack[n-1]
			if top.Bits() <= pfx.Bits() && top.Contains(pfx.Addr()) {
				continue // covered
			}
		}

		stack = append(stack, pfx)
		for n := len(stack); n >= 2; n = len(stack) {
			parent, ok := siblingsParent(stack[n-2], stack[n-1])
			if !ok {
				break
			}
			stack[n-2] = parent
			stack = stack[:n-1]
		}
	}
	return stack
}

// siblingsParent returns the parent of a and b if they are the two halves
// of it: same length > 0, same parent, different prefixes.
func siblingsParent(a, b netip.Prefix) (netip.Prefix, bool) {
	bits := a.Bits()
	if bits == 0 || bits != b.Bits() || a == b {
		return netip.Prefix{}, false
	}
	// equal length and different: siblings if b lies in the parent of a
	parent, _ := a.Addr().Prefix(bits - 1)
	return parent, parent.Contains(b.Addr())
}

// dropSeq2 converts a Seq2[netip.Prefix, V] into a Seq[netip.Prefix] by
// discarding the value.
func dropSeq2[T any](seq2 iter.Seq2[netip.Prefix, T]) iter.Seq[netip.Prefix] {
	return func(yield func(netip.Prefix) bool) {
		for pfx := range seq2 {
			if !yield(pfx) {
				return
			}
		}
	}
}

// ---- transactions ----

// LiteTxn is a transaction on a [Lite] table, see [Txn] for the
// semantics: many updates, each node copied at most once, Commit returns
// the new table, the original stays unchanged.
type LiteTxn struct {
	tx *Txn[struct{}]
}

// Txn starts a transaction on l, see [Txn].
func (l *Lite) Txn() *LiteTxn {
	return &LiteTxn{tx: l.tbl.Txn()}
}

// Insert adds pfx, see [Lite.Insert].
func (lt *LiteTxn) Insert(pfx netip.Prefix) {
	lt.tx.Insert(pfx, struct{}{})
}

// Delete removes pfx, see [Lite.Delete].
func (lt *LiteTxn) Delete(pfx netip.Prefix) {
	lt.tx.Delete(pfx)
}

// Contains is [Lite.Contains] on the current state of the transaction.
func (lt *LiteTxn) Contains(ip netip.Addr) bool {
	return lt.tx.Contains(ip)
}

// Get is [Lite.Get] on the current state of the transaction.
func (lt *LiteTxn) Get(pfx netip.Prefix) bool {
	_, ok := lt.tx.Get(pfx)
	return ok
}

// Size returns the prefix count in the current state of the transaction.
func (lt *LiteTxn) Size() int {
	return lt.tx.Size()
}

// Commit ends the transaction and returns the new table. Any further use
// of the transaction panics.
func (lt *LiteTxn) Commit() *Lite {
	return liteFrom(lt.tx.Commit())
}
