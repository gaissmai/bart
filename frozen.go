// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

// A frozen table is an immutable copy of a Table for fast lookups. This
// comment describes the layout for maintenance; for the use see Frozen.
//
// # Why a second structure
//
// A lookup descends the trie level by level, an IPv4 lookup in a full
// Internet table about three levels. The time goes into the change from
// one level to the next: where the next node is in memory is only known
// after the current node is read, the slot bit tested, the rank counted
// and the slot loaded. These loads depend on each other and cannot
// overlap, every level costs at least one full memory access; the work
// inside a node sits on that critical path.
//
// A flat layout without pointers removes the extra loads inside a level,
// the interface value and the heap object of a fringe or leaf: that alone
// saved only 3% (but two thirds of the memory), the change of level stays,
// through an index instead of a pointer. What pays is fewer level changes:
// direct pointing over the first 16 bits removes two of the about three
// levels of an IPv4 lookup, about -30%. In a mutable, persistent Table
// direct pointing would cost a copy of the arrays on every persistent
// update and would touch every mutating function; frozen it is built once.
//
// The second gain is that a lookup does not search for the longest match
// in the node where it ends. A node has exactly one path from the root, so for
// each of its 256 octets the longest match is fixed, as long as nothing deeper
// matches: Freeze finds it once and stores its value. The descent keeps nothing but
// the node and the depth and reads one value where it ends. It has no branch
// on where the match is, a prefix of this node, one above or a fringe: with
// random addresses such a branch has no pattern, the CPU mispredicts it. The
// idea is from Poptrie (Asai and Ohara, 2015).
//
// # Layout
//
// The nodes, leaves and jumps (skips) are those of the table, see the terms
// in internal/nodes/doc.go. But a node has no prefixes any more, only their
// result, and flat arrays indexed by uint32 replace the pointers:
//
//	children []ref          the children of all nodes, see below
//	nodes    []frozenNode   the nodes: two bitsets and their offsets
//	leaves   []frozenLeaf   value, base and length of each leaf
//	skips    []frozenSkip   base, depth and target node of each jump
//	values   []T            the longest matches of all nodes, see below
//	matches  []bitset64     a bit per value, not set for no match
//
// A node is an index into nodes. It answers two questions for an octet:
//
//   - Is there anything below, a node, leaf or jump? hasChild has a bit for
//     each octet with a child. A fringe is no child, only a longest match.
//   - If nothing below matches, what is the longest match? The 256 octets
//     are cut into ranges, each with the same longest match for all of its
//     octets. valueBounds has a bit for the last octet of each range, 255 is
//     always one.
//
// For example the node of 10.1.0.0/16, with this prefix, 10.1.2.0/23 and the
// fringe 10.1.7.0/24:
//
//	octets         0-1   2-3   4-6    7   8-255
//	longest match  /16   /23   /16   /24   /16
//	valueBounds      1     3     6    7    255
//
// Without the /16, the first, third and last range would have the longest
// match of the nodes above, or none.
//
// Each bit of hasChild has an element in children, each bit of valueBounds
// one in values, for each node a contiguous run in bitset order. Instead of a
// pointer to the run and a rank cache, a node stores for each of the 4 bitset
// words w where its elements begin (childOffset, valueOffset). The index for
// octet i is then, in both arrays:
//
//	childOffset[w] + popcount(hasChild[w] & (1<<(i&63) - 1)),  w = i>>6
//	valueOffset[w] + popcount(valueBounds[w] & (1<<(i&63) - 1))
//
// one load, one popcount, one add. For a value the popcount is the number of
// ranges that end in front of the octet.
//
// A level of the descent needs one word of the bitsets and its offsets,
// nothing else of the node: frozenNode keeps them together, word by word
// (frozenWord). A word has 24 bytes, a node 96, so one of the four words of a
// node crosses a cache line. With words of 32 bytes none would, but a node
// would take 128 bytes: a large table that just fits into the L3 no longer
// fits.
//
// A child is a ref, an uint32: the kind in the top 3 bits (kindNode,
// kindLeaf, kindSkip) and the index into nodes, leaves or skips in the low
// bits. This replaces the interface value and the type switch of the table.
//
// A value is stored for each range, so more than once if a prefix is cut
// into several ranges or is the match from above in the nodes below it. For a
// full Internet table these are 12% more values than prefixes for IPv4 and
// 32% for IPv6. There are never more than three per prefix: a prefix adds at
// most two ranges to those of its node, a node without prefixes has one, and
// with path compression there are no more nodes than prefixes.
//
// Not stored: each value only once, with an index per range. The value would
// have to wait for the load of its index, lookups got up to 51% slower.
//
// # Direct pointing
//
// For an IP version with at least frozenDirMin prefixes, two arrays over the
// first two octets, 65,536 entries each:
//
//	dir[key]       what the walk of Lookup through depth 0 and 1 ends
//	               with, for key = octet0<<8 | octet1, also a ref: a final
//	               value, a miss, the node at depth 2 to continue with, or
//	               a leaf or jump to check first
//	fallback[key]  for a key whose walk goes on (a node, leaf or jump):
//	               the longest match of depth 0 and 1, as ref: its value, or
//	               a miss for none. Lookup reads it only when a leaf or jump
//	               does not match; the node at depth 2 has it in its values.
//	               For a final entry it is not needed and a miss.
//
// Both are computed once by directPointing, by doing the walk of Lookup
// for depth 0 and 1 for all 65,536 keys. Together they cost 512 KiB per IP
// version; below frozenDirMin prefixes a lookup starts at the root instead.
//
// # Lookup
//
// Descend along the octets as long as there is a child, return at a leaf that
// matches. When the descent ends in node n, without a child for the octet or
// after a leaf or jump that does not match, the value of n for this octet is
// the longest match.
//
// With direct pointing the descent starts at depth 2, or at the target of a
// jump; fallback[key] is only needed for a leaf or jump in dir that does not
// match.
//
// # Contains
//
// Contains is Lookup without the values: it ends with the bit in matches.
//
// # Lite
//
// Lite.Freeze does not use this layout: a LiteFrozen has only Contains and
// needs no values, see frozen_lite.go.

