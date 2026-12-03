// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

// Package nodes2 implements the trie nodes of [bart.Table2]: the BART
// multibit trie with leaf and fringe compression, extended by internal path
// compression via skip edges.
//
// # Node types
//
// The node is the BART node: an ART prefix table for the relative prefix
// lengths /0../7 of its stride, plus 256 child slots. It knows neither its
// depth nor its base prefix; on hot paths the depth is tracked while
// descending.
//
// A child slot of a node at depth d holds one of:
//
//	*Node[T]:   plain edge, the kid is at depth d+1
//	*skip[T]:   jump edge, the kid is at depth skip.depth > d+1; the skipped
//	            octets are implied by skip.base
//	*leaf[T]:   a path compressed prefix with value
//	*fringe[T]: the prefix base+octet with length 8(d+1), implied by position
//
// Jumps are detected by the type switch alone, without touching the kid
// node. Only jump edges pay for the base prefix, one small object each.
//
// # Placement
//
// A prefix of length L (strideCount s = L/8), seen from a node at depth d:
//
//	s == d                  -> prefix table, index art.PfxToIdx(octet[d], L%8)
//	free slot, L == 8(d+1)  -> fringe
//	free slot, otherwise    -> leaf
//
// # Invariants
//
//   - Every node except the root has at least two entries (prefixes plus
//     children of any kind). The number of nodes is bounded by about 2N.
//   - A skip edge is only used for real jumps (depth > d+1).
//   - The structure is canonical: it depends only on the set of prefixes,
//     not on the order of inserts and deletes.
//
// Collisions never create node chains: a split creates at most one node, at
// the first diverging depth.
//
// # Copy-on-write (planned)
//
// Skip, leaf and fringe objects are designed to be treated as immutable by
// the persistent and transactional variants: they are replaced, never
// changed, so cloned nodes may share them. All node mutations of Insert and
// Delete happen on the nodes recorded along the descent, which is the place
// to hook in cloning.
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
type Node[T any] struct {
	prefixes sparse.Array256[T]
	children sparse.Array256[any] // *Node[T] | *skip[T] | *leaf[T] | *fringe[T]
}

// skip is a jump edge to a node at depth > d+1.
type skip[T any] struct {
	base  u128 // masked to depth*8 bits
	depth int
	node  *Node[T]
}

// leaf is a path compressed prefix.
type leaf[T any] struct {
	value  T
	prefix netip.Prefix
}

// fringe is a stride aligned prefix, its prefix is implied by its position.
type fringe[T any] struct {
	value T
}

// IsEmpty reports whether n holds no prefixes and no children.
func (n *Node[T]) IsEmpty() bool {
	return n.prefixes.Len() == 0 && n.children.Len() == 0
}

func (n *Node[T]) entries() int {
	return n.prefixes.Len() + n.children.Len()
}

// covers reports whether the skip base covers a.
func (s *skip[T]) covers(a u128) bool {
	return a.equalTo(s.base, s.depth)
}

// divMod8 splits a prefix length into strideCount (0..16) and modBits (0..7).
func divMod8(pfxLen int) (strideCount int, modBits uint8) {
	return pfxLen >> 3, uint8(pfxLen & 7)
}

// isFringe reports whether a prefix of length pfxLen is a fringe in a slot
// of a node at depth d.
func isFringe(d, pfxLen int) bool {
	return pfxLen&7 == 0 && pfxLen>>3 == d+1
}

// newEdge returns the slot content for kid at depth kd, below a node at
// depth d. path is any address on the path to kid.
func newEdge[T any](kid *Node[T], d, kd int, path u128) any {
	if kd == d+1 {
		return kid
	}
	return &skip[T]{base: path.mask(kd), depth: kd, node: kid}
}

// newLeafOrFringe returns the slot content for pfx in a slot at depth d.
func newLeafOrFringe[T any](d int, pfx netip.Prefix, val T) any {
	if isFringe(d, pfx.Bits()) {
		return &fringe[T]{value: val}
	}
	return &leaf[T]{value: val, prefix: pfx}
}

