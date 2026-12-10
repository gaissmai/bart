// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/bitset"
	"github.com/gaissmai/bart/internal/lpm"
	"github.com/gaissmai/bart/internal/value"
)

// AggregatePersist returns the root of the aggregated trie below the root
// n and its number of prefixes, see Table.AggregatePersist in package
// bart: covered prefixes are removed, sibling pairs are merged into their
// parent, repeatedly, as long as the lookup of every address gives a value
// equal to the one before, equal by value.Equal. n may be nil. size must be
// the number of prefixes below n: if nothing changes it is returned as it
// is, without counting again.
//
// There are two implementations. Without values, T is struct{} as in Lite,
// every prefix covers its subnets and every pair merges: the steps below,
// whole subtrees at once with bitsets. With values, the same rules compare
// values, in an order of their own, see aggregateNodeValues. Which one runs
// is decided once, here.
//
// The trie below n is not changed: nodes that change are copied, subtrees
// without changes are shared with the result. If nothing changes at all,
// the result is n itself.
//
// Values: without values, T is struct{}, a merged prefix gets the zero
// value. With values, only prefixes with values equal by value.Equal are
// merged or removed, and a merged prefix gets the value of its first half.
// If T has an Equal method that ignores a part of the value, e.g. a
// metric, the lookup of an address afterwards may give that value of the
// other half, or of the cover instead of a removed prefix: equal by Equal,
// not necessarily identical.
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
func (n *Node[T]) AggregatePersist(is4 bool, size int) (newRoot *Node[T], newSize int) {
	if n == nil {
		return nil, 0
	}
	w := writer[T]{persist: true}
	if value.IsEmptyStruct[T]() {
		newRoot = w.aggregateNode(n, 0, U128{}, is4)
	} else {
		newRoot = w.aggregateNodeValues(n, 0, U128{}, is4, coverT[T]{})
	}
	if newRoot == n {
		return n, size
	}
	return newRoot, newRoot.countPrefixes()
}

