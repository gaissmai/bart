// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"net/netip"

	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/lpm"
)

// OverlapsPrefix reports whether any prefix below the root n overlaps pfx,
// i.e. shares at least one address with it. pfx must be masked. A nil root
// overlaps nothing.
//
// Two prefixes overlap if one covers the other. So pfx overlaps the trie if
// a stored prefix covers pfx (LookupPrefix finds something) or pfx covers a
// stored prefix (Subnets yields something). Both are checked in a single
// descent along the address of pfx, without backtracking: any covering
// prefix on the way already answers the question, it need not be the
// longest one.
//
//   - above the stride in which pfx ends: a table prefix covering the octet
//     of pfx covers pfx, a fringe on the path covers pfx, a leaf is
//     compared directly
//   - at that stride: the node answers with the allot tables, see
//     overlapsIdx
//   - a jump: as in Subnets, either the target lies on the path of pfx,
//     then descend, or it lies past the stride of pfx, then its whole
//     subtree is inside pfx or disjoint to it
func (n *Node[T]) OverlapsPrefix(pfx netip.Prefix) bool {
	if n == nil {
		return false
	}
	return n.overlapsPrefixAt(0, pfx)
}

// overlapsPrefixAt is OverlapsPrefix starting at node n at depth d. n must
// lie on the path of pfx: its base equals the first d octets of pfx, and
// pfx is not shorter than 8d bits. Overlaps uses it for a leaf against a
// subtree, see subtreeOverlapsPrefix.
func (n *Node[T]) overlapsPrefixAt(d int, pfx netip.Prefix) bool {
	ip := pfx.Addr()
	octets := ip.AsSlice()
	is4 := len(octets) == 4
	lastDepth, lastBits := divMod8(pfx.Bits())

	for {
		if d == lastDepth {
			return n.overlapsIdx(art.PfxToIdx(octets[d], lastBits))
		}

		// a table prefix covering the whole octet covers pfx
		if n.Prefixes.Len() != 0 && n.Prefixes.Overlaps(&lpm.LookupTbl[art.OctetToIdx(octets[d])]) {
			return true
		}

		anyKid, found := n.Children.Get(octets[d])
		if !found {
			return false
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			n, d = kid, d+1

		case *Fringe[T]:
			// d < lastDepth: the fringe is not longer than pfx and lies on
			// its path, it covers pfx
			return true

		case *Leaf[T]:
			return kid.Prefix().Overlaps(pfx)

		case *Skip[T]:
			if kid.depth <= lastDepth {
				// the skipped octets are all part of pfx: equal, then
				// descend, otherwise disjoint
				if !kid.Covers(OctetsToU128(octets)) {
					return false
				}
				n, d = kid.node, kid.depth
				continue
			}
			// The target lies past the stride of pfx, its subtree is not
			// empty and starts with its base: inside pfx if pfx covers
			// the base, otherwise disjoint to it.
			return pfx.Contains(kid.base.addr(is4))

		default:
			panic("logic error, wrong node type")
		}
	}
}

// overlapsIdx reports whether the prefix with ART index idx in the stride
// of n overlaps any entry of n: a table prefix covering it, a table prefix
// covered by it, or a slot in its octet range, whatever is below that slot.
func (n *Node[T]) overlapsIdx(idx uint8) bool {
	// a table prefix covers idx: the ancestors of idx, see LookupTbl
	if n.Prefixes.Overlaps(&lpm.LookupTbl[idx]) {
		return true
	}
	// idx covers a table prefix: the ART subtree of idx
	if n.Prefixes.Overlaps(&allot.PfxRoutesLookupTbl[idx]) {
		return true
	}
	// idx covers a slot: everything below it is inside idx
	return n.Children.Overlaps(&allot.FringeRoutesLookupTbl[idx])
}