import (
	"math/bits"
	"net/netip"
	"slices"

	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/bitset"
	"github.com/gaissmai/bart/internal/lpm"
	"github.com/gaissmai/bart/internal/nodes"
)

// frozenDirMin is the minimum number of prefixes of an IP version for
// direct pointing. Its arrays cost a fixed 512 KiB per IP version: for a
// table of a few thousand prefixes that is most of the frozen copy, for
// some 10,000 prefixes about half of it, for a full table about 5%. A
// LiteFrozen has only dir, 256 KiB, but is smaller itself.
// They pay off anyway: a lookup is faster with them at every size, by a
// quarter to a third, in the caches and out of them. Below 1,024 prefixes
// the arrays would be nearly all of the memory for a trie that is shallow
// and in the caches anyway.
const frozenDirMin = 1024

// Frozen is an immutable copy of a Table for fast lookups, made by
// [Table.Freeze]. For a Lite see [LiteFrozen].
//
// On a full Internet table, a lookup with a match takes about 60% less time
// than on the Table for IPv4 and 40% less for IPv6, if the data is in the
// CPU caches; over the whole IPv4 table it is four times as fast. With
// pointers as values, the frozen copy needs less than half the memory for
// IPv4 and 60% for IPv6.
//
// It keeps the longest match of every address, not the prefixes. A value
// may be stored more than once, in total there are at most three times as
// many values as prefixes: if T is large, use pointers, or indices into a
// slice of your own.
//
// The trie is compiled into flat arrays, linked by indices instead of
// pointers. For an IP version with at least 1,024 prefixes, one array
// access resolves the first 16 bits of an address (direct pointing). This
// needs two arrays, together 512 KiB per IP version, so with a few thousand
// prefixes the frozen copy is larger than the table. With fewer than 1,024,
// a lookup starts at the root.
//
// A frozen table never changes. Use it for large tables that are read much
// more often than they change, e.g. a forwarding table: keep the Table for
// updates, freeze it, and publish the copy, e.g. with atomic.Pointer. The
// readers use the frozen copy without locks while the next one is made.
// Freezing the full IPv4 Internet table takes about 60 ms with pointer
// values: freeze after a batch of updates, not after each one.
//
//	var fib atomic.Pointer[bart.Frozen[*Route]]
//	fib.Store(rib.Freeze()) // before the readers start, also with an empty rib
//
//	// writer, after a batch of updates
//	fib.Store(rib.Freeze())
//
//	// readers
//	route, ok := fib.Load().Lookup(ip)
//
// With [Table.AggregatePersist] before it, rib.AggregatePersist().Freeze(),
// the frozen copy is even smaller, and every lookup gives the same result.
// If T has an Equal method, the value may be another one that is equal, see
// there.
//
// The frozen copy has its own trie, but the values are copied by
// assignment: a pointer points to the same object as in the table, see
// [Table.Freeze].
//
// The zero value and a nil *Frozen are not valid, use [Table.Freeze].
type Frozen[T any] struct {
	// root node per IP version, noNode for an empty version
	root4, root6 uint32

	// direct pointing per IP version, nil below frozenDirMin prefixes, see
	// the layout description at the top of this file: where to go on after
	// the first two octets
	dir4, dir6 []ref

	// for a key of dir whose walk goes on, the longest match of depth 0 and
	// 1, kindValue or kindMiss, needed only when a leaf or jump in dir does
	// not match
	fallback4, fallback6 []ref

	// the children of all nodes, a run per node
	children []ref

	// what the refs point into; a run of values per node, see frozenWord
	nodes  []frozenNode
	leaves []frozenLeaf[T]
	skips  []frozenSkip
	values []T

	// a bit per value, not set if it stands for no match, see isMatch
	matches []bitset64
}

