// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"net/netip"

	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/lpm"
	"github.com/gaissmai/bart/internal/sparse"
)

// maxTreeDepth is the maximum trie depth, 16 octets for IPv6.
const maxTreeDepth = 16

// depthMask is used for bounds check elimination of depth indexed arrays.
const depthMask = maxTreeDepth - 1

// Node is a trie node, the zero value is an empty root.
// See the package documentation for the node types and the terms used here.
type Node[T any] struct {
	// prefixes ending in this node's stride, as ART complete binary tree
	prefixes sparse.Array256[T]

	// children by octet: *Node[T] | *skip[T] | *leaf[T] | *fringe[T]
	children sparse.Array256[any]
}

// skip is a jump edge to a node at depth > d+1, where d is the depth of the
// node whose slot holds the skip.
//
// base and depth are absolute: they describe the target node, not the slot.
// Therefore a skip is valid in every slot along its path and can be moved
// up or down unchanged, see Split and Merge in the package documentation.
type skip[T any] struct {
	base  u128 // the base of the target node, masked to depth*8 bits
	depth int  // the depth of the target node
	node  *Node[T]
}

// leaf is a single prefix with its value, stored as far up in the trie as
// possible. Like a skip it is valid in every slot along its path.
type leaf[T any] struct {
	value  T
	prefix netip.Prefix
}

// fringe is a single prefix of length 8(d+1) in a slot of a node at depth d.
// Its prefix is implied by the position (base + slot octet), so only the
// value is stored. Unlike a skip or leaf, a fringe is only valid at exactly
// this depth.
type fringe[T any] struct {
	value T
}

// IsEmpty reports whether n holds no prefixes and no children.
func (n *Node[T]) IsEmpty() bool {
	return n.prefixes.Len() == 0 && n.children.Len() == 0
}

// entries returns the number of prefixes plus the number of occupied slots.
// Invariant 1 demands at least 2 for every node except the root.
func (n *Node[T]) entries() int {
	return n.prefixes.Len() + n.children.Len()
}

// covers reports whether the skip base covers a, i.e. whether the address a
// is below the jump target.
func (s *skip[T]) covers(a u128) bool {
	return a.equalTo(s.base, s.depth)
}

// divMod8 splits a prefix length into strideCount (0..16) and modBits (0..7).
// strideCount is the depth of the stride in which the prefix ends, modBits
// the prefix length relative to that stride.
func divMod8(pfxLen int) (strideCount int, modBits uint8) {
	return pfxLen >> 3, uint8(pfxLen & 7)
}

// isFringe reports whether a prefix of length pfxLen is a fringe in a slot
// of a node at depth d: stride aligned and ending exactly with the stride
// of the slot octet, e.g. a /16 in a slot at depth 1.
func isFringe(d, pfxLen int) bool {
	return pfxLen&7 == 0 && pfxLen>>3 == d+1
}

// newEdge returns the edge to put into a slot of a node at depth d, for a
// kid at depth kd: a plain pointer if the kid is directly below, otherwise a
// skip. path is any address on the path to the kid, its leading kd octets
// become the skip base.
func newEdge[T any](kid *Node[T], d, kd int, path u128) any {
	if kd == d+1 {
		return kid
	}
	return &skip[T]{base: path.mask(kd), depth: kd, node: kid}
}

// newLeafOrFringe returns the slot content for a single prefix in a free
// slot at depth d, following the placement rules.
func newLeafOrFringe[T any](d int, pfx netip.Prefix, val T) any {
	if isFringe(d, pfx.Bits()) {
		return &fringe[T]{value: val}
	}
	return &leaf[T]{value: val, prefix: pfx}
}

