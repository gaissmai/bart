// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/bitset"
)

// AggregatePersist returns the root of the aggregated trie below the root
// n and its number of prefixes, see Lite.AggregatePersist in package bart:
// covered prefixes are removed, sibling pairs are merged into their parent,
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
//
// The steps rely on the ART index arithmetic of a stride, see package art:
//
//   - The prefix with the first bits b (0..7) of octet o has the index
//     2^b + o>>(8-b). The two halves of the prefix with index k are the
//     prefixes with the indices 2k and 2k+1, its parent has index k/2.
//     Example: 10.0.0.0/7 relative to the stride is index 128+5 = 133,
//     its halves 10.0.0.0/8 and 11.0.0.0/8 would be 266 and 267.
//   - The indices 256..511 are the full octets, i.e. the slots: slot o is
//     index 256+o. So the slots 2k and 2k+1 are the halves of the table
//     prefix with index 128+k, a prefix of the octet with 7 bits.
//
// A fringe is a prefix that ends exactly with its slot octet, so it covers
// the whole slot: two fringes in the slots 2k and 2k+1 are the halves of
// the table prefix 128+k (step 4). Leaves are never merged: a leaf is
// longer than its slot octet, its sibling lies in the same slot, and a slot
// holds only one entry. Two siblings longer than a slot octet are always
// prefixes of a node further down, merged there by step 5.
func (w *writer[T]) aggregateNode(n *Node[T], d int, base U128, is4 bool) *Node[T] {
	if !w.persist {
		panic("logic error, aggregateNode needs a persistent writer")
	}

	// Copy on first write.
	//
	// Most nodes of a table don't change, only those should be copied: the
	// rest stays shared with the original trie, and the caller sees from
	// the returned pointer whether anything changed below. But whether n
	// changes is only known step by step, each of the steps below may or
	// may not change something.
	//
	// So the copy is made at the first change, not in advance: every step
	// that changes n calls copyOnWrite() and changes the node it returns.
	// The first call copies n into nodeCopy, every further call returns
	// the same copy. If no step calls it, nodeCopy stays nil, n is not
	// copied, and n itself is returned at the end.
	//
	// Example: step 1 finds nothing to remove, step 2 finds a covered slot
	// and calls copyOnWrite(): n is copied, the slot is deleted in the
	// copy. Step 4 merges a pair of fringes and calls copyOnWrite() again:
	// it returns the same copy. The copy is returned, the caller links it
	// into its slot.
	var nodeCopy *Node[T]
	copyOnWrite := func() *Node[T] {
		if nodeCopy == nil {
			nodeCopy = w.writable(n)
		}
		return nodeCopy
	}

	// Copies of the bitsets of n before any change: the loops of steps 1 to
	// 3 iterate them while the prefixes and slots of nodeCopy change.
	pfxSet, slotSet := n.Prefixes.BitSet256, n.Children.BitSet256

	// ---- 1. prefixes covered by another prefix of the table ----
	//
	// A prefix covers exactly the prefixes of its ART subtree, given by
	// allot.PfxRoutesLookupTbl. In index order a prefix comes before all
	// prefixes of its subtree, since the index of a parent is half the
	// index of its children. So the loop meets every prefix after all its
	// supernets: if it is not marked redundant by then, no prefix of the
	// table covers it, it is kept and marks its own subtree.
	var redundant, slotCover bitset.BitSet256
	for idx, ok := pfxSet.FirstSet(); ok; idx, ok = pfxSet.NextSet(idx + 1) {
		if !redundant.Test(idx) {
			// a kept prefix: its subtree without itself is redundant
			sub := pfxSet.And(&allot.PfxRoutesLookupTbl[idx])
			sub.Clear(idx)
			redundant = redundant.Or(&sub)

			// the slots it covers, for step 2; the slots of a redundant
			// prefix are a subset of those of its kept supernet
			slotCover = slotCover.Or(&allot.FringeRoutesLookupTbl[idx])
		}
		if idx == 255 {
			break // idx+1 would wrap around to 0, NextSet would start over
		}
	}
	if !redundant.IsEmpty() {
		copyOnWrite().Prefixes.DeleteMany(&redundant)
	}

	// ---- 2. slots covered by a prefix of the table ----
	//
	// A slot covered by a table prefix is removed with everything below it,
	// whatever it holds: node, jump, leaf or fringe. All in one pass with
	// DeleteMany: a prefix near the top of a dense node covers many slots,
	// deleting them one by one would shift the remaining slots each time.
	covered := slotSet.And(&slotCover)
	if !covered.IsEmpty() {
		copyOnWrite().Children.DeleteMany(&covered)
	}

	// ---- 3. aggregate the nodes below, repair the slots ----
	//
	// Only nodes and jump targets have something to aggregate; leaves and
	// fringes stay as they are (fringes are merged in step 4). A kid that
	// comes back as a new node has changed: its slot gets an edge to the
	// new node, or its last entry if it shrank to one, see aggregatedSlot.
	//
	// This runs before steps 4 and 5 on purpose: a kid that shrinks to its
	// default route comes back as a fringe in this node, which step 4 may
	// merge with its neighbor.
	slots := slotSet.Xor(&covered) // the slots not covered; covered is a subset
	for octet, ok := slots.FirstSet(); ok; octet, ok = slots.NextSet(octet + 1) {
		switch kid := n.Children.MustGet(octet).(type) {
		case *Node[T]:
			// a plain edge: the kid is at depth d+1, its base is the base
			// of n plus the slot octet
			kidBase := base.withOctet(d, octet).mask(d + 1)
			if nk := w.aggregateNode(kid, d+1, kidBase, is4); nk != kid {
				copyOnWrite().Children.InsertAt(octet, aggregatedSlot(nk, d, d+1, kidBase, is4))
			}
		case *Skip[T]:
			// a jump: depth and base of the target are stored in the skip
			if nk := w.aggregateNode(kid.node, kid.depth, kid.base, is4); nk != kid.node {
				copyOnWrite().Children.InsertAt(octet, aggregatedSlot(nk, d, kid.depth, kid.base, is4))
			}
		}
		if octet == 255 {
			break // octet+1 would wrap around
		}
	}

	// From here on the steps read the current state of the node: nodeCopy
	// if something changed so far, otherwise still the unchanged n. They
	// still write through copyOnWrite().
	current := n
	if nodeCopy != nil {
		current = nodeCopy
	}

	// ---- 4. aligned pairs of fringes, slots 2k and 2k+1 ----
	//
	// AlignedPairs marks the even slots 2k whose odd neighbor 2k+1 is
	// occupied too. If both hold fringes, they are the halves of the table
	// prefix 128+k, i.e. art.PfxToIdx(2k, 7): the octet with 7 bits.
	// Example at depth 2: the fringes 10.1.4.0/24 and 10.1.5.0/24 in the
	// slots 4 and 5 become the table prefix 10.1.4.0/23 of this node.
	//
	// The merged prefix takes the value of the first fringe. The slots of
	// all merged pairs are deleted at once, see step 2.
	var merged bitset.BitSet256
	pairs := current.Children.AlignedPairs()
	for octet, ok := pairs.FirstSet(); ok; octet, ok = pairs.NextSet(octet + 1) {
		lo, loFringe := current.Children.MustGet(octet).(*Fringe[T])
		if _, hiFringe := current.Children.MustGet(octet + 1).(*Fringe[T]); loFringe && hiFringe {
			merged.Set(octet)
			merged.Set(octet + 1)
			copyOnWrite().Prefixes.InsertAt(art.PfxToIdx(octet, 7), lo.Value)
		}
		if octet >= 254 {
			break // octet is even, octet+2 would wrap around
		}
	}
	if !merged.IsEmpty() {
		copyOnWrite().Children.DeleteMany(&merged)
	}
	if nodeCopy != nil {
		current = nodeCopy // step 4 may have made the first change
	}

	// ---- 5. aligned pairs of table prefixes, indices 2k and 2k+1 ----
	//
	// AlignedPairs marks the even indices 2k whose sibling 2k+1 is set too:
	// both halves of the prefix k, replaced by k. Example in the root
	// stride: 8.0.0.0/7 (index 128 + 8>>1 = 132) and 10.0.0.0/7 (index 133)
	// merge into 8.0.0.0/6 (index 66 = 64 + 8>>2).
	//
	// All pairs of one level are merged in one round. A merged prefix may
	// form a new pair one level up, with a prefix that was already there or
	// one merged in the same round, so repeat until no pair is left. Index
	// 1, the default route of the node, has no sibling; bit 0 is never set.
	//
	// The merged prefix k can't be in the table already: it would cover
	// 2k and 2k+1, which step 1 would have removed.
	for {
		pairs := current.Prefixes.AlignedPairs()
		if pairs.IsEmpty() {
			break
		}
		writable := copyOnWrite() // there are pairs, so n changes
		for idx, ok := pairs.FirstSet(); ok; idx, ok = pairs.NextSet(idx + 1) {
			val := writable.Prefixes.MustGet(idx) // the value of the first half
			writable.Prefixes.DeleteAt(idx)
			writable.Prefixes.DeleteAt(idx + 1)
			writable.Prefixes.InsertAt(idx>>1, val)
			if idx >= 254 {
				break // idx is even, idx+2 would wrap around
			}
		}
		current = writable
	}

	// n itself if no step changed anything, otherwise the copy
	return current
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