// aggregateNode aggregates the node n at depth d with the given base, see
// AggregatePersist. It returns n itself if nothing changes in n or below,
// otherwise a writable copy with the changes.
//
// It is the path without values, T is struct{} as in Lite: no value is
// read or compared, merged prefixes get the zero value. For tables with
// values see aggregateNodeValues.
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
	for idx := range pfxSet.All() {
		if !redundant.Test(idx) {
			// a kept prefix: its subtree without itself is redundant
			sub := pfxSet.And(&allot.PfxRoutesLookupTbl[idx])
			sub.Clear(idx)
			redundant = redundant.Or(&sub)

			// the slots it covers, for step 2; the slots of a redundant
			// prefix are a subset of those of its kept supernet
			slotCover = slotCover.Or(&allot.FringeRoutesLookupTbl[idx])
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
	for octet := range slots.All() {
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
	// This path has no values, T is struct{}: the merged prefix gets the
	// zero value, nothing is read. The slots of all merged pairs are
	// deleted at once, see step 2.
	var zero T
	var merged bitset.BitSet256
	pairs := current.Children.AlignedPairs()
	for octet := range pairs.All() {
		_, loFringe := current.Children.MustGet(octet).(*Fringe[T])
		if _, hiFringe := current.Children.MustGet(octet + 1).(*Fringe[T]); loFringe && hiFringe {
			merged.Set(octet)
			merged.Set(octet + 1)
			copyOnWrite().Prefixes.InsertAt(art.PfxToIdx(octet, 7), zero)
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
		for idx := range pairs.All() {
			writable.Prefixes.DeleteAt(idx)
			writable.Prefixes.DeleteAt(idx + 1)
			writable.Prefixes.InsertAt(idx>>1, zero)
		}
		current = writable
	}

	// n itself if no step changed anything, otherwise the copy
	return current
}

// aggregatedSlot returns the content for the slot of a node at depth d,
// for the aggregated kid nk at depth kd with base kidBase: an edge to nk if
// it still has two or more entries, otherwise its single entry, as after a
// Delete, see lastEntry. aggregateNode never empties a node, a removed
// prefix is always covered by a kept one; for aggregateNodeValues see
// repairSlot.
func aggregatedSlot[T any](nk *Node[T], d, kd int, kidBase U128, is4 bool) any {
	if nk.entries() == 1 {
		return nk.lastEntry(kd, kidBase, is4, d)
	}
	return newEdge(nk, d, kd, kidBase)
}

// aggregateNodeValues aggregates the node n at depth d with the given base
// for a table with values, see AggregatePersist. cover is the value of the
// longest prefix above n that covers all of n, if there is one. It
// returns n itself if nothing changes in n or below, otherwise a writable
// copy with the changes; the copy may have no entries left.
//
// The rule behind every step: the lookup of every address must give a value
// equal to the one before; "same value" below means equal by value.Equal,
// see AggregatePersist. So, unlike aggregateNode:
//
//   - A prefix is removed only if the nearest prefix that covers it, in n
//     or above, has the same value: the addresses of the removed prefix
//     then find that one. Removing it doesn't change the nearest cover of
//     anything below it in value: theirs had its value, now its cover's.
//   - A slot covered by a prefix isn't removed as a whole: a fringe or a
//     leaf goes if the nearest cover has its value, a node or a jump
//     target is aggregated with that value as its cover, and may come back
//     with one entry or none.
//   - Two siblings merge only with equal values. A prefix that already
//     holds their place is overwritten: the two halves cover all of its
//     addresses, its own value was never looked up. The longest siblings
//     merge first, so that an overwritten parent meets its own sibling
//     with the new value: nodes below before n, and within n the levels
//     from the longest prefixes up.
//   - A merged prefix may now be covered by a prefix with the same value,
//     so the removal of step 1 runs again at the end, on the result.
//
// The nearest cover of an index inside n is the bitset trick of the
// lookup: the stored prefixes AND its ancestors, the highest bit, see
// lpm.LookupTbl.
func (w *writer[T]) aggregateNodeValues(n *Node[T], d int, base U128, is4 bool, cover coverT[T]) *Node[T] {
	if !w.persist {
		panic("logic error, aggregateNodeValues needs a persistent writer")
	}

	// copy on first write, see aggregateNode
	var nodeCopy *Node[T]
	copyOnWrite := func() *Node[T] {
		if nodeCopy == nil {
			nodeCopy = w.writable(n)
		}
		return nodeCopy
	}

	// the cover of an octet: the longest prefix of n above it, or the
	// cover of n; the prefix set is that of n before any change, see below
	pfxSet, slotSet := n.Prefixes.BitSet256, n.Children.BitSet256
	slotCover := func(octet uint8) coverT[T] {
		if top, ok := pfxSet.AndTop(&lpm.LookupTbl[art.OctetToIdx(octet)]); ok {
			return coverT[T]{n.Prefixes.MustGet(top), true}
		}
		return cover
	}

	// ---- 1. and 2. the slots, with the cover of their octet ----
	//
	// The covers come from the prefixes of n as they were: a prefix that
	// step 5 removes has the value of its own cover, the value seen by a
	// slot below it is the same either way.
	var gone bitset.BitSet256
	for octet, ok := slotSet.FirstSet(); ok; octet, ok = slotSet.NextSetAfter(octet) {
		c := slotCover(octet)
		switch kid := n.Children.MustGet(octet).(type) {
		case *Fringe[T]:
			if c.covers(kid.Value) {
				gone.Set(octet)
			}
		case *Leaf[T]:
			if c.covers(kid.Value) {
				gone.Set(octet)
			}
		case *Node[T]:
			kidBase := base.withOctet(d, octet).mask(d + 1)
			if nk := w.aggregateNodeValues(kid, d+1, kidBase, is4, c); nk != kid {
				w.repairSlot(copyOnWrite(), &gone, octet, nk, d, d+1, kidBase, is4)
			}
		case *Skip[T]:
			if nk := w.aggregateNodeValues(kid.node, kid.depth, kid.base, is4, c); nk != kid.node {
				w.repairSlot(copyOnWrite(), &gone, octet, nk, d, kid.depth, kid.base, is4)
			}
		}
	}
	if !gone.IsEmpty() {
		copyOnWrite().Children.DeleteMany(&gone)
	}

	current := n
	if nodeCopy != nil {
		current = nodeCopy
	}

	// ---- 3. aligned pairs of slot prefixes with equal values ----
	current = w.mergeSlotPairs(current, copyOnWrite, d, base, is4)

	// ---- 4. aligned pairs of table prefixes with equal values ----
	//
	// The longest pairs first, in one sweep from the highest even index
	// down: the indices of a level all lie above those of the level above,
	// so a merged prefix k is compared with its sibling later in the same
	// sweep, with its new value. The order matters here, unlike in
	// aggregateNode: a parent overwritten by its halves gets their value
	// before it meets its own sibling. Index 1 has no sibling.
	//
	// A merge needs a pair, and only creates pairs at lower indices: without
	// a pair at the start the sweep changes nothing and is skipped, with one
	// it runs in full.
	if pairs := current.Prefixes.AlignedPairs(); !pairs.IsEmpty() {
		for idx := 254; idx >= 2; idx -= 2 {
			lo, hi := uint8(idx), uint8(idx+1)
			if !current.Prefixes.Test(lo) || !current.Prefixes.Test(hi) {
				continue
			}
			val := current.Prefixes.MustGet(lo)
			if !value.Equal(val, current.Prefixes.MustGet(hi)) {
				continue
			}
			current = copyOnWrite()
			current.Prefixes.DeleteAt(lo)
			current.Prefixes.DeleteAt(hi)
			current.Prefixes.InsertAt(lo>>1, val)
		}
	}

	// ---- 5. prefixes with the value of their nearest cover ----
	current = removeCovered(current, copyOnWrite, cover)

	return current
}

// mergeSlotPairs is step 3 of aggregateNodeValues: aligned pairs of slot
// prefixes with equal values in current, the node n at depth d with base,
// become a table prefix of n. It returns current, or the copy of n if it
// changed something; copyOnWrite makes and returns that copy.
//
// The prefix that ends exactly with the slot octet is a fringe, or, if
// the slot holds more, the default route of the node at depth d+1 in it,
// see slotPrefix. Two of them in the slots 2k and 2k+1 with equal values
// become the table prefix 128+k, see aggregateNode; a prefix already
// there is overwritten. A fringe slot is deleted, a node loses its default
// route, and if one entry is left, the slot gets it.
//
// Without values the default route of a node below always covers all of
// it: the node shrinks to a fringe in steps 1 and 2 already, as in
// aggregateNode. With values the node may keep longer prefixes with other
// values below its default route.
func (w *writer[T]) mergeSlotPairs(current *Node[T], copyOnWrite func() *Node[T], d int, base U128, is4 bool) *Node[T] {
	var merged bitset.BitSet256
	changed := false
	pairs := current.Children.AlignedPairs()
	for octet, ok := pairs.FirstSet(); ok; octet, ok = pairs.NextSetAfter(octet) {
		lo, loOK := slotPrefix[T](current.Children.MustGet(octet))
		hi, hiOK := slotPrefix[T](current.Children.MustGet(octet + 1))
		if !loOK || !hiOK || !value.Equal(lo, hi) {
			continue
		}
		changed = true
		wn := copyOnWrite()
		wn.Prefixes.InsertAt(art.PfxToIdx(octet, 7), lo)
		for _, o := range [2]uint8{octet, octet + 1} {
			kid, isNode := wn.Children.MustGet(o).(*Node[T])
			if !isNode {
				merged.Set(o) // a fringe
				continue
			}
			kidBase := base.withOctet(d, o).mask(d + 1)
			wk := w.writable(kid)
			wk.Prefixes.DeleteAt(1)
			wn.Children.InsertAt(o, aggregatedSlot(wk, d, d+1, kidBase, is4))
		}
	}
	if !changed {
		return current
	}
	wn := copyOnWrite()
	if !merged.IsEmpty() {
		wn.Children.DeleteMany(&merged)
	}
	return wn
}

// removeCovered is step 5 of aggregateNodeValues: the prefixes of current
// with the value of their nearest cover are removed. Index 1, the default
// route of the node, has only the cover from above; every other index its
// nearest ancestor in the node, lpm.LookupTbl[idx>>1], or else the cover
// from above. It returns current, or the copy from copyOnWrite if it
// removed something.
func removeCovered[T any](current *Node[T], copyOnWrite func() *Node[T], cover coverT[T]) *Node[T] {
	var redundant bitset.BitSet256
	set := current.Prefixes.BitSet256
	for idx, ok := set.FirstSet(); ok; idx, ok = set.NextSetAfter(idx) {
		c := cover
		if idx > 1 {
			if top, ok := set.AndTop(&lpm.LookupTbl[idx>>1]); ok {
				c = coverT[T]{current.Prefixes.MustGet(top), true}
			}
		}
		if c.covers(current.Prefixes.MustGet(idx)) {
			redundant.Set(idx)
		}
	}
	if redundant.IsEmpty() {
		return current
	}
	wn := copyOnWrite()
	wn.Prefixes.DeleteMany(&redundant)
	return wn
}

// slotPrefix returns the value of the prefix that ends exactly with the
// octet of the slot holding entry: a fringe, or the default route, index 1,
// of a node directly below. A jump target lies deeper, its default route
// is longer, and a leaf is never such a prefix, it would be a fringe.
func slotPrefix[T any](entry any) (val T, ok bool) {
	switch kid := entry.(type) {
	case *Fringe[T]:
		return kid.Value, true
	case *Node[T]:
		return kid.Prefixes.Get(1)
	}
	return val, false
}

// coverT is the value of the nearest covering prefix, if there is one.
type coverT[T any] struct {
	val T
	ok  bool
}

// covers reports whether there is a cover and it has the value v: then a
// prefix with the value v below it can go.
func (c coverT[T]) covers(v T) bool {
	return c.ok && value.Equal(v, c.val)
}

// repairSlot puts the aggregated kid nk at depth kd into the slot octet of
// the writable node wn at depth d: an edge, its single entry, or nothing,
// marked in gone, if no entry is left, see aggregatedSlot.
func (w *writer[T]) repairSlot(wn *Node[T], gone *bitset.BitSet256, octet uint8, nk *Node[T], d, kd int, kidBase U128, is4 bool) {
	if nk.entries() == 0 {
		gone.Set(octet)
		return
	}
	wn.Children.InsertAt(octet, aggregatedSlot(nk, d, kd, kidBase, is4))
}

// countPrefixes returns the number of prefixes below n.
func (n *Node[T]) countPrefixes() int {
	count := n.Prefixes.Len()
	slots := &n.Children.BitSet256
	for octet := range slots.All() {
		switch kid := n.Children.MustGet(octet).(type) {
		case *Node[T]:
			count += kid.countPrefixes()
		case *Skip[T]:
			count += kid.node.countPrefixes()
		default:
			count++ // a leaf or a fringe
		}
	}
	return count
}