// Insert adds or updates pfx below the root n. pfx must be valid and masked.
// It reports whether pfx already existed.
//
// Insert descends along the octets of pfx until it reaches the place given
// by the placement rules. On the way it may meet a slot that is occupied by
// something not on the path of pfx; that collision is resolved by a split,
// which creates exactly one new node. See Placement and Split in the
// package documentation.
func (n *Node[T]) Insert(pfx netip.Prefix, val T) (exists bool) {
	pfxLen := pfx.Bits()
	strideCount, modBits := divMod8(pfxLen)
	a := toU128(pfx.Addr())

	// The deepest possible node: depth 3 for IPv4, 15 for IPv6. A /32 or
	// /128 is never stored in a prefix table, it is a fringe at this depth
	// or a leaf above.
	maxDepth := pfx.Addr().BitLen()/8 - 1

	// Loop invariant: n is a node at depth d on the path of pfx, d <= strideCount.
	d := 0
	for {
		// pfx ends in the stride of this node: it belongs into the prefix
		// table. InsertAt reports whether the index was already set.
		if d == strideCount {
			return n.prefixes.InsertAt(art.PfxToIdx(a.octet(d), modBits), val)
		}

		// pfx ends deeper. Look at the slot of the next octet on its path.
		octet := a.octet(d)
		anyKid, ok := n.children.Get(octet)

		// Free slot: store pfx right here, as fringe or leaf. This is the
		// leaf compression of BART, no nodes are created for the rest of
		// the path.
		if !ok {
			n.children.InsertAt(octet, newLeafOrFringe(d, pfx, val))
			return false
		}

		// Occupied slot: descend or resolve the collision.
		switch kid := anyKid.(type) {
		case *Node[T]:
			// Plain edge, the kid is at depth d+1 and on the path of pfx
			// (same octet). strideCount > d, so we can't overshoot.
			n, d = kid, d+1

		case *skip[T]:
			// Jump edge. We may descend only if the skipped octets match
			// pfx (covers) and pfx does not end above the jump target
			// (kid.depth <= strideCount).
			if kid.depth <= strideCount && kid.covers(a) {
				n, d = kid.node, kid.depth
				continue
			}

			// Split the jump, see Split in the package documentation.
			//
			// k is the depth of the new node mid:
			//  - commonOctets: the paths of pfx and the jump diverge at
			//    octet k, so mid must decide on that octet,
			//  - strideCount: or pfx ends earlier, then it goes into the
			//    prefix table of mid,
			//  - kid.depth: k can't reach the jump target, otherwise the
			//    jump would have covered pfx above.
			// Also k > d: pfx and the jump share the slot octet d.
			k := min(commonOctets(a, kid.base), kid.depth, strideCount) // d < k < kid.depth
			mid := new(Node[T])

			// The old jump continues below mid, at its own octet k.
			// Base and depth of a skip are absolute, so the same object
			// stays valid, the jump just got shorter. If mid is directly
			// above the target, the jump vanishes and a plain edge is used
			// (invariant 2).
			if kid.depth == k+1 {
				mid.children.InsertAt(kid.base.octet(k), kid.node) // the jump vanishes
			} else {
				mid.children.InsertAt(kid.base.octet(k), kid) // same skip, shorter jump
			}

			// mid takes the old slot, as plain edge or as new jump.
			n.children.InsertAt(octet, newEdge(mid, d, k, a))

			// Continue the loop in mid: pfx goes into its prefix table
			// (k == strideCount) or into a slot that is free for sure,
			// since the paths diverge at octet k.
			n, d = mid, k

		case *leaf[T]:
			// Same prefix: just update the value.
			if kid.prefix == pfx {
				kid.value = val
				return true
			}

			// Split the leaf, see Split in the package documentation.
			//
			// The new node mid gets both prefixes. Its depth k is the
			// first depth where the two prefixes can be told apart:
			//  - commonOctets: their paths diverge at octet k,
			//  - strideCount, leaf strideCount: or one of them ends
			//    earlier and goes into the prefix table of mid,
			//  - maxDepth: or both are host routes differing only in the
			//    last octet, then both become fringes at maxDepth.
			// Also k > d: both share the slot octet d.
			//
			// This is the decisive difference to BART: BART pushes the leaf
			// down one level and loops, which builds a chain of nodes for
			// every common octet. Here the split lands directly at depth k.
			la := toU128(kid.prefix.Addr())
			k := min(commonOctets(a, la), strideCount, kid.prefix.Bits()>>3, maxDepth) // k > d
			mid := new(Node[T])
			mid.placeLeaf(k, kid, la)
			n.children.InsertAt(octet, newEdge(mid, d, k, a))

			// Continue the loop in mid. pfx can't collide again: either one
			// of the two ends in mid's stride and goes into its prefix
			// table, or their octets differ at depth k.
			n, d = mid, k

		case *fringe[T]:
			// Same prefix: a fringe at depth d is the prefix of length
			// 8(d+1) on this path. Just update the value.
			if isFringe(d, pfxLen) {
				kid.value = val
				return true
			}

			// pfx is more specific and lies below the fringe. A node at
			// depth d+1 is needed now, and the fringe moves into it as its
			// default route, index 1, see Placement. No search for a
			// diverging depth is needed: the fringe ends exactly at d+1.
			mid := new(Node[T])
			mid.prefixes.InsertAt(1, kid.value)
			n.children.InsertAt(octet, mid)
			n, d = mid, d+1

		default:
			panic("logic error, wrong node type")
		}
	}
}