// frozenNode is a node of the table, see the layout description at the top
// of this file, 96 bytes.
type frozenNode struct {
	words [4]frozenWord
}

// frozenWord is word w of the two bitsets of a node and where its children and
// values begin, everything a level of the descent reads: 24 bytes.
type frozenWord struct {
	// hasChild has a bit per octet with a node, leaf or jump below
	hasChild bitset64

	// valueBounds has a bit for the last octet of each range, the octets
	// with the same longest match: one bit, one element in values
	valueBounds bitset64

	// childOffset is where the children of this word begin in children,
	// valueOffset where its values begin in values
	childOffset uint32
	valueOffset uint32
}

// frozenLeaf is a leaf of the table: the complete prefix, a leaf may sit in
// a slot above the stride it ends in.
//
// The prefix is stored as base and length, as in nodes.Leaf, see there:
// the check in the lookup is nodes.CoversBits on the octets, ip is not
// live over the descent. That made the frozen lookups 6% faster. The IP
// version is not stored, the lookup knows it; prefix needs it.
//
// The value comes first, as in nodes.Leaf: a zero-size last field gets
// padding, so that its address does not point past the struct.
type frozenLeaf[T any] struct {
	value T
	base  nodes.U128 // masked to bits
	bits  uint8      // the prefix length
}

// prefix returns the prefix of the leaf as netip.Prefix.
func (lf *frozenLeaf[T]) prefix(is4 bool) netip.Prefix {
	return netip.PrefixFrom(lf.base.Addr(is4), int(lf.bits))
}

// frozenSkip is a jump of the table to the node at depth with this base.
type frozenSkip struct {
	base  nodes.U128 // masked to depth*8 bits, see nodes.Skip
	depth int        // int as in nodes.Skip, no conversion; padded anyway
	node  uint32     // index of the target node
}

// ref says what comes next in a lookup: the kind in the top 3 bits and the
// index into nodes, values, leaves or skips in the low 29 bits, see idx.
// children, dir and fallback are refs.
type ref uint32