// Insert adds or updates pfx below the root n. pfx must be valid and masked.
// It reports whether pfx already existed.
func (n *Node[T]) Insert(pfx netip.Prefix, val T) (exists bool) {
	pfxLen := pfx.Bits()
	strideCount, modBits := divMod8(pfxLen)
	a := toU128(pfx.Addr())
	maxDepth := pfx.Addr().BitLen()/8 - 1

	d := 0
	for {
		if d == strideCount {
			return n.prefixes.InsertAt(art.PfxToIdx(a.octet(d), modBits), val)
		}

		octet := a.octet(d)
		anyKid, ok := n.children.Get(octet)
		if !ok {
			n.children.InsertAt(octet, newLeafOrFringe(d, pfx, val))
			return false
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			n, d = kid, d+1 // strideCount > d, so strideCount >= d+1

		case *skip[T]:
			if kid.depth <= strideCount && kid.covers(a) {
				n, d = kid.node, kid.depth
				continue
			}
			// split the jump at the first diverging depth, or where pfx ends
			k := min(commonOctets(a, kid.base), kid.depth, strideCount) // d < k < kid.depth
			mid := new(Node[T])
			if kid.depth == k+1 {
				mid.children.InsertAt(kid.base.octet(k), kid.node) // the jump vanishes
			} else {
				mid.children.InsertAt(kid.base.octet(k), kid) // same skip, shorter jump
			}
			n.children.InsertAt(octet, newEdge(mid, d, k, a))
			n, d = mid, k

		case *leaf[T]:
			if kid.prefix == pfx {
				kid.value = val
				return true
			}
			// split directly at the first diverging depth, no chains
			la := toU128(kid.prefix.Addr())
			k := min(commonOctets(a, la), strideCount, kid.prefix.Bits()>>3, maxDepth) // k > d
			mid := new(Node[T])
			mid.placeLeaf(k, kid, la)
			n.children.InsertAt(octet, newEdge(mid, d, k, a))
			n, d = mid, k // pfx can't collide again in mid

		case *fringe[T]:
			if isFringe(d, pfxLen) {
				kid.value = val
				return true
			}
			// pfx is more specific: the fringe becomes the default route
			// (idx 1) of a new node one level down
			mid := new(Node[T])
			mid.prefixes.InsertAt(1, kid.value)
			n.children.InsertAt(octet, mid)
			n, d = mid, d+1

		default:
			panic("logic error, wrong node type")
		}
	}
}

// placeLeaf puts an existing leaf into the new and empty node n at depth d,
// reusing the leaf object if it stays a leaf.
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
func (n *Node[T]) Delete(pfx netip.Prefix) (exists bool) {
	is4 := pfx.Addr().Is4()
	pfxLen := pfx.Bits()
	strideCount, modBits := divMod8(pfxLen)
	a := toU128(pfx.Addr())

	// the ancestors of the current node, for restoring the invariant
	type frame struct {
		node  *Node[T]
		depth int
		octet uint8 // slot of the descent in node
	}
	var stack [maxTreeDepth]frame
	sp := 0

	d := 0
	for {
		if d == strideCount {
			if _, exists = n.prefixes.DeleteAt(art.PfxToIdx(a.octet(d), modBits)); !exists {
				return false
			}
			break
		}

		octet := a.octet(d)
		anyKid, ok := n.children.Get(octet)
		if !ok {
			return false
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			stack[sp&depthMask] = frame{n, d, octet}
			sp++
			n, d = kid, d+1
			continue

		case *skip[T]:
			if kid.depth > strideCount || !kid.covers(a) {
				return false
			}
			stack[sp&depthMask] = frame{n, d, octet}
			sp++
			n, d = kid.node, kid.depth
			continue

		case *leaf[T]:
			if kid.prefix != pfx {
				return false
			}

		case *fringe[T]:
			if !isFringe(d, pfxLen) {
				return false
			}

		default:
			panic("logic error, wrong node type")
		}

		n.children.DeleteAt(octet)
		break
	}

	// Restore the invariant bottom up. n is at depth d, a is on its path.
	// Mostly pointer moves; skip and leaf objects keep their meaning in
	// every slot along their path.
	for sp > 0 {
		sp--
		parent := stack[sp&depthMask]

		switch n.entries() {
		case 0:
			parent.node.children.DeleteAt(parent.octet)
			n, d = parent.node, parent.depth
			continue
		case 1:
			parent.node.children.InsertAt(parent.octet, n.lastEntry(d, a, is4, parent.depth))
		}
		return true
	}
	return true
}

