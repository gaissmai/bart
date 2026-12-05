// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"cmp"
	"iter"
	"net/netip"
	"slices"

	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/bitset"
)

// AllSorted yields all prefixes below the root n in canonical CIDR order:
// by address, for equal addresses the shorter prefix first. This order puts
// every supernet before its subnets. A nil root yields nothing.
//
// Within a node the prefixes of the prefix table and the slots are merged
// by octet: a slot comes before a table prefix if its octet is smaller than
// the first octet of the prefix, otherwise after it. A table prefix is
// shorter than everything below a slot of the same node, so on equal
// octets the prefix comes first. Skips are transparent: the prefixes below
// a jump carry the skipped octets in their address anyway.
func (n *Node[T]) AllSorted(is4 bool) iter.Seq2[netip.Prefix, T] {
	return func(yield func(netip.Prefix, T) bool) {
		if n == nil {
			return
		}
		n.allSortedRec(0, U128{}, is4, yield)
	}
}

// Walk calls yield for all prefixes below the root n, in no particular
// order, and returns false if yield asked to stop. It is faster than
// AllSorted: no sorting within the nodes. A nil root yields nothing.
//
// Push style, not an iterator: the callers, e.g. Table.All, pass their
// own yield on and save the extra call per prefix of a range loop.
func (n *Node[T]) Walk(is4 bool, yield func(netip.Prefix, T) bool) bool {
	if n == nil {
		return true
	}
	return n.allRec(0, U128{}, is4, yield)
}

// allRec yields the prefixes of n at depth d with the given base and below:
// first the table prefixes by index, then the slots by octet. It returns
// false if yield asked to stop.
func (n *Node[T]) allRec(d int, base U128, is4 bool, yield func(netip.Prefix, T) bool) bool {
	// Index loops over buffers on the stack instead of the range iterators
	// of the sparse arrays: those allocate if the compiler doesn't inline
	// them, e.g. with -race, and this function is recursive.
	//
	// AppendBits yields all set bits in ascending order, the order of the
	// packed items: the i-th index or octet belongs to the i-th item. Items
	// gives them directly, MustGet would compute the rank for each one;
	// about 15% faster for a full table.
	var buf [256]uint8

	vals := n.Prefixes.Items()
	for i, idx := range n.Prefixes.AppendBits(buf[:0]) {
		if !yield(tablePrefix(base, d, idx, is4), vals[i]) {
			return false
		}
	}

	kids := n.Children.Items()
	for i, octet := range n.Children.AppendBits(buf[:0]) {
		var ok bool
		switch kid := kids[i].(type) {
		case *Node[T]:
			ok = kid.allRec(d+1, base.withOctet(d, octet).mask(d+1), is4, yield)
		case *Skip[T]:
			ok = kid.node.allRec(kid.depth, kid.base, is4, yield)
		case *Leaf[T]:
			ok = yield(kid.Prefix, kid.Value)
		case *Fringe[T]:
			ok = yield(fringePrefix(base, d, octet, is4), kid.Value)
		default:
			panic("logic error, wrong node type")
		}
		if !ok {
			return false
		}
	}
	return true
}

// allSortedRec yields the prefixes of n at depth d with the given base and
// below, in canonical order. It returns false if yield asked to stop, the
// callers pass that up and end the whole walk.
func (n *Node[T]) allSortedRec(d int, base U128, is4 bool, yield func(netip.Prefix, T) bool) bool {
	return n.sortedRec(d, base, is4, &n.Prefixes.BitSet256, &n.Children.BitSet256, yield)
}

// sortedRec is allSortedRec restricted to a part of n: only the table
// prefixes with an index in pfxSet and only the slots with an octet in
// slotSet, their subtrees completely. allSortedRec passes all entries of n,
// eachSubnet the ones covered by a prefix.
func (n *Node[T]) sortedRec(d int, base U128, is4 bool, pfxSet, slotSet *bitset.BitSet256, yield func(netip.Prefix, T) bool) bool {
	// Buffers on the stack: a node has at most 255 prefixes and 256 slots.
	// This keeps the walk free of heap allocations.
	var idxBuf, octetBuf [256]uint8

	// The ART indices of the prefix table, in canonical order. The bitset
	// yields them by index number, that is shorter prefixes first, which
	// is not the address order. Instead of sorting, the ranks of the
	// indices in the canonical order are collected in a bitset, which
	// yields them in rank order; idxOfRank maps them back.
	var ranks bitset.BitSet256
	for idx, ok := pfxSet.FirstSet(); ok; idx, ok = pfxSet.NextSetAfter(idx) {
		ranks.Set(rankOfIdx[idx])
	}
	indices := ranks.AppendBits(idxBuf[:0])
	for i, rank := range indices {
		indices[i] = idxOfRank[rank]
	}

	// The occupied slots, already in octet order.
	octets := slotSet.AppendBits(octetBuf[:0])

	// Merge both lists like two sorted lists: cursor is the next slot not
	// yet yielded.
	cursor := 0

	for _, idx := range indices {
		// first is the first octet covered by this table prefix
		first, _ := art.IdxToPfx(idx)

		// All slots before that octet come first: their addresses are
		// smaller. A slot with exactly that octet comes after the prefix:
		// same address start, but everything below a slot is longer than
		// any table prefix of this node.
		for cursor < len(octets) && octets[cursor] < first {
			if !n.yieldSlotSorted(d, base, is4, octets[cursor], yield) {
				return false
			}
			cursor++
		}

		if !yield(tablePrefix(base, d, idx, is4), n.Prefixes.MustGet(idx)) {
			return false
		}
	}

	// the slots after the last table prefix
	for _, octet := range octets[cursor:] {
		if !n.yieldSlotSorted(d, base, is4, octet, yield) {
			return false
		}
	}
	return true
}

