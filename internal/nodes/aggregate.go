// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/bitset"
)

// AggregatePersist returns the root of the aggregated trie below the root
// n and its number of prefixes, see Lite.AggregatePersist in package bart: covered
// prefixes are removed, sibling pairs are merged into their parent,
// repeatedly. n may be nil.
//
// The trie below n is not changed: nodes that change are copied, subtrees
// without changes are shared with the result. If nothing changes at all,
// the result is n itself.
//
// Aggregation is meant for tables without values. A prefix merged from two
// siblings gets the value of the first one.
//
// The algorithm works bottom up, per node at depth d, see aggregateNode:
//
//  1. Prefixes in the prefix table covered by another prefix of the same
//     table are removed: the ART subtree of each prefix, from
//     allot.PfxRoutesLookupTbl.
//  2. Slots covered by a prefix of the table are removed, whatever they
//     hold: the slot range of each prefix, from allot.FringeRoutesLookupTbl.
//  3. The remaining nodes and jump targets in the slots are aggregated
//     recursively. A child that shrinks to a single entry is replaced in its
//     slot by that entry, see lastEntry: this keeps the structure canonical,
//     exactly as after a Delete.
//  4. Two fringes in an aligned pair of slots, octets 2k and 2k+1, are the
//     halves of a prefix of the table: replaced by it.
//  5. Two table prefixes with the indices 2k and 2k+1 are the halves of the
//     prefix with index k: replaced by it, repeatedly, until no aligned pair
//     is left.
//
// Steps 4 and 5 find all pairs of a node at once with
// bitset.BitSet256.AlignedPairs.
//
// The new prefixes of steps 4 and 5 can't be covered by another prefix of
// the table, nor cover one: then their halves would have been removed in
// step 1 or 2 already.
func (n *Node[T]) AggregatePersist(is4 bool) (newRoot *Node[T], size int) {
	if n == nil {
		return nil, 0
	}
	w := writer[T]{persist: true}
	newRoot = w.aggregateNode(n, 0, U128{}, is4)
	return newRoot, newRoot.countPrefixes()
}