// kind says what the index of a ref points into.
type kind uint8

const (
	kindMiss  kind = iota // no match, without an index
	kindValue             // the longest match: the value with this index
	kindNode              // continue at this node
	kindLeaf              // check this leaf
	kindSkip              // check this jump and continue at its target
)

const (
	kindShift = 29
	idxMask   = 1<<kindShift - 1
)

// noMatch is the zero ref, of kindMiss: a fresh dir means no match anywhere.
// It is never a child, neither is a ref of kindValue.
const noMatch ref = 0

// newRef returns the ref of kind k with index i, which idx has checked.
func newRef(k kind, i uint32) ref { return ref(k)<<kindShift | ref(i) }

func (r ref) kind() kind  { return kind(r >> kindShift) }
func (r ref) idx() uint32 { return uint32(r & idxMask) }

// noNode is the root of an empty IP version.
const noNode = ^uint32(0)

// idx converts a length or count of the arrays to an index. Every index
// must fit into the 29 bits of a ref: with more than 2^29 elements in an
// array, about 48 GiB of nodes, freezing panics instead of corrupting the
// indices. All int -> uint32 conversions of Freeze go through here.
func idx(n int) uint32 {
	if n < 0 || n > idxMask {
		panic("bart: table too large to freeze")
	}
	return uint32(n)
}

// run returns the index of the first element of a run of n elements that
// starts at index start, the runs of children and values of a node. Not only
// the start, every index of the run must fit: the last one is checked too, an
// index equal to idxMask is still valid.
func run(start, n int) uint32 {
	if n > 0 {
		idx(start + n - 1) // panics if the last index does not fit
	}
	return idx(start)
}

// bitset64 is one word of a bitset of the 256 octets of a node. Its methods
// take the octet itself, the caller has chosen the word.
type bitset64 uint64

// test reports whether bit i is set.
func (b bitset64) test(i uint8) bool {
	return b&(1<<(i&63)) != 0
}

// rank returns the number of set bits below bit i in this word.
func (b bitset64) rank(i uint8) uint32 {
	return popcount(uint64(b & (1<<(i&63) - 1)))
}

// popcount is bits.OnesCount64 as uint32, for the index arithmetic. The
// count of a 64-bit word is at most 64, the conversion cannot overflow.
// Inlined, it costs nothing in Lookup and Contains.
func popcount(w uint64) uint32 {
	return uint32(bits.OnesCount64(w)) //nolint:gosec // G115: 0..64
}

// Freeze returns an immutable copy of t for fast lookups, see [Frozen].
// t is not changed and can still be used and modified: the frozen copy has
// its own trie and shares no nodes with t.
//
// The values are copied by assignment, as by every method except
// [Table.Clone]; a Clone method of T is not used. If T is or holds a
// pointer, e.g. Table[*Route], t and the frozen copy share what it points
// to: a change of such a shared object in place is visible through
// [Frozen.Lookup] too. Do not modify shared values in place, store new
// ones in t and freeze again, as the snapshot pattern of Frozen does.
func (t *Table[T]) Freeze() *Frozen[T] {
	// Initialize the frozen table here to allow the caller to take
	// advantage of mid-stack inlining to eliminate this allocation.
	f := &Frozen[T]{root4: noNode, root6: noNode}
	t.freeze(f, frozenDirMin)
	return f
}

// freeze is Freeze with the threshold for direct pointing as parameter,
// the tests freeze the same table with and without direct pointing.
func (t *Table[T]) freeze(f *Frozen[T], dirMin int) {
	if t.root4 != nil {
		f.root4 = f.freezeNode(t.root4, noMatch)
		if t.size4 >= dirMin {
			f.dir4, f.fallback4 = f.directPointing(f.root4)
		}
	}
	if t.root6 != nil {
		f.root6 = f.freezeNode(t.root6, noMatch)
		if t.size6 >= dirMin {
			f.dir6, f.fallback6 = f.directPointing(f.root6)
		}
	}

	// The arrays grew by append and have spare capacity, up to a quarter
	// for large arrays, up to half for small ones; a frozen table never
	// grows, copy them to their exact length.
	f.children = slices.Clone(f.children)
	f.nodes = slices.Clone(f.nodes)
	f.leaves = slices.Clone(f.leaves)
	f.skips = slices.Clone(f.skips)
	f.values = slices.Clone(f.values)
	f.matches = slices.Clone(f.matches)
}

