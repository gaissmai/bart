// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"net/netip"
	"slices"

	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/art"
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
		// nil is the empty trie: the table releases an empty root, so a
		// non-nil root always holds prefixes, see fuzzCheck
		return false
	}

	// the bitsets first, they are cheap to compare
	if n.Prefixes.BitSet256 != o.Prefixes.BitSet256 || n.Children.BitSet256 != o.Children.BitSet256 {
		return false
	}

	// Same bitsets, so the items of both sides are in the same order.
	// Compare them pairwise, no index or octet needed.
	if !slices.EqualFunc(n.Prefixes.Items(), o.Prefixes.Items(), value.Equal) {
		return false
	}

	if !slices.EqualFunc(n.Children.Items(), o.Children.Items(), equalEntry[T]) {
		return false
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
		return ok && (a == b || a.Prefix() == b.Prefix() && value.Equal(a.Value, b.Value))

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
//
// The order follows the former Table: the cheap checks within the two nodes first,
// each iterating over the smaller side and stopping at the first hit, then
// the recursion into the slots both nodes share.
func overlapsAt[T any](n, o *Node[T], d int, base U128, is4 bool) bool {
	if n == o {
		// A shared node overlaps itself: it is not empty. A non-root node
		// has at least two entries (invariant 1), a root is nil if empty.
		return true
	}

	nPfx, oPfx := n.Prefixes.Len(), o.Prefixes.Len()
	nKids, oKids := n.Children.Len(), o.Children.Len()

	// 1. table prefixes against table prefixes
	if nPfx > 0 && oPfx > 0 && prefixesOverlap(n, o) {
		return true
	}

	// 2. table prefixes against slots, in both directions
	if nPfx > 0 && oKids > 0 && prefixesCoverSlot(n, o) {
		return true
	}
	if oPfx > 0 && nKids > 0 && prefixesCoverSlot(o, n) {
		return true
	}

	// 3. the slots with the same octet in both nodes
	//
	// The loops over set bits in this file use FirstSet and NextSetAfter,
	// not the All iterator: they return early, and with All the Overlaps
	// benchmarks were 5 to 20 percent slower, although All is inlined.
	common := n.Children.And(&o.Children.BitSet256)
	for octet, ok := common.FirstSet(); ok; octet, ok = common.NextSetAfter(octet) {
		if overlapsSlot[T](n.Children.MustGet(octet), o.Children.MustGet(octet), d, base, octet, is4) {
			return true
		}
	}
	return false
}

// prefixesOverlap reports whether a table prefix of n overlaps a table
// prefix of o, both nodes at the same position.
//
// Equal indices are a hit. Otherwise, for each prefix of the smaller set,
// its ancestors (lpm.LookupTbl) and its ART subtree
// (allot.PfxRoutesLookupTbl) are the indices it overlaps; intersected with
// the other set.
func prefixesOverlap[T any](n, o *Node[T]) bool {
	if n.Prefixes.Overlaps(&o.Prefixes.BitSet256) {
		return true
	}
	if o.Prefixes.Len() < n.Prefixes.Len() {
		n, o = o, n
	}
	set := &n.Prefixes.BitSet256
	for idx, ok := set.FirstSet(); ok; idx, ok = set.NextSetAfter(idx) {
		if o.Prefixes.Overlaps(&lpm.LookupTbl[idx]) || o.Prefixes.Overlaps(&allot.PfxRoutesLookupTbl[idx]) {
			return true
		}
	}
	return false
}

// prefixesCoverSlot reports whether a table prefix of n covers a slot of
// o, both nodes at the same position. A covered slot is a hit whatever it
// holds: nothing below a slot is empty.
//
// It iterates over the smaller side: the slots of o, each checked for a
// covering prefix in n like in Lookup, or the prefixes of n, each with its
// slot range from allot.FringeRoutesLookupTbl.
func prefixesCoverSlot[T any](n, o *Node[T]) bool {
	if o.Children.Len() < n.Prefixes.Len() {
		set := &o.Children.BitSet256
		for octet, ok := set.FirstSet(); ok; octet, ok = set.NextSetAfter(octet) {
			if n.Prefixes.Overlaps(&lpm.LookupTbl[art.OctetToIdx(octet)]) {
				return true
			}
		}
		return false
	}

	set := &n.Prefixes.BitSet256
	for idx, ok := set.FirstSet(); ok; idx, ok = set.NextSetAfter(idx) {
		if o.Children.Overlaps(&allot.FringeRoutesLookupTbl[idx]) {
			return true
		}
	}
	return false
}

// overlapsSlot compares the contents a and b of slot octet in two nodes at
// depth d with base base.
//
// One nested type switch over all 4x4 combinations, so that the frequent
// ones, node against node and leaf against node, go straight to their
// check:
//
//   - a fringe covers the whole slot, the other side is not empty: overlap
//   - leaf against leaf: netip.Prefix.Overlaps
//   - leaf against a plain node: the leaf is longer than 8(d+1) bits and
//     starts with the base and the slot octet, it lies on the path of the
//     node at depth d+1: overlapsPrefixAt without further checks
//   - leaf against a jump: the jump may go past the leaf or off its path,
//     see subtreeOverlapsPrefix
//   - node against node: the next pair at the same position, overlapsAt
//   - a jump against a node or another jump: different depths, see
//     overlapsAligned
func overlapsSlot[T any](a, b any, d int, base U128, octet uint8, is4 bool) bool {
	switch a := a.(type) {
	case *Node[T]:
		switch b := b.(type) {
		case *Node[T]:
			return overlapsAt(a, b, d+1, base.withOctet(d, octet).mask(d+1), is4)
		case *Leaf[T]:
			return a.overlapsPrefixAt(d+1, b.Prefix())
		case *Fringe[T]:
			return true
		case *Skip[T]:
			return overlapsAligned(nodeSubtree(a, d, base, octet), skipSubtree(b), is4)
		}

	case *Leaf[T]:
		switch b := b.(type) {
		case *Node[T]:
			return b.overlapsPrefixAt(d+1, a.Prefix())
		case *Leaf[T]:
			return a.Prefix().Overlaps(b.Prefix())
		case *Fringe[T]:
			return true
		case *Skip[T]:
			return subtreeOverlapsPrefix(skipSubtree(b), a.Prefix(), is4)
		}

	case *Fringe[T]:
		return true

	case *Skip[T]:
		switch b := b.(type) {
		case *Node[T]:
			return overlapsAligned(skipSubtree(a), nodeSubtree(b, d, base, octet), is4)
		case *Leaf[T]:
			return subtreeOverlapsPrefix(skipSubtree(a), b.Prefix(), is4)
		case *Fringe[T]:
			return true
		case *Skip[T]:
			return overlapsAligned(skipSubtree(a), skipSubtree(b), is4)
		}
	}
	panic("logic error, wrong node type")
}

// nodeSubtree returns the subtree of a plain node in slot octet of a node
// at depth d with base base.
func nodeSubtree[T any](n *Node[T], d int, base U128, octet uint8) subtree[T] {
	return subtree[T]{n, d + 1, base.withOctet(d, octet).mask(d + 1)}
}

// skipSubtree returns the target of a jump as subtree.
func skipSubtree[T any](s *Skip[T]) subtree[T] {
	return subtree[T]{s.node, s.depth, s.base}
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
// Before the descent, the bases of a and b must agree up to the depth of
// a; two jumps in the same slot may part earlier.
//
// At the depth of b both nodes are at the same position, overlapsAt goes
// on.
func overlapsAligned[T any](a, b subtree[T], is4 bool) bool {
	if a.depth > b.depth {
		a, b = b, a
	}

	// Both paths must agree as far as the shallower one goes. Two jumps in
	// the same slot agree on the slot octet, but may part before the depth
	// of a: then nothing of a lies in the region of b. Without this check a
	// table prefix of a.node would be taken as covering b below.
	if !a.base.equalTo(b.base, a.depth) {
		return false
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
			return subtreeOverlapsPrefix(b, kid.Prefix(), is4)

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
	// by the descent above. By construction the bases always agree here,
	// the test is a guard against a broken invariant, not a case.
	if !base.equalTo(b.base, d) {
		return false
	}
	return overlapsAt(n, b.node, d, base, is4)
}
