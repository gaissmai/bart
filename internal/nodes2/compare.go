// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"net/netip"

	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/bitset"
	"github.com/gaissmai/bart/internal/lpm"
	"github.com/gaissmai/bart/internal/value"
)

// ---- Equal ----

// Equal reports whether the tries below n and o hold the same prefixes with
// equal values, compared with value.Equal. nil is the empty trie.
//
// The structure of the trie is canonical, it depends only on the set of
// prefixes (invariant 4). So two tries with the same content have the
// same shape, and a plain structural comparison suffices: same bitsets in
// every node, same kind of entry in every slot, same jumps.
//
// Versions from persistent updates or transactions share most of their
// nodes. A shared node is equal to itself without looking inside, so
// comparing two versions costs only the paths where they differ.
func (n *Node[T]) Equal(o *Node[T]) bool {
	if n == o {
		return true // same node, also both nil
	}
	if n == nil || o == nil {
		return false
	}

	// the bitsets first, they are cheap to compare
	if n.Prefixes.BitSet256 != o.Prefixes.BitSet256 || n.Children.BitSet256 != o.Children.BitSet256 {
		return false
	}

	// same bitsets, so the same indices and octets on both sides
	var buf [256]uint8
	for _, idx := range n.Prefixes.AppendBits(buf[:0]) {
		if !value.Equal(n.Prefixes.MustGet(idx), o.Prefixes.MustGet(idx)) {
			return false
		}
	}

	for _, octet := range n.Children.AppendBits(buf[:0]) {
		if !equalEntry[T](n.Children.MustGet(octet), o.Children.MustGet(octet)) {
			return false
		}
	}
	return true
}

// equalEntry compares the contents of the same slot in two nodes.
func equalEntry[T any](a, b any) bool {
	switch a := a.(type) {
	case *Node[T]:
		b, ok := b.(*Node[T])
		return ok && a.Equal(b)

	case *Skip[T]:
		// same target position: same depth and base, then the targets
		b, ok := b.(*Skip[T])
		return ok && (a == b || a.depth == b.depth && a.base == b.base && a.node.Equal(b.node))

	case *Leaf[T]:
		b, ok := b.(*Leaf[T])
		return ok && (a == b || a.Prefix == b.Prefix && value.Equal(a.Value, b.Value))

	case *Fringe[T]:
		// the prefix follows from the slot, which is the same
		b, ok := b.(*Fringe[T])
		return ok && (a == b || value.Equal(a.Value, b.Value))

	default:
		panic("logic error, wrong node type")
	}
}

// ---- Overlaps ----

// Overlaps reports whether any prefix below n overlaps any prefix below o,
// i.e. one of them covers the other. n and o are roots of the same IP
// version; nil is the empty trie.
//
// The comparison walks both tries in parallel, always comparing two nodes
// at the same position: same depth and same base, see overlapsAt. Slots
// with the same octet lead to the next pair of nodes at the same position,
// with one exception: a jump on one side and a plain edge or a jump to
// another depth on the other side. Then the shallower side descends along
// the base of the deeper one until both are at the same depth again, see
// overlapsAligned.
func (n *Node[T]) Overlaps(o *Node[T], is4 bool) bool {
	if n == nil || o == nil {
		return false
	}
	return overlapsAt(n, o, 0, U128{}, is4)
}

// subtree is a node with its position, the content of a slot seen from
// above: a plain edge leads to depth d+1 with the slot octet added to the
// base, a jump to its target depth and base.
type subtree[T any] struct {
	node  *Node[T]
	depth int
	base  U128
}

// overlapsAt compares two nodes at the same position: depth d, base base.
func overlapsAt[T any](n, o *Node[T], d int, base U128, is4 bool) bool {
	if n == o {
		// A shared node overlaps itself: it is not empty. A non-root node
		// has at least two entries (invariant 1), a root is nil if empty.
		return true
	}

	// 1. and 2.: the table prefixes of one node against the prefixes and
	// the slots of the other, in both directions
	if prefixesOverlap(n, o) || prefixesOverlap(o, n) {
		return true
	}

	// 3. the slots with the same octet in both nodes
	common := n.Children.And(&o.Children.BitSet256)
	var buf [256]uint8
	for _, octet := range common.AppendBits(buf[:0]) {
		if overlapsSlot[T](n.Children.MustGet(octet), o.Children.MustGet(octet), d, base, octet, is4) {
			return true
		}
	}
	return false
}

// prefixesOverlap reports whether a table prefix of n overlaps a table
// prefix or a slot of o, both nodes at the same position.
//
// For every table prefix of n the allot and lookup tables give the indices
// it overlaps, its ancestors (lpm.LookupTbl) and its ART subtree
// (allot.PfxRoutesLookupTbl), and the slots it covers
// (allot.FringeRoutesLookupTbl). Their union is intersected with the
// entries of o. A covered slot is a hit whatever it holds: nothing below a
// slot is empty.
func prefixesOverlap[T any](n, o *Node[T]) bool {
	if n.Prefixes.Len() == 0 {
		return false
	}
	var pfxCover, slotCover bitset.BitSet256
	var buf [256]uint8
	for _, idx := range n.Prefixes.AppendBits(buf[:0]) {
		pfxCover = pfxCover.Or(&lpm.LookupTbl[idx])
		pfxCover = pfxCover.Or(&allot.PfxRoutesLookupTbl[idx])
		slotCover = slotCover.Or(&allot.FringeRoutesLookupTbl[idx])
	}
	return o.Prefixes.Overlaps(&pfxCover) || o.Children.Overlaps(&slotCover)
}