// placeLeaf puts the existing leaf l into the new and empty node n at depth
// d, during a split. la is the address of the leaf prefix.
//
// The leaf is placed by the placement rules as seen from depth d: into the
// prefix table if it ends in this stride, as fringe if it ends exactly with
// the slot octet, or as leaf otherwise. In the last case the leaf object is
// reused, a leaf stores its absolute prefix and is valid in any slot on its
// path.
func (n *Node[T]) placeLeaf(d int, l *leaf[T], la u128) {
	pfxLen := l.prefix.Bits()
	strideCount, modBits := divMod8(pfxLen)
	switch {
	case strideCount == d:
		n.prefixes.InsertAt(art.PfxToIdx(la.octet(d), modBits), l.value)
	case isFringe(d, pfxLen):
		n.children.InsertAt(la.octet(d), &fringe[T]{value: l.value})
	default:
		n.children.InsertAt(la.octet(d), l)
	}
}

// Delete removes pfx below the root n. pfx must be valid and masked.
// It reports whether pfx existed.
//
// Delete works in two phases:
//
//  1. Descend to the place of pfx, given by the placement rules, and record
//     the ancestors on a stack. Remove pfx there.
//  2. Walk the stack back up and restore invariant 1 by merging nodes that
//     were left with fewer than two entries, see Merge in the package
//     documentation.
func (n *Node[T]) Delete(pfx netip.Prefix) (exists bool) {
	is4 := pfx.Addr().Is4()
	pfxLen := pfx.Bits()
	strideCount, modBits := divMod8(pfxLen)
	a := toU128(pfx.Addr())

	// The ancestors of the current node, from the root down. For each we
	// need the node itself, its depth, and the slot octet through which we
	// descended: that slot gets the replacement during the merge.
	type frame struct {
		node  *Node[T]
		depth int
		octet uint8 // slot of the descent in node
	}
	var stack [maxTreeDepth]frame
	sp := 0

	// ---- phase 1: find and remove pfx ----

	// Loop invariant: n is a node at depth d on the path of pfx, d <= strideCount.
	d := 0
	for {
		// pfx ends in the stride of this node: it can only be in the
		// prefix table.
		if d == strideCount {
			if _, exists = n.prefixes.DeleteAt(art.PfxToIdx(a.octet(d), modBits)); !exists {
				return false
			}
			break
		}

		// pfx ends deeper: follow the slot of the next octet.
		octet := a.octet(d)
		anyKid, ok := n.children.Get(octet)
		if !ok {
			return false
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			// plain edge: remember the way back and descend
			stack[sp&depthMask] = frame{n, d, octet}
			sp++
			n, d = kid, d+1
			continue

		case *skip[T]:
			// Jump edge: pfx can only be below the target if the skipped
			// octets match and pfx does not end above the target. In both
			// other cases pfx is not in the trie: the jump says that
			// nothing else exists in this slot.
			if kid.depth > strideCount || !kid.covers(a) {
				return false
			}
			stack[sp&depthMask] = frame{n, d, octet}
			sp++
			n, d = kid.node, kid.depth
			continue

		case *leaf[T]:
			// a leaf holds exactly one prefix, it must be pfx
			if kid.prefix != pfx {
				return false
			}

		case *fringe[T]:
			// a fringe holds exactly the prefix of length 8(d+1) on this path
			if !isFringe(d, pfxLen) {
				return false
			}

		default:
			panic("logic error, wrong node type")
		}

		// found as leaf or fringe in this slot: remove it
		n.children.DeleteAt(octet)
		break
	}

	// ---- phase 2: merge bottom up ----
	//
	// n is the node at depth d that just lost an entry, a is on its path.
	// Only n can now violate invariant 1, its ancestors are unchanged. The
	// root is never merged, so the loop ends when the stack is empty.
	for sp > 0 {
		sp--
		parent := stack[sp&depthMask]

		switch n.entries() {
		case 0:
			// n is empty: remove it from the parent slot. The parent lost
			// an entry, so it may violate invariant 1 now: check it in the
			// next round.
			parent.node.children.DeleteAt(parent.octet)
			n, d = parent.node, parent.depth
			continue

		case 1:
			// n has a single entry left: replace n in the parent slot by
			// that entry. The parent keeps its number of entries (one slot
			// before, one slot after), so the merge ends here.
			parent.node.children.InsertAt(parent.octet, n.lastEntry(d, a, is4, parent.depth))
		}

		// two or more entries: n is fine, and so are all ancestors
		return true
	}
	return true
}

