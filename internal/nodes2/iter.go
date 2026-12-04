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
// below, in canonical order. It returns false if yield asked to stop.
func (n *Node[T]) allSortedRec(d int, base U128, is4 bool, yield func(netip.Prefix, T) bool) bool {
	var idxBuf, octetBuf [256]uint8

	indices := n.Prefixes.AppendBits(idxBuf[:0])
	slices.SortFunc(indices, cmpIndexRank)

	octets := n.Children.AppendBits(octetBuf[:0])
	cursor := 0

	for _, idx := range indices {
		first, relLen := art.IdxToPfx(idx)

		// slots with a smaller octet come first
		for cursor < len(octets) && octets[cursor] < first {
			if !n.yieldSlotSorted(d, base, is4, octets[cursor], yield) {
				return false
			}
			cursor++
		}

		pfx := netip.PrefixFrom(base.withOctet(d, first).addr(is4), d*8+int(relLen)).Masked()
		if !yield(pfx, n.Prefixes.MustGet(idx)) {
			return false
		}
	}

	// the remaining slots
	for _, octet := range octets[cursor:] {
		if !n.yieldSlotSorted(d, base, is4, octet, yield) {
			return false
		}
	}
	return true
}

// yieldSlotSorted yields the content of the slot octet of n at depth d.
func (n *Node[T]) yieldSlotSorted(d int, base U128, is4 bool, octet uint8, yield func(netip.Prefix, T) bool) bool {
	path := base.withOctet(d, octet)

	switch kid := n.Children.MustGet(octet).(type) {
	case *Node[T]:
		return kid.allSortedRec(d+1, path.mask(d+1), is4, yield)
	case *Skip[T]:
		return kid.node.allSortedRec(kid.depth, kid.base, is4, yield)
	case *Leaf[T]:
		return yield(kid.Prefix, kid.Value)
	case *Fringe[T]:
		return yield(netip.PrefixFrom(path.addr(is4), (d+1)*8), kid.Value)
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