// aggregateNode aggregates the node n at depth d with the given base, see
// AggregatePersist. It returns n itself if nothing changes in n or below,
// otherwise a writable copy with the changes.
//
// w must copy every node it makes writable (persistent mode): the caller
// detects a change below by the returned pointer, and only then repairs the
// slot of the kid. In place the pointer never changes, a kid that shrank to
// a single entry would stay in the trie and break the canonical structure.
func (w *writer[T]) aggregateNode(n *Node[T], d int, base U128, is4 bool) *Node[T] {
	if !w.persist {
		panic("logic error, aggregateNode needs a persistent writer")
	}

	// wn is the writable copy of n, made at the first change
	var wn *Node[T]
	mut := func() *Node[T] {
		if wn == nil {
			wn = w.writable(n)
		}
		return wn
	}

	// ---- 1. prefixes covered by another prefix of the table ----
	//
	// In index order a prefix comes before all prefixes of its ART subtree
	// (the index of a parent is half the index of its children). So a
	// prefix not yet marked redundant is a kept one, and marks its subtree.
	// Copies of the bitsets before any change, the loops below iterate
	// them while wn changes.
	pfxSet, slotSet := n.Prefixes.BitSet256, n.Children.BitSet256

	var redundant, slotCover bitset.BitSet256
	for idx, ok := pfxSet.FirstSet(); ok; idx, ok = pfxSet.NextSet(idx + 1) {
		if !redundant.Test(idx) {
			sub := pfxSet.And(&allot.PfxRoutesLookupTbl[idx])
			sub.Clear(idx)
			redundant = redundant.Or(&sub)

			// the slots of a kept prefix, for step 2
			slotCover = slotCover.Or(&allot.FringeRoutesLookupTbl[idx])
		}
		if idx == 255 {
			break
		}
	}
	if !redundant.IsEmpty() {
		mut().Prefixes.DeleteMany(&redundant)
	}

	// ---- 2. slots covered by a prefix of the table ----
	//
	// All in one pass with DeleteMany: a prefix near the top of a dense
	// node covers many slots, deleting them one by one would shift the
	// remaining slots each time.
	covered := slotSet.And(&slotCover)
	if !covered.IsEmpty() {
		mut().Children.DeleteMany(&covered)
	}

	// ---- 3. aggregate the nodes below, repair the slots ----
	//
	// The remaining slots are those of n not covered; iterate a copy of the
	// bitset, the slots of wn change in the loop.
	slots := slotSet.Xor(&covered) // covered is a subset of the slots
	for octet, ok := slots.FirstSet(); ok; octet, ok = slots.NextSet(octet + 1) {
		switch kid := n.Children.MustGet(octet).(type) {
		case *Node[T]:
			kidBase := base.withOctet(d, octet).mask(d + 1)
			if nk := w.aggregateNode(kid, d+1, kidBase, is4); nk != kid {
				mut().Children.InsertAt(octet, aggregatedSlot(nk, d, d+1, kidBase, is4))
			}
		case *Skip[T]:
			if nk := w.aggregateNode(kid.node, kid.depth, kid.base, is4); nk != kid.node {
				mut().Children.InsertAt(octet, aggregatedSlot(nk, d, kid.depth, kid.base, is4))
			}
		}
		if octet == 255 {
			break
		}
	}

	cur := n
	if wn != nil {
		cur = wn
	}

	// ---- 4. aligned pairs of fringes, octets 2k and 2k+1 ----
	//
	// Their prefixes have length 8(d+1) and differ in the last bit of the
	// slot octet, together they form the table prefix of the octet with 7
	// bits.
	// The slots of all merged pairs are deleted at once, see step 2.
	var merged bitset.BitSet256
	pairs := cur.Children.AlignedPairs()
	for octet, ok := pairs.FirstSet(); ok; octet, ok = pairs.NextSet(octet + 1) {
		lo, isFringe := cur.Children.MustGet(octet).(*Fringe[T])
		if _, hiFringe := cur.Children.MustGet(octet + 1).(*Fringe[T]); isFringe && hiFringe {
			merged.Set(octet)
			merged.Set(octet + 1)
			mut().Prefixes.InsertAt(art.PfxToIdx(octet, 7), lo.Value)
		}
		if octet >= 254 {
			break // octet is even, octet+2 would wrap around
		}
	}
	if !merged.IsEmpty() {
		mut().Children.DeleteMany(&merged)
	}
	if wn != nil {
		cur = wn
	}

	// ---- 5. aligned pairs of table prefixes, indices 2k and 2k+1 ----
	//
	// Merging may create new pairs one level up, repeat until none is
	// left. Index 1 has no sibling, and bit 0 is never set.
	for {
		pairs := cur.Prefixes.AlignedPairs()
		if pairs.IsEmpty() {
			break
		}
		m := mut()
		for idx, ok := pairs.FirstSet(); ok; idx, ok = pairs.NextSet(idx + 1) {
			val := m.Prefixes.MustGet(idx)
			m.Prefixes.DeleteAt(idx)
			m.Prefixes.DeleteAt(idx + 1)
			m.Prefixes.InsertAt(idx>>1, val)
			if idx >= 254 {
				break
			}
		}
		cur = m
	}

	return cur
}

// aggregatedSlot returns the content for the slot of a node at depth d,
// for the aggregated kid nk at depth kd with base kidBase: an edge to nk if
// it still has two or more entries, otherwise its single entry, as after a
// Delete, see lastEntry. Aggregation never empties a node: a removed prefix
// is always covered by a kept one.
func aggregatedSlot[T any](nk *Node[T], d, kd int, kidBase U128, is4 bool) any {
	if nk.entries() == 1 {
		return nk.lastEntry(kd, kidBase, is4, d)
	}
	return newEdge(nk, d, kd, kidBase)
}

// countPrefixes returns the number of prefixes below n.
func (n *Node[T]) countPrefixes() int {
	count := n.Prefixes.Len()
	slots := &n.Children.BitSet256
	for octet, ok := slots.FirstSet(); ok; octet, ok = slots.NextSet(octet + 1) {
		switch kid := n.Children.MustGet(octet).(type) {
		case *Node[T]:
			count += kid.countPrefixes()
		case *Skip[T]:
			count += kid.node.countPrefixes()
		default:
			count++ // a leaf or a fringe
		}
		if octet == 255 {
			break
		}
	}
	return count
}