// freezeNode appends n and, recursively, everything below it to the arrays
// and returns the index of n. above is the longest match above n, the value
// of the octets that no prefix of n covers.
func (f *Frozen[T]) freezeNode(n *nodes.Node[T], above ref) uint32 {
	// The index of n first: the kids below get the following indices.
	self := idx(len(f.nodes))
	f.nodes = append(f.nodes, frozenNode{})

	// A range ends in front of each prefix and fringe and at its last octet.
	// There the longest match always changes: inside it is this prefix or a
	// longer one in it, outside neither of them covers the octet.
	var bounds bitset.BitSet256
	addBounds := func(first, last uint8) {
		if first > 0 {
			bounds.Set(first - 1)
		}
		bounds.Set(last)
	}
	bounds.Set(255)
	for i := range n.Prefixes.All() {
		addBounds(art.IdxToRange(i))
	}
	hasChild := n.Children.BitSet256
	for octet, kid := range n.Children.All() {
		if _, ok := kid.(*nodes.Fringe[T]); ok {
			addBounds(octet, octet)
			hasChild.Clear(octet)
		}
	}

	// The runs of this node in children and values: contiguous, the kids
	// append their own behind them.
	firstChild := run(len(f.children), hasChild.OnesCount())
	nextChild, nextValue := firstChild, run(len(f.values), bounds.OnesCount())
	var nd frozenNode
	for w := range 4 {
		nd.words[w] = frozenWord{
			hasChild:    bitset64(hasChild[w]),
			valueBounds: bitset64(bounds[w]),
			childOffset: nextChild,
			valueOffset: nextValue,
		}
		nextChild += popcount(hasChild[w])
		nextValue += popcount(bounds[w])
	}
	f.nodes[self] = nd
	f.children = append(f.children, make([]ref, nextChild-firstChild)...)

	// a value per range, the longest match of its last octet
	for octet := range bounds.All() {
		f.appendMatch(n, octet, above)
	}

	i := firstChild
	for octet, kid := range n.Children.All() {
		var child ref // kid, frozen
		switch kid := kid.(type) {
		case *nodes.Fringe[T]:
			continue // a range, see above
		case *nodes.Node[T]:
			child = newRef(kindNode, f.freezeNode(kid, f.match(self, octet)))
		case *nodes.Leaf[T]:
			child = newRef(kindLeaf, idx(len(f.leaves)))
			f.leaves = append(f.leaves, frozenLeaf[T]{
				value: kid.Value,
				base:  kid.Base(),
				bits:  uint8(kid.Bits()), //nolint:gosec // G115: 0..128
			})
		case *nodes.Skip[T]:
			target := f.freezeNode(kid.Target(), f.match(self, octet))
			child = newRef(kindSkip, idx(len(f.skips)))
			f.skips = append(f.skips, frozenSkip{kid.Base(), kid.Depth(), target})
		default:
			panic("logic error, wrong node type")
		}
		f.children[i] = child
		i++
	}
	return self
}

// appendMatch appends the longest match of n for octet to values, if nothing
// below n matches: the fringe in this slot, else the longest prefix of n that
// covers the octet, else above, or no match.
func (f *Frozen[T]) appendMatch(n *nodes.Node[T], octet uint8, above ref) {
	var val T
	var isMatch bool
	kid, _ := n.Children.Get(octet)
	if fringe, ok := kid.(*nodes.Fringe[T]); ok {
		val, isMatch = fringe.Value, true
	} else if top, ok := n.Prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octet)]); ok {
		// as in Table.Lookup: the highest index in the intersection of the
		// stored prefixes and those covering the octet is the longest match
		val, isMatch = n.Prefixes.Get(top)
	} else {
		val, isMatch = f.value(above)
	}

	// copied by assignment, pointees are shared, see Table.Freeze
	i := len(f.values)
	f.values = append(f.values, val)
	if i&63 == 0 {
		f.matches = append(f.matches, 0)
	}
	if isMatch {
		f.matches[i>>6] |= 1 << (i & 63)
	}
}

