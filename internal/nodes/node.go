// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"encoding/binary"
	"net/netip"

	"github.com/gaissmai/bart/internal/art"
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
	Prefixes sparse.Array256[T]

	// the 256 slots, indexed by octet; the content of an occupied slot
	// is *Node[T] | *Skip[T] | *Leaf[T] | *Fringe[T], see Terms in doc.go
	Children sparse.Array256[any]
}

// skip is a jump edge to a node at depth > d+1, where d is the depth of the
// node whose slot holds the skip.
//
// base and depth are absolute: they describe the target node, not the slot.
// Therefore a skip is valid in every slot along its path and can be moved
// up or down unchanged, see Split and Merge in the package documentation.
type Skip[T any] struct {
	base  U128 // the base of the target node, masked to depth*8 bits
	depth int  // the depth of the target node
	node  *Node[T]
}

// leaf is a single prefix with its value, stored as far up in the trie as
// possible. Like a skip it is valid in every slot along its path.
type Leaf[T any] struct {
	Value  T
	Prefix netip.Prefix
}

// fringe is a single prefix of length 8(d+1) in a slot of a node at depth d.
// Its prefix is implied by the position (base + slot octet), so only the
// value is stored. Unlike a skip or leaf, a fringe is only valid at exactly
// this depth.
type Fringe[T any] struct {
	Value T
}

// IsEmpty reports whether n holds no prefixes and no children.
func (n *Node[T]) IsEmpty() bool {
	return n.Prefixes.Len() == 0 && n.Children.Len() == 0
}

// entries returns the number of prefixes plus the number of occupied slots.
// Invariant 1 demands at least 2 for every node except the root.
func (n *Node[T]) entries() int {
	return n.Prefixes.Len() + n.Children.Len()
}

// Covers reports whether the skip base covers a, i.e. whether the address a
// is below the jump target.
func (s *Skip[T]) Covers(a U128) bool {
	return a.equalTo(s.base, s.depth)
}

// Contains4 and Contains6 report whether the leaf prefix pfx contains an
// address. They replace netip.Prefix.Contains on the hot path of the
// lookups, which is too complex to inline (cost 182): it checks validity,
// zone and IP version, all known there. A leaf prefix is valid, it has the
// IP version of its trie, and the address comes from the octets of
// netip.Addr.AsSlice, without zone. What remains: are the leading Bits()
// bits of the address and of the prefix address equal?
//
// Two functions, one per IP version, picked by the caller with
// len(octets): one function with a branch on the version is too expensive
// to inline. Plain functions on netip.Prefix, not methods of the generic
// Leaf, they don't need T.
//
// The prefix address is read with As16 for both versions, As4 is more
// expensive, it may panic. For IPv4, As16 gives ::ffff:a.b.c.d, the IPv4
// octets are the last four.
//
// Both are close to the inline budget of 80, TestInlinedHotPath in the
// root package fails if they are no longer inlined.

// Contains4 is the IPv4 version, octets are the 4 octets of the address.
// Inline cost 62.
func Contains4(pfx netip.Prefix, octets []byte) bool {
	p := pfx.Addr().As16()

	// XOR: a one at every differing bit. The shift drops the bits behind
	// the prefix length; bits is 9..32, a leaf is never the default route.
	x := binary.BigEndian.Uint32(octets[:4]) ^ binary.BigEndian.Uint32(p[12:])
	return x>>(32-uint(pfx.Bits())) == 0
}

// Contains6 is the IPv6 version, a is the address, see OctetsToU128.
// Inline cost 76.
//
// As in Contains4, but per half of the 128 bits: XOR and drop the bits
// behind the prefix. In hi the prefix covers min(bits, 64) bits, in lo the
// rest. A shift by 64 yields 0 in Go: for bits <= 64 lo drops out
// completely, for bits >= 64 nothing of hi is dropped.
//
// One expression on purpose, without temporary variables: they raise the
// inline cost above the budget (87).
func Contains6(pfx netip.Prefix, a U128) bool {
	p, bits := pfx.Addr().As16(), uint(pfx.Bits())
	return (a.hi^binary.BigEndian.Uint64(p[:8]))>>(64-min(bits, 64))|
		(a.lo^binary.BigEndian.Uint64(p[8:]))>>(128-max(bits, 64)) == 0
}