// yieldSlotSorted yields the content of the slot octet of n at depth d,
// for a subtree all its prefixes in canonical order.
func (n *Node[T]) yieldSlotSorted(d int, base U128, is4 bool, octet uint8, yield func(netip.Prefix, T) bool) bool {
	switch kid := n.Children.MustGet(octet).(type) {
	case *Node[T]:
		// plain edge: the kid is at depth d+1, its base is our base plus
		// the slot octet
		kidBase := base.withOctet(d, octet).mask(d + 1)
		return kid.allSortedRec(d+1, kidBase, is4, yield)

	case *Skip[T]:
		// jump: depth and base of the target are stored in the skip, the
		// skipped octets are part of that base
		return kid.node.allSortedRec(kid.depth, kid.base, is4, yield)

	case *Leaf[T]:
		// a leaf stores its full prefix
		return yield(kid.Prefix, kid.Value)

	case *Fringe[T]:
		// a fringe stores only the value, the prefix follows from the slot
		return yield(fringePrefix(base, d, octet, is4), kid.Value)

	default:
		panic("logic error, wrong node type")
	}
}

// rankOfIdx is the position of each ART index 1..255 in the canonical
// order of cmpIndexRank, idxOfRank the inverse. sortedRec orders the
// indices of a node with them instead of sorting.
//
//nolint:gochecknoglobals // precomputed lookup tables, read only
var rankOfIdx, idxOfRank = func() (rankOf, idxOf [256]uint8) {
	all := make([]uint8, 0, 255)
	for idx := 1; idx <= 255; idx++ {
		all = append(all, uint8(idx))
	}
	slices.SortFunc(all, cmpIndexRank)
	for rank, idx := range all {
		rankOf[idx] = uint8(rank)
		idxOf[rank] = idx
	}
	return rankOf, idxOf
}()

// cmpIndexRank orders ART indices by their prefix: first octet, then
// prefix length.
func cmpIndexRank(a, b uint8) int {
	aOctet, aLen := art.IdxToPfx(a)
	bOctet, bLen := art.IdxToPfx(b)
	if c := cmp.Compare(aOctet, bOctet); c != 0 {
		return c
	}
	return cmp.Compare(aLen, bLen)
}

// ---- supernets and subnets ----

// Supernets yields all prefixes below the root n that cover the whole
// prefix pfx, i.e. pfx itself and its supernets, the longest first. pfx
// must be masked. A nil root yields nothing.
//
// The search is the one of LookupPrefix in package bart, it only doesn't
// stop at the first match: descend along the address of pfx down to the
// stride in which pfx ends, then backtrack and yield every match. Within
// a node the matches lie on the path from the ART index of pfx up to the
// root of the ART tree, idx>>1 each step, longest first.
func (n *Node[T]) Supernets(pfx netip.Prefix, yield func(netip.Prefix, T) bool) {
	if n == nil {
		return
	}
	ip := pfx.Addr()
	octets := ip.AsSlice()
	bits := pfx.Bits()

	// the stride in which pfx ends, and the bits of pfx in it, see
	// lookupPrefixLPM in package bart
	lastDepth, lastBits := divMod8(bits)

	// the nodes on the path, indexed by depth; 16 octets for IPv6
	var stack [16]*Node[T]

	// ---- descend, at most down to lastDepth ----
	d := 0
LOOP:
	for {
		stack[d] = n
		if d == lastDepth {
			break // all children are longer than pfx
		}

		anyKid, found := n.Children.Get(octets[d])
		if !found {
			break
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			n, d = kid, d+1

		case *Fringe[T]:
			// d < lastDepth: not longer than pfx and on its path, the
			// longest match; the table prefixes above follow below
			fringePfx := netip.PrefixFrom(ip, (d+1)<<3).Masked()
			if !yield(fringePfx, kid.Value) {
				return
			}
			break LOOP

		case *Leaf[T]:
			if kid.Prefix.Bits() <= bits && kid.Prefix.Contains(ip) {
				if !yield(kid.Prefix, kid.Value) {
					return
				}
			}
			break LOOP

		case *Skip[T]:
			// a target deeper than lastDepth holds only longer prefixes
			if kid.depth > lastDepth || !kid.Covers(OctetsToU128(octets)) {
				break LOOP
			}
			n, d = kid.node, kid.depth

		default:
			panic("logic error, wrong node type")
		}
	}

	// ---- backtrack, yield all matches, the longest first ----
	for ; d >= 0; d-- {
		n = stack[d]
		if n == nil || n.Prefixes.Len() == 0 {
			continue // depth skipped by a jump, or no table prefixes
		}

		// the index of pfx in this stride, see lookupPrefixLPM
		var idx uint8
		if d == lastDepth {
			idx = art.PfxToIdx(octets[d], lastBits)
		} else {
			idx = art.OctetToIdx(octets[d])
		}

		// the ancestors of idx in the ART tree are exactly the table
		// prefixes covering it, idx itself included
		for ; idx > 0; idx >>= 1 {
			val, ok := n.Prefixes.Get(idx)
			if !ok {
				continue
			}
			_, relLen := art.IdxToPfx(idx)
			supernet := netip.PrefixFrom(ip, d<<3+int(relLen)).Masked()
			if !yield(supernet, val) {
				return
			}
		}
	}
}

