// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"cmp"
	"iter"
	"net/netip"
	"slices"

	"github.com/gaissmai/bart/internal/art"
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

// allSortedRec yields the prefixes of n at depth d with the given base and
// below, in canonical order. It returns false if yield asked to stop, the
// callers pass that up and end the whole walk.
func (n *Node[T]) allSortedRec(d int, base U128, is4 bool, yield func(netip.Prefix, T) bool) bool {
	// Buffers on the stack: a node has at most 255 prefixes and 256 slots.
	// This keeps the walk free of heap allocations.
	var idxBuf, octetBuf [256]uint8

	// The ART indices of the prefix table, in canonical order. The bitset
	// yields them by index number, that is shorter prefixes first, which
	// is not the address order.
	indices := n.Prefixes.AppendBits(idxBuf[:0])
	slices.SortFunc(indices, cmpIndexRank)

	// The occupied slots, already in octet order.
	octets := n.Children.AppendBits(octetBuf[:0])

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