// child returns the child of node n for octet, noMatch for none. Used by
// directPointing; Lookup has the same code inline.
func (f *Frozen[T]) child(n uint32, octet uint8) ref {
	wd := &f.nodes[n].words[octet>>6]
	if !wd.hasChild.test(octet) {
		return noMatch
	}
	return f.children[wd.childOffset+wd.hasChild.rank(octet)]
}

// match returns the longest match of node n for octet, if nothing below n
// matches: its value, or a miss for none. Used by freezeNode and
// directPointing; Lookup has the same code inline.
func (f *Frozen[T]) match(n uint32, octet uint8) ref {
	wd := &f.nodes[n].words[octet>>6]
	i := wd.valueOffset + wd.valueBounds.rank(octet)
	if !f.isMatch(i) {
		return noMatch
	}
	return newRef(kindValue, i)
}

// isMatch reports whether value i is a match, not a range without one.
func (f *Frozen[T]) isMatch(i uint32) bool {
	return f.matches[i>>6]&(1<<(i&63)) != 0
}

// directPointing computes dir and fallback for the trie at root, see the
// layout description at the top of this file: for every key of the first
// two octets it does the walk of Lookup through depth 0 and 1 once.
func (f *Frozen[T]) directPointing(root uint32) (dir, fallback []ref) {
	dir = make([]ref, 1<<16)
	fallback = make([]ref, 1<<16)

	for o0 := range 256 {
		// depth 0: the root
		child0, match0 := f.child(root, uint8(o0)), f.match(root, uint8(o0))

		for o1 := range 256 {
			child, match := child0, match0
			switch child0.kind() {
			case kindNode:
				// depth 1: its values include the match of the root
				n1 := child0.idx()
				child, match = f.child(n1, uint8(o1)), f.match(n1, uint8(o1))

			case kindSkip:
				// A jump from the root passes depth 1 without a node: only
				// the keys with the second octet of its base can be below the
				// target. A target at depth 2 is fully checked by the key
				// itself, no jump check needed.
				sk := &f.skips[child0.idx()]
				if sk.base.Octet(1) != uint8(o1) {
					child = noMatch
				} else if sk.depth == 2 {
					child = newRef(kindNode, sk.node)
				}
			}

			key := o0<<8 | o1
			if child == noMatch {
				dir[key] = match // final, a value or a miss
				continue
			}
			// go on at a node at depth 2, or check a leaf or jump first
			dir[key], fallback[key] = child, match
		}
	}
	return dir, fallback
}