// Depth returns the depth of the jump target.
func (s *Skip[T]) Depth() int {
	return s.depth
}

// Target returns the jump target node.
func (s *Skip[T]) Target() *Node[T] {
	return s.node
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
func newEdge[T any](kid *Node[T], d, kd int, path U128) any {
	if kd == d+1 {
		return kid
	}
	return &Skip[T]{base: path.mask(kd), depth: kd, node: kid}
}

// newLeafOrFringe returns the slot content for a single prefix in a free
// slot at depth d, following the placement rules.
func newLeafOrFringe[T any](d int, pfx netip.Prefix, val T) any {
	if isFringe(d, pfx.Bits()) {
		return &Fringe[T]{Value: val}
	}
	return &Leaf[T]{Value: val, Prefix: pfx}
}

// placeLeaf puts the existing leaf l into the new and empty node n at depth
// d, during a split. la is the address of the leaf prefix.
//
// The leaf is placed by the placement rules as seen from depth d: into the
// prefix table if it ends in this stride, as fringe if it ends exactly with
// the slot octet, or as leaf otherwise. In the last case the leaf object is
// reused, a leaf stores its absolute prefix and is valid in any slot on its
// path.
func (n *Node[T]) placeLeaf(d int, l *Leaf[T], la U128) {
	pfxLen := l.Prefix.Bits()
	strideCount, modBits := divMod8(pfxLen)
	switch {
	case strideCount == d:
		n.Prefixes.InsertAt(art.PfxToIdx(la.octet(d), modBits), l.Value)
	case isFringe(d, pfxLen):
		n.Children.InsertAt(la.octet(d), &Fringe[T]{Value: l.Value})
	default:
		n.Children.InsertAt(la.octet(d), l)
	}
}

// lastEntry returns the replacement for the node n at depth d, which has
// exactly one entry left, as slot content for its parent at depth pd.
// a is any address on the path of n, its leading d octets are the base of n.
//
// See the table in Merge in the package documentation.
func (n *Node[T]) lastEntry(d int, a U128, is4 bool, pd int) any {
	// a is any address on the path of n, its leading d octets are the base
	base := a.mask(d)

	if n.Children.Len() == 1 {
		octet, _ := n.Children.FirstSet()
		switch kid := n.Children.MustGet(octet).(type) {
		case *Skip[T], *Leaf[T]:
			// A skip stores the absolute base of its target, a leaf its
			// absolute prefix: both are valid in the parent slot as they
			// are, a simple pointer move. A skip stays a real jump, its
			// target is deeper than d+1 > pd+1.
			return kid

		case *Node[T]:
			// A plain kid at depth d+1 is now reached from the parent at
			// depth pd < d, so it becomes a real jump. Its base is the
			// base of n plus the slot octet, masked to d+1 octets.
			kidBase := base.withOctet(d, octet).mask(d + 1)
			return &Skip[T]{base: kidBase, depth: d + 1, node: kid}

		case *Fringe[T]:
			// A fringe is only valid at its own depth: its prefix of
			// length 8(d+1) would be a fringe in the parent only if the
			// parent were at depth d, which it isn't. So it becomes a leaf
			// with the prefix reconstructed from base and slot octet.
			return &Leaf[T]{Value: kid.Value, Prefix: fringePrefix(base, d, octet, is4)}

		default:
			panic("logic error, wrong node type")
		}
	}

	// Exactly one prefix in the table. Reconstruct it from the base of n and
	// its ART index, then place it in the parent slot: as fringe, if it is
	// the default route of n (index 1, length 8d) and the parent is directly
	// above (pd == d-1), otherwise as leaf.
	idx, _ := n.Prefixes.FirstSet()
	return newLeafOrFringe(pd, tablePrefix(base, d, idx, is4), n.Prefixes.MustGet(idx))
}