// lastEntry returns the replacement for the node n at depth d, which has
// exactly one entry left, as slot content for its parent at depth pd.
// a is any address on the path of n, its leading d octets are the base of n.
//
// See the table in Merge in the package documentation.
func (n *Node[T]) lastEntry(d int, a u128, is4 bool, pd int) any {
	base := a.mask(d)

	if n.children.Len() == 1 {
		octet, _ := n.children.FirstSet()
		switch kid := n.children.MustGet(octet).(type) {
		case *skip[T], *leaf[T]:
			// A skip stores the absolute base of its target, a leaf its
			// absolute prefix: both are valid in the parent slot as they
			// are, a simple pointer move. A skip stays a real jump, its
			// target is deeper than d+1 > pd+1.
			return kid

		case *Node[T]:
			// A plain kid at depth d+1 is now reached from the parent at
			// depth pd < d, so it becomes a real jump. Its base is the
			// base of n plus the slot octet.
			return &skip[T]{base: base.withOctet(d, octet).mask(d + 1), depth: d + 1, node: kid}

		case *fringe[T]:
			// A fringe is only valid at its own depth: its prefix of
			// length 8(d+1) would be a fringe in the parent only if the
			// parent were at depth d, which it isn't. So it becomes a leaf
			// with the prefix reconstructed from base and slot octet.
			pfx := netip.PrefixFrom(base.withOctet(d, octet).addr(is4), (d+1)*8)
			return &leaf[T]{value: kid.value, prefix: pfx}

		default:
			panic("logic error, wrong node type")
		}
	}

	// Exactly one prefix in the table. Reconstruct it from the base of n and
	// its ART index, then place it in the parent slot: as fringe, if it is
	// the default route of n (index 1, length 8d) and the parent is directly
	// above (pd == d-1), otherwise as leaf.
	idx, _ := n.prefixes.FirstSet()
	octet, relLen := art.IdxToPfx(idx)
	pfx := netip.PrefixFrom(base.withOctet(d, octet).addr(is4), d*8+int(relLen)).Masked()
	return newLeafOrFringe(pd, pfx, n.prefixes.MustGet(idx))
}

