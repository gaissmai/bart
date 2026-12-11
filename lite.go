// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"io"
	"iter"
	"net/netip"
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
// mix them with the in place updates (Insert, Delete, Modify, Union,
// Difference) on tables that share nodes, also not for the argument o of
// Union and Difference.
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
	return func(yield func(netip.Prefix) bool) {
		y := dropValue(yield)
		_ = l.tbl.root4.Walk(true, y) && l.tbl.root6.Walk(false, y)
	}
}

// All4 is like [Lite.All] but only for the IPv4 prefixes.
func (l *Lite) All4() iter.Seq[netip.Prefix] {
	return func(yield func(netip.Prefix) bool) {
		l.tbl.root4.Walk(true, dropValue(yield))
	}
}

// All6 is like [Lite.All] but only for the IPv6 prefixes.
func (l *Lite) All6() iter.Seq[netip.Prefix] {
	return func(yield func(netip.Prefix) bool) {
		l.tbl.root6.Walk(false, dropValue(yield))
	}
}

// dropValue adapts the yield of a prefix iterator for nodes.Node.Walk,
// which also passes the (empty) value. Used instead of dropSeq2 where the
// walk is called directly: one call per prefix less, no range loop over
// the Table iterator in between.
func dropValue(yield func(netip.Prefix) bool) func(netip.Prefix, struct{}) bool {
	return func(pfx netip.Prefix, _ struct{}) bool {
		return yield(pfx)
	}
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

// AggregatePersist returns a new table with the minimal set of prefixes
// that covers the same addresses as l; l isn't changed:
//
//  1. Overlapping: subnets covered by a stored supernet are removed, e.g.
//     10.1.0.0/16 next to 10.0.0.0/8.
//  2. Adjacent: two sibling prefixes of equal length that together form
//     their parent are replaced by it, e.g. 192.168.0.0/25 and
//     192.168.0.128/25 by 192.168.0.0/24, repeatedly.
//
// The aggregated table gives the same results for Contains and Lookup as
// l, but not the same stored prefixes: Get, Size, All, Subnets, Supernets,
// LookupPrefix and LookupPrefixLPM see the aggregated ones. It is the
// smallest set of prefixes with the same Contains.
//
// The new table shares all unchanged nodes with l, only the changed ones
// are copied, see AggregatePersist in internal/nodes. If nothing can be
// aggregated, it returns l itself. [Table.AggregatePersist] is the same
// with values: there only prefixes with equal values are merged.
func (l *Lite) AggregatePersist() *Lite {
	root4, size4 := l.tbl.root4.AggregatePersist(true, l.tbl.size4)
	root6, size6 := l.tbl.root6.AggregatePersist(false, l.tbl.size6)
	if root4 == l.tbl.root4 && root6 == l.tbl.root6 {
		return l // nothing to aggregate
	}

	agg := new(Lite)
	agg.tbl.root4, agg.tbl.size4 = root4, size4
	agg.tbl.root6, agg.tbl.size6 = root6, size6
	return agg
}

// Difference removes the addresses of o from l, in place: afterwards l
// contains exactly the addresses it contained before and o doesn't. o
// must not share nodes with l, see [Table.Difference]; see also
// [Lite.DifferencePersist].
func (l *Lite) Difference(o *Lite) {
	l.tbl.Difference(&o.tbl)
}

// DifferencePersist returns a new table that contains exactly the
// addresses contained in l and not in o: for every address ip, the
// result's Contains is l.Contains(ip) && !o.Contains(ip). l and o aren't
// changed. See [Table.DifferencePersist] for how prefixes are split:
//
//	10.0.0.0/8 minus 10.1.0.0/16 =
//	  10.0.0.0/16, 10.2.0.0/15, 10.4.0.0/14, 10.8.0.0/13,
//	  10.16.0.0/12, 10.32.0.0/11, 10.64.0.0/10, 10.128.0.0/9
//
// Use it for access lists, e.g. allowed networks minus denied ones. The
// result is not aggregated, call [Lite.AggregatePersist] for the smallest
// table with the same Contains. The difference of the stored prefixes
// instead, compared exactly, is a loop over o with Delete.
//
// The new table shares all unchanged nodes with l. If no address of l is
// contained in o, it returns l.
func (l *Lite) DifferencePersist(o *Lite) *Lite {
	return l.persistResult(l.tbl.DifferencePersist(&o.tbl))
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
	lt.mustBeValid()
	lt.tx.Insert(pfx, struct{}{})
}

// Delete removes pfx, see [Lite.Delete].
func (lt *LiteTxn) Delete(pfx netip.Prefix) {
	lt.mustBeValid()
	lt.tx.Delete(pfx)
}

// Contains is [Lite.Contains] on the current state of the transaction.
func (lt *LiteTxn) Contains(ip netip.Addr) bool {
	lt.mustBeValid()
	return lt.tx.Contains(ip)
}

// Get is [Lite.Get] on the current state of the transaction.
func (lt *LiteTxn) Get(pfx netip.Prefix) bool {
	lt.mustBeValid()
	_, ok := lt.tx.Get(pfx)
	return ok
}

// Size returns the prefix count in the current state of the transaction.
func (lt *LiteTxn) Size() int {
	lt.mustBeValid()
	return lt.tx.Size()
}

// mustBeValid panics with a clear message for a LiteTxn that was not
// created by Lite.Txn, e.g. the zero value; the Txn inside checks the rest.
func (lt *LiteTxn) mustBeValid() {
	if lt.tx == nil {
		panic("bart: LiteTxn not created by Lite.Txn")
	}
}

// Commit ends the transaction and returns the new table. Any further use
// of the transaction panics.
func (lt *LiteTxn) Commit() *Lite {
	lt.mustBeValid()
	return liteFrom(lt.tx.Commit())
}