// lastEntry returns the replacement for the node n at depth d with exactly
// one entry, as slot content in a parent at depth pd. a is on the path of n.
func (n *Node[T]) lastEntry(d int, a u128, is4 bool, pd int) any {
	base := a.mask(d)

	if n.children.Len() == 1 {
		octet, _ := n.children.FirstSet()
		switch kid := n.children.MustGet(octet).(type) {
		case *skip[T], *leaf[T]:
			// pointer move: absolute base or prefix, valid in the parent slot
			return kid
		case *Node[T]:
			// a plain kid at depth d+1 becomes a jump from the parent
			return &skip[T]{base: base.withOctet(d, octet).mask(d + 1), depth: d + 1, node: kid}
		case *fringe[T]:
			// a fringe at depth d is never a fringe at the parent depth
			pfx := netip.PrefixFrom(base.withOctet(d, octet).addr(is4), (d+1)*8)
			return &leaf[T]{value: kid.value, prefix: pfx}
		default:
			panic("logic error, wrong node type")
		}
	}

	// exactly one prefix in the table
	idx, _ := n.prefixes.FirstSet()
	octet, relLen := art.IdxToPfx(idx)
	pfx := netip.PrefixFrom(base.withOctet(d, octet).addr(is4), d*8+int(relLen)).Masked()
	return newLeafOrFringe(pd, pfx, n.prefixes.MustGet(idx))
}

// Contains reports whether any prefix below the root n covers ip.
func (n *Node[T]) Contains(ip netip.Addr) bool {
	octets := ip.AsSlice()
	if octets == nil {
		return false
	}

	var a u128 // converted on the first jump only
	haveA := false

	d := 0
	for {
		d &= depthMask // BCE
		octet := octets[d]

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
			return true
		case *leaf[T]:
			return kid.prefix.Contains(stripZone(ip))
		case *skip[T]:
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
func (n *Node[T]) Lookup(ip netip.Addr) (val T, ok bool) {
	octets := ip.AsSlice()
	if octets == nil {
		return val, false
	}

	var a u128 // converted on the first jump only
	haveA := false

	// stack indexed by depth as in BART; depths skipped by a jump stay nil
	var stack [maxTreeDepth]*Node[T]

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
			if kid.prefix.Contains(stripZone(ip)) {
				return kid.value, true
			}
			break LOOP
		case *skip[T]:
			if !haveA {
				a, haveA = toU128(ip), true
			}
			if !kid.covers(a) {
				break LOOP
			}
			n, d = kid.node, kid.depth
		default:
			panic("logic error, wrong node type")
		}
	}

	// backtracking for the longest prefix match in the prefix tables
	for ; d >= 0; d-- {
		d &= depthMask // BCE
		n = stack[d]
		if n == nil || n.prefixes.Len() == 0 {
			continue
		}
		if top, hit := n.prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octets[d])]); hit {
			return n.prefixes.MustGet(top), true
		}
	}
	return val, false
}

// stripZone removes an IPv6 zone, netip.Prefix.Contains is false otherwise.
// It is only called on leaf hits, IPv4 addresses are returned unchanged.
func stripZone(ip netip.Addr) netip.Addr {
	if ip.Is4() {
		return ip
	}
	// netip.Addr.WithZone("") is not inlinable, PrefixFrom drops the zone
	return netip.PrefixFrom(ip, 0).Addr()
}