// Subnets yields all prefixes below the root n that are covered by pfx,
// i.e. pfx itself and its subnets, in canonical CIDR order. pfx must be
// masked. A nil root yields nothing.
//
// It descends along the address of pfx to the place where pfx would be
// stored, the subnets are all below that place:
//
//   - a node at the stride in which pfx ends: the table prefixes and slots
//     of that node within the range of pfx, see eachSubnet
//   - a leaf or fringe on the way: itself, if pfx covers it
//   - a jump over that stride: its whole target subtree, if pfx covers the
//     base of the target; everything in it starts with that base and is
//     longer than pfx
func (n *Node[T]) Subnets(pfx netip.Prefix, yield func(netip.Prefix, T) bool) {
	if n == nil {
		return
	}
	ip := pfx.Addr()
	is4 := ip.Is4()
	octets := ip.AsSlice()
	bits := pfx.Bits()
	lastDepth, lastBits := divMod8(bits)

	d := 0
	for {
		if d == lastDepth {
			// The base of n is the address of pfx masked to d octets.
			// Note: for /32 and /128 lastDepth is one past the last octet,
			// the descent ends at a leaf or fringe before.
			base := OctetsToU128(octets).mask(d)
			n.eachSubnet(d, base, is4, art.PfxToIdx(octets[d], lastBits), yield)
			return
		}

		anyKid, found := n.Children.Get(octets[d])
		if !found {
			return
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			n, d = kid, d+1

		case *Fringe[T]:
			// d < lastDepth, so the fringe is a subnet only if it has the
			// same length: pfx itself, e.g. a /16 query and a /16 fringe
			if (d+1)<<3 == bits {
				yield(pfx, kid.Value)
			}
			return

		case *Leaf[T]:
			if kid.Prefix.Bits() >= bits && pfx.Contains(kid.Prefix.Addr()) {
				yield(kid.Prefix, kid.Value)
			}
			return

		case *Skip[T]:
			if kid.depth <= lastDepth {
				// the stride of pfx is at or below the target
				if !kid.Covers(OctetsToU128(octets)) {
					return
				}
				n, d = kid.node, kid.depth
				continue
			}
			// The jump goes past the stride of pfx: all prefixes below
			// the target start with its base and are longer than pfx.
			// Either pfx covers the base and with it the whole subtree,
			// or none of it.
			if pfx.Contains(kid.base.addr(is4)) {
				kid.node.allSortedRec(kid.depth, kid.base, is4, yield)
			}
			return

		default:
			panic("logic error, wrong node type")
		}
	}
}

// eachSubnet yields the entries of n at depth d covered by the prefix with
// ART index pfxIdx in this stride, in canonical order: the table prefixes
// in the ART subtree of pfxIdx and the slots in its octet range, with
// their whole subtrees.
//
// The allot tables hold both sets precomputed per index: PfxRoutesLookupTbl
// the indices of the subtree, FringeRoutesLookupTbl the slot octets.
func (n *Node[T]) eachSubnet(d int, base U128, is4 bool, pfxIdx uint8, yield func(netip.Prefix, T) bool) bool {
	pfxSet := n.Prefixes.And(&allot.PfxRoutesLookupTbl[pfxIdx])
	slotSet := n.Children.And(&allot.FringeRoutesLookupTbl[pfxIdx])
	return n.sortedRec(d, base, is4, &pfxSet, &slotSet, yield)
}