// Lookup does a longest prefix match for ip and returns the value of the
// matching prefix, like [Table.Lookup] on the table that was frozen.
func (f *Frozen[T]) Lookup(ip netip.Addr) (val T, ok bool) {
	// the IP version from the octets, see Table.Lookup
	octets := ip.AsSlice()
	n, dir, fallback := f.root6, f.dir6, f.fallback6
	if len(octets) == 4 {
		n, dir, fallback = f.root4, f.dir4, f.fallback4
	}
	if octets == nil || n == noNode {
		return val, false // invalid ip or empty version
	}

	// Start of the descent: with direct pointing the first two octets are
	// already resolved, the walk ends there or goes on at depth 2.
	d := 0
	if dir != nil {
		key := int(octets[0])<<8 | int(octets[1])
		start := dir[key]
		switch start.kind() {
		case kindMiss:
			return val, false
		case kindValue:
			return f.values[start.idx()], true
		case kindNode:
			n, d = start.idx(), 2
		case kindLeaf:
			lf := &f.leaves[start.idx()]
			if nodes.CoversBits(nodes.OctetsToU128(octets), lf.base, lf.bits) {
				return lf.value, true
			}
			return f.value(fallback[key])
		default: // kindSkip
			sk := &f.skips[start.idx()]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return f.value(fallback[key])
			}
			n, d = sk.node, sk.depth
		}
	}

	// The descent keeps nothing but n and d: no longest match so far, the
	// value of the last node includes it. With more live variables the
	// compiler spills, and with a test per level on whether a node holds a
	// match the CPU mispredicts: with random addresses that branch has no
	// pattern.
	nds, children := f.nodes, f.children
	for {
		// child of the octet, see the layout: test, rank, add
		octet := octets[d]
		wd := &nds[n].words[octet>>6]
		if wd.hasChild.test(octet) {
			child := children[wd.childOffset+wd.hasChild.rank(octet)]

			switch child.kind() {
			case kindNode:
				n, d = child.idx(), d+1
				continue

			case kindLeaf:
				lf := &f.leaves[child.idx()]
				if nodes.CoversBits(nodes.OctetsToU128(octets), lf.base, lf.bits) {
					return lf.value, true
				}

			default: // kindSkip
				sk := &f.skips[child.idx()]
				if nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
					n, d = sk.node, sk.depth
					continue
				}
			}
		}

		// Nothing deeper matches, the longest match is the value of the
		// range. First the bit: without a match no load from values.
		i := wd.valueOffset + wd.valueBounds.rank(octet)
		if !f.isMatch(i) {
			return val, false
		}
		return f.values[i], true
	}
}

// Contains reports whether any prefix matches ip, like [Table.Contains] on
// the table that was frozen.
func (f *Frozen[T]) Contains(ip netip.Addr) bool {
	// as in Lookup: the IP version from the octets
	octets := ip.AsSlice()
	n, dir, fallback := f.root6, f.dir6, f.fallback6
	if len(octets) == 4 {
		n, dir, fallback = f.root4, f.dir4, f.fallback4
	}
	if octets == nil || n == noNode {
		return false // invalid ip or empty version
	}

	// as in Lookup; a leaf or jump in dir that does not match ends with
	// the match of depth 0 and 1, fallback[key]
	d := 0
	if dir != nil {
		key := int(octets[0])<<8 | int(octets[1])
		start := dir[key]
		switch start.kind() {
		case kindMiss:
			return false
		case kindValue:
			return true
		case kindNode:
			n, d = start.idx(), 2
		case kindLeaf:
			lf := &f.leaves[start.idx()]
			return fallback[key] != noMatch || nodes.CoversBits(nodes.OctetsToU128(octets), lf.base, lf.bits)
		default: // kindSkip
			sk := &f.skips[start.idx()]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return fallback[key] != noMatch
			}
			n, d = sk.node, sk.depth
		}
	}

	// the descent of Lookup
	nds, children := f.nodes, f.children
	for {
		octet := octets[d]
		wd := &nds[n].words[octet>>6]
		if wd.hasChild.test(octet) {
			child := children[wd.childOffset+wd.hasChild.rank(octet)]

			switch child.kind() {
			case kindNode:
				n, d = child.idx(), d+1
				continue

			case kindLeaf:
				lf := &f.leaves[child.idx()]
				if nodes.CoversBits(nodes.OctetsToU128(octets), lf.base, lf.bits) {
					return true
				}

			default: // kindSkip
				sk := &f.skips[child.idx()]
				if nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
					n, d = sk.node, sk.depth
					continue
				}
			}
		}
		return f.isMatch(wd.valueOffset + wd.valueBounds.rank(octet))
	}
}

// value returns the value of a fallback or of a match, which are kindValue or
// kindMiss.
func (f *Frozen[T]) value(r ref) (val T, ok bool) {
	if r == noMatch {
		return val, false
	}
	return f.values[r.idx()], true
}