// overlapsSlot compares the contents a and b of slot octet in two nodes at
// depth d with base base.
func overlapsSlot[T any](a, b any, d int, base U128, octet uint8, is4 bool) bool {
	// A fringe covers the whole slot, and the other side is not empty.
	if _, ok := a.(*Fringe[T]); ok {
		return true
	}
	if _, ok := b.(*Fringe[T]); ok {
		return true
	}

	// a leaf against a leaf or a subtree
	if la, ok := a.(*Leaf[T]); ok {
		if lb, ok := b.(*Leaf[T]); ok {
			return la.Prefix.Overlaps(lb.Prefix)
		}
		return subtreeOverlapsPrefix(asSubtree[T](b, d, base, octet), la.Prefix, is4)
	}
	if lb, ok := b.(*Leaf[T]); ok {
		return subtreeOverlapsPrefix(asSubtree[T](a, d, base, octet), lb.Prefix, is4)
	}

	// two subtrees, nodes or jumps
	return overlapsAligned(asSubtree[T](a, d, base, octet), asSubtree[T](b, d, base, octet), is4)
}

// asSubtree returns the subtree in slot octet of a node at depth d, kid is
// a node or a skip.
func asSubtree[T any](kid any, d int, base U128, octet uint8) subtree[T] {
	switch kid := kid.(type) {
	case *Node[T]:
		return subtree[T]{kid, d + 1, base.withOctet(d, octet).mask(d + 1)}
	case *Skip[T]:
		return subtree[T]{kid.node, kid.depth, kid.base}
	default:
		panic("logic error, wrong node type")
	}
}

// subtreeOverlapsPrefix reports whether any prefix of the subtree s
// overlaps pfx, for a leaf against a subtree. pfx lies in the same slot as
// s, but may be shorter than the base of s or leave its path.
//
// All prefixes of s lie inside the base of s, a prefix of length 8*depth,
// and s is not empty. If pfx is not longer than the base, pfx contains the
// whole subtree or none of it. Otherwise pfx must lie inside the base, and
// overlapsPrefixAt answers from the node of s on.
func subtreeOverlapsPrefix[T any](s subtree[T], pfx netip.Prefix, is4 bool) bool {
	if pfx.Bits() <= s.depth*8 {
		return pfx.Contains(s.base.addr(is4))
	}
	if !ToU128(pfx.Addr()).equalTo(s.base, s.depth) {
		return false // pfx leaves the path to s
	}
	return s.node.overlapsPrefixAt(s.depth, pfx)
}

// overlapsAligned compares two subtrees that hang in the same slot, but
// may start at different depths, see Overlaps.
//
// Let a be the shallower one. Everything in b lies inside the base of b, a
// region R of 8*b.depth bits, and b is not empty. a descends along the
// octets of that base; on each level:
//
//   - a table prefix covering the next octet covers R: overlap
//   - no entry in the slot: nothing of a is in R, no overlap
//   - a fringe: it covers R, overlap
//   - a leaf: compared with b by subtreeOverlapsPrefix
//   - a node: one level down
//   - a jump: if its target is not deeper than b, its base must match the
//     base of b, then continue at the target; if it is deeper, the roles
//     change: b descends along the base of the target
//
// At the depth of b both nodes are at the same position, overlapsAt goes
// on.
func overlapsAligned[T any](a, b subtree[T], is4 bool) bool {
	if a.depth > b.depth {
		a, b = b, a
	}

	n, d, base := a.node, a.depth, a.base
	for d < b.depth {
		octet := b.base.octet(d)

		if n.Prefixes.Len() != 0 && n.Prefixes.Overlaps(&lpm.LookupTbl[art.OctetToIdx(octet)]) {
			return true
		}

		anyKid, found := n.Children.Get(octet)
		if !found {
			return false
		}

		switch kid := anyKid.(type) {
		case *Fringe[T]:
			return true

		case *Leaf[T]:
			return subtreeOverlapsPrefix(b, kid.Prefix, is4)

		case *Node[T]:
			n, d, base = kid, d+1, base.withOctet(d, octet).mask(d+1)

		case *Skip[T]:
			// both paths must agree as far as both go
			common := min(kid.depth, b.depth)
			if !kid.base.equalTo(b.base, common) {
				return false
			}
			if kid.depth > b.depth {
				// the jump goes past b: now b is the shallower side
				return overlapsAligned(b, subtree[T]{kid.node, kid.depth, kid.base}, is4)
			}
			n, d, base = kid.node, kid.depth, kid.base

		default:
			panic("logic error, wrong node type")
		}
	}

	// same depth; same base, if a and b were aligned from the start or
	// by the descent above
	if !base.equalTo(b.base, d) {
		return false
	}
	return overlapsAt(n, b.node, d, base, is4)
}