// Contains reports whether any prefix below the root n covers ip.
//
// Like Lookup, but any match will do, so no backtracking is needed: the
// first node with a covering prefix, or a fringe or matching leaf, decides.
func (n *Node[T]) Contains(ip netip.Addr) bool {
	octets := ip.AsSlice()
	if octets == nil {
		return false // invalid ip
	}

	// The address as u128 is only needed to verify jumps. It is converted
	// lazily on the first jump, dense tables rarely have any.
	var a u128
	haveA := false

	d := 0
	for {
		d &= depthMask // BCE
		octet := octets[d]

		// any prefix in this stride that covers the octet?
		if n.prefixes.Len() != 0 && n.prefixes.Overlaps(&lpm.LookupTbl[art.OctetToIdx(octet)]) {
			return true
		}

		anyKid, ok := n.children.Get(octet)
		if !ok {
			return false
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			n, d = kid, d+1
		case *fringe[T]:
			// a fringe covers everything below its slot
			return true
		case *leaf[T]:
			// a leaf is the only entry in its slot, nothing else below
			//
			// netip.Prefix.Contains is false for an address with zone,
			// strip it. Done here and not in a helper function: that would
			// not be inlinable. netip.Addr.WithZone("") isn't either,
			// PrefixFrom drops the zone and is.
			if !ip.Is4() {
				ip = netip.PrefixFrom(ip, 0).Addr()
			}
			return kid.prefix.Contains(ip)
		case *skip[T]:
			// The skipped octets must match, otherwise nothing below the
			// jump covers ip, and nothing else is in this slot.
			if !haveA {
				a, haveA = toU128(ip), true
			}
			if !kid.covers(a) {
				return false
			}
			n, d = kid.node, kid.depth
		default:
			panic("logic error, wrong node type")
		}
	}
}

// Lookup performs a longest-prefix match for ip below the root n.
//
// Phase 1 descends as deep as possible along ip and pushes every node on a
// stack. A fringe or a matching leaf ends the search at once: it is the only
// entry in its slot and more specific than every prefix in the nodes above.
// Phase 2 backtracks through the stack, the deepest prefix table with a
// covering prefix holds the longest match.
//
// Every node on the stack is on the path of ip: jumps are verified before
// descending. That's what makes the early returns in phase 1 correct.
func (n *Node[T]) Lookup(ip netip.Addr) (val T, ok bool) {
	octets := ip.AsSlice()
	if octets == nil {
		return val, false // invalid ip
	}

	// converted lazily on the first jump, see Contains
	var a u128
	haveA := false

	// Stack indexed by depth as in BART. Depths skipped by a jump simply
	// stay nil and are ignored when backtracking.
	var stack [maxTreeDepth]*Node[T]

	// ---- phase 1: descend ----
	d := 0
LOOP:
	for {
		d &= depthMask // BCE
		stack[d] = n

		anyKid, found := n.children.Get(octets[d])
		if !found {
			break
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			n, d = kid, d+1
		case *fringe[T]:
			return kid.value, true
		case *leaf[T]:
			// strip the zone for netip.Prefix.Contains, see Contains
			if !ip.Is4() {
				ip = netip.PrefixFrom(ip, 0).Addr()
			}
			if kid.prefix.Contains(ip) {
				return kid.value, true
			}
			// the leaf is the only entry in this slot, nothing deeper
			break LOOP
		case *skip[T]:
			if !haveA {
				a, haveA = toU128(ip), true
			}
			if !kid.covers(a) {
				// ip is not below the jump target, nothing deeper
				break LOOP
			}
			n, d = kid.node, kid.depth
		default:
			panic("logic error, wrong node type")
		}
	}

	// ---- phase 2: backtrack for the longest prefix match ----
	for ; d >= 0; d-- {
		d &= depthMask // BCE
		n = stack[d]
		if n == nil || n.prefixes.Len() == 0 {
			continue
		}
		// the highest set index of the intersection with the ancestors of
		// the octet's index is the longest match in this stride
		if top, hit := n.prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octets[d])]); hit {
			return n.prefixes.MustGet(top), true
		}
	}
	return val, false
}
