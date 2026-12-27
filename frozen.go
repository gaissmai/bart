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
// The second gain is the match above a node. A node has exactly one path
// from the root, so the longest match of the nodes above it is fixed:
// computed once by Freeze and stored in the node, it saves Lookup any
// bookkeeping on the way down. The descent keeps nothing but the node and
// the depth, it reads the prefixes of one node only, the one where it
// ends, and it has no branch on whether a node holds a match: with random
// addresses such a branch has no pattern, the CPU mispredicts it.
//
// # Layout
//
// The trie is exactly the trie of the table: the same nodes, slots,
// prefixes, fringes, leaves and jumps (skips), see the terms in
// internal/nodes/doc.go. Only the representation differs, flat arrays
// indexed by uint32 instead of pointers:
//
//	children []ref          the children of all nodes, see below
//	nodes    []frozenNode   the nodes: bitsets, offsets, the match above
//	leaves   []frozenLeaf   value, base and length of each leaf
//	skips    []frozenSkip   base, depth and target node of each jump
//	values   []T            the values of the prefixes and fringes
//
// A node is an index into nodes. The children of a node, one per occupied
// slot, are a contiguous run in children, the prefix values a contiguous run
// in values, both in bitset order. Instead of a pointer to the run and a rank
// cache, a node stores for each of the 4 bitset words w where its elements
// begin (childOffset, valueOffset): the index of the child in slot i is then
//
//	childOffset[w] + popcount(hasChild[w] & (1<<(i&63) - 1)),  w = i>>6
//
// one load, one popcount, one add. For the value of a prefix it is the same.
//
// A level of the descent needs one word of the bitset hasChild and its
// childOffset, nothing else of the node. frozenNode keeps them together, word
// by word, in groups of 16 bytes (frozenWord), so a level reads one cache
// line. The prefixes, needed only by the node where the descent ends,
// follow the groups. A node is 104 bytes of data padded to 112, a multiple
// of 16, so a group never crosses a cache line, without aligning the nodes
// to lines. Padded to 128, the index would become an offset by a shift
// instead of a multiplication, but the nodes would take 16 bytes more each:
// a large table that just fits into the L3 no longer fits.
//
// A child is a ref, an uint32: the kind in the top 3 bits (kindNode,
// kindValue for a fringe, kindLeaf, kindSkip) and the index into nodes,
// values, leaves or skips in the low bits. This replaces the interface value
// and the type switch of the table.
//
// The match above a node (above in frozenNode) is the longest prefix of the
// nodes on the path to it that covers the octets of that path, as ref: its
// value, or a miss for none. freezeNode passes it down: below a slot of node
// n it is the longest prefix of n covering the octet of the slot, else
// the match above n.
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
//	               the longest prefix match of depth 0 and 1, as ref: its
//	               value, or a miss for none. Lookup reads it only when a
//	               leaf or jump does not match; for a node the node at
//	               depth 2 holds the same match as its match above. For a
//	               final entry it is not needed and a miss.
//
// Both are computed once by directPointing, by doing the walk of Lookup
// for depth 0 and 1 for all 65,536 keys. Together they cost 512 KiB per IP
// version; below frozenDirMin prefixes a lookup starts at the root instead.
//
// # Lookup
//
// Descend along the octets, return at a fringe or a leaf that matches, as
// Table.Lookup. When the descent ends in node n, in an empty slot or after
// a leaf or jump that does not match:
//
//   - the prefixes of n are checked, they are the longest left
//   - if none covers the octet: the match above n, if any
//
// So the prefixes are read for one node at most. With direct pointing the descent
// starts at depth 2, or at the target of a jump; the match of depth 0 and
// 1 is then the match above that node, fallback[key] is only needed for a
// leaf or jump in dir that does not match.
//
// # Contains
//
// Contains needs any match, not the longest, like Table.Contains. It
// descends as Lookup and, at the end node, tests for a match above or any
// overlap of its prefixes with the octet. A test per level for a match above
// would stop earlier, but it is the branch without a pattern of Lookup;
// the descent to the end is faster.
//
// # Lite
//
// Lite.Freeze does not use this layout: a LiteFrozen has only Contains and
// needs less, see frozen_lite.go.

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
// [Table.Freeze]. On a full Internet table a lookup of an address with a
// match is about 30% faster for IPv4 and 25% for IPv6 than on the table,
// in the caches; over the whole table it is twice as fast. The frozen table
// needs half the memory for IPv4 and two thirds for IPv6, less with small
// values. For a Lite see [LiteFrozen].
//
// The trie of the table is compiled into flat arrays, linked by indices
// instead of pointers.
// For an IP version with at least 1,024 prefixes, direct pointing resolves
// the first 16 bits of an address with one array access, at a cost of
// 512 KiB; below, a lookup starts at the root.
//
// A frozen table never changes. It is meant for large tables that are read
// much more often than they change, e.g. a forwarding table: keep the Table
// for updates, freeze a snapshot and publish it, e.g. with atomic.Pointer;
// the readers use the frozen table without locks while the next one is
// made. Freezing the full IPv4 Internet table takes about 50 ms with
// pointer values: freeze after a batch of updates, not after each one.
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
// Combined with [Table.AggregatePersist], rib.AggregatePersist().Freeze(),
// the frozen table is smaller again and every lookup gives the same result,
// up to values that are equal by an Equal method of T, see there.
//
// The frozen table has its own trie, but its values are copies by
// assignment: a pointer value points to the same object as in the table,
// see Table.Freeze.
//
// The zero value and a nil *Frozen are not valid, use Table.Freeze.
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

	// what the refs point into
	nodes  []frozenNode
	leaves []frozenLeaf[T]
	skips  []frozenSkip
	values []T
}

// frozenNode is a node of the table, see the layout description at the top
// of this file: per bitset word a group of 16 bytes, then the prefixes.
// 112 bytes.
type frozenNode struct {
	words [4]frozenWord

	// prefixes is the prefix bitset of the node, ART indices 1..255
	prefixes bitset.BitSet256

	// above is the longest match of the nodes above this one for the
	// octets on the path to it, kindValue or kindMiss. A node
	// has exactly one path from the root, so this is fixed, computed by
	// freezeNode: the answer of Lookup if this node, where the descent
	// ends, holds no match.
	above ref

	// npfx is the number of prefixes of the node: at the end of the
	// descent, a node without prefixes is not looked up
	npfx uint32

	_ [8]byte // pad to a multiple of 16, see frozenWord
}

// frozenWord is word w of hasChild and where the children and the prefix
// values of word w begin, everything a level of the descent reads: 16 bytes.
type frozenWord struct {
	// hasChild has a bit per occupied slot
	hasChild bitset64

	// childOffset is where the children of this word begin in children, the
	// rank cache of the table plus the start of the run of this node
	childOffset uint32

	// valueOffset is where the values of the prefixes in word w of the
	// prefix bitset begin in values; the value of a fringe is not among
	// them, its ref has the index
	valueOffset uint32
}

// hasChild returns the occupied slots of the node, for the walks off the
// hot path.
func (nd *frozenNode) hasChild() (b bitset.BitSet256) {
	for w := range 4 {
		b[w] = uint64(nd.words[w].hasChild)
	}
	return b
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
// children, dir, fallback and the match above a node are refs.
type ref uint32

// kind says what the index of a ref points into.
type kind uint8

const (
	kindMiss  kind = iota // no match, without an index
	kindValue             // the match: the value with this index
	kindNode              // continue at this node
	kindLeaf              // check this leaf
	kindSkip              // check this jump and continue at its target
)

const (
	kindShift = 29
	idxMask   = 1<<kindShift - 1
)

// noMatch is the zero ref, of kindMiss: a fresh dir means no match anywhere.
// It is never a child, an empty slot has none.
const noMatch ref = 0

// newRef returns the ref of kind k with index i, which idx has checked.
func newRef(k kind, i uint32) ref { return ref(k)<<kindShift | ref(i) }

func (r ref) kind() kind  { return kind(r >> kindShift) }
func (r ref) idx() uint32 { return uint32(r & idxMask) }

// noNode is the root of an empty IP version.
const noNode = ^uint32(0)

// idx converts a length or count of the arrays to an index. Every index
// must fit into the 29 bits of a ref: with more than 2^29 elements in an
// array, about 56 GiB of nodes, freezing panics instead of corrupting the
// indices. All int -> uint32 conversions of Freeze go through here.
func idx(n int) uint32 {
	if n < 0 || n > idxMask {
		panic("bart: table too large to freeze")
	}
	return uint32(n)
}

// run returns the index of the first element of a run of n elements that
// starts at index start, the runs of prefix values and children of a
// node. Not only the start, every index of the run must fit: the last one
// is checked too, an index equal to idxMask is still valid.
func run(start, n int) uint32 {
	if n > 0 {
		idx(start + n - 1) // panics if the last index does not fit
	}
	return idx(start)
}

// bitset64 is one word of a bitset of the 256 octets or prefixes of a node.
// Its methods take the octet or prefix itself, the caller has chosen the word.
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
}

// freezeNode appends n and, recursively, everything below it to the arrays
// and returns the index of n. above is the longest match above n, see
// frozenNode.
func (f *Frozen[T]) freezeNode(n *nodes.Node[T], above ref) uint32 {
	// The index of n first: the kids below get the following indices. nodes
	// may be reallocated by the recursion, so the node is assembled in a
	// local variable and stored at the end, by index.
	self := idx(len(f.nodes))
	f.nodes = append(f.nodes, frozenNode{})

	// The prefixes: the bitset unchanged, the values in bitset order, which
	// is the order of Items. valueOffset of word w counts the bits of the
	// words below w.
	var nd frozenNode
	nd.prefixes = n.Prefixes.BitSet256
	nd.npfx = idx(n.Prefixes.Len())
	nd.above = above
	next := run(len(f.values), n.Prefixes.Len())
	for w := range 4 {
		nd.words[w].valueOffset = next
		next += popcount(nd.prefixes[w])
	}
	// copied by assignment, pointees are shared, see Table.Freeze
	f.values = append(f.values, n.Prefixes.Items()...)

	// The children: the run of this node is reserved before the recursion,
	// so that it is contiguous; the kids append their own runs behind it.
	hasChild := n.Children.BitSet256
	first := run(len(f.children), n.Children.Len())
	next = first
	for w := range 4 {
		nd.words[w].hasChild = bitset64(hasChild[w])
		nd.words[w].childOffset = next
		next += popcount(hasChild[w])
	}
	kids := n.Children.Items()
	f.children = append(f.children, make([]ref, len(kids))...)

	i := 0
	for octet := range hasChild.All() {
		kid := kids[i]

		// the longest match above a node below this slot: a prefix of n
		// covering the octet is longer than any match above n
		below := above
		if match := nd.lpm(octet); match != noMatch {
			below = match
		}

		var child ref // kid, frozen
		switch kid := kid.(type) {
		case *nodes.Node[T]:
			child = newRef(kindNode, f.freezeNode(kid, below))
		case *nodes.Fringe[T]:
			child = newRef(kindValue, idx(len(f.values)))
			f.values = append(f.values, kid.Value)
		case *nodes.Leaf[T]:
			child = newRef(kindLeaf, idx(len(f.leaves)))
			f.leaves = append(f.leaves, frozenLeaf[T]{
				value: kid.Value,
				base:  kid.Base(),
				bits:  uint8(kid.Bits()), //nolint:gosec // G115: 0..128
			})
		case *nodes.Skip[T]:
			target := f.freezeNode(kid.Target(), below)
			child = newRef(kindSkip, idx(len(f.skips)))
			f.skips = append(f.skips, frozenSkip{kid.Base(), kid.Depth(), target})
		default:
			panic("logic error, wrong node type")
		}
		f.children[first+idx(i)] = child
		i++
	}

	f.nodes[self] = nd
	return self
}

// child returns the child of node n in slot octet, false for an empty slot.
// Used by directPointing; Lookup has the same code inline.
func (f *Frozen[T]) child(n uint32, octet uint8) (ref, bool) {
	wd := &f.nodes[n].words[octet>>6]
	if !wd.hasChild.test(octet) {
		return noMatch, false
	}
	return f.children[wd.childOffset+wd.hasChild.rank(octet)], true
}

// lpm returns the value of the longest prefix of the node covering octet, a
// miss for none. As in Table.Lookup: the highest index in the intersection
// of the stored prefixes and the prefixes covering the octet is the longest
// match in this node. Used by freezeNode and directPointing; Lookup has the
// same code inline, with at.
func (nd *frozenNode) lpm(octet uint8) ref {
	top, hit := nd.prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octet)])
	if !hit {
		return noMatch
	}
	return newRef(kindValue, nd.at(top))
}

// at returns the index in values of the prefix with index i of the node.
func (nd *frozenNode) at(i uint8) uint32 {
	wi := i >> 6
	return nd.words[wi].valueOffset + bitset64(nd.prefixes[wi]).rank(i)
}

// directPointing computes dir and fallback for the trie at root, see the
// layout description at the top of this file: for every key of the first
// two octets it does the walk of Lookup through depth 0 and 1 once.
func (f *Frozen[T]) directPointing(root uint32) (dir, fallback []ref) {
	dir = make([]ref, 1<<16)
	fallback = make([]ref, 1<<16)

	// cont is the ref for a walk that meets child in the second octet, or
	// already in the first: a fringe, leaf or jump of the root, fromRoot. best
	// is the longest match so far, it becomes fallback[key] if the walk goes
	// on. o1 is the second octet of the key.
	cont := func(key int, child ref, fromRoot bool, o1 uint8, best ref) ref {
		if child.kind() == kindValue {
			// the fringe is longer than any prefix of depth 0 and 1 on
			// this path, it is the match
			return child
		}
		if fromRoot && child.kind() == kindSkip {
			// A jump from the root passes depth 1 without a node: only the
			// keys with the second octet of its base can be below the
			// target, the others end with the root match.
			sk := &f.skips[child.idx()]
			if sk.base.Octet(1) != o1 {
				return best
			}
			// A target at depth 2 is fully checked by the key itself, no
			// jump check needed.
			if sk.depth == 2 {
				child = newRef(kindNode, sk.node)
			}
		}
		// go on at a node at depth 2, or check a leaf or jump first
		fallback[key] = best
		return child
	}

	for o0 := range 256 {
		// depth 0: the root, slot o0
		best0 := f.nodes[root].lpm(uint8(o0))
		child0, ok0 := f.child(root, uint8(o0))

		for o1 := range 256 {
			key := o0<<8 | o1
			switch {
			case !ok0:
				// empty root slot: only the root prefixes match
				dir[key] = best0

			case child0.kind() == kindNode:
				// depth 1: the node in root slot o0, slot o1; its
				// prefixes are longer than those of the root
				n1 := child0.idx()
				best1 := f.nodes[n1].lpm(uint8(o1))
				if best1 == noMatch {
					best1 = best0
				}
				if child1, ok1 := f.child(n1, uint8(o1)); ok1 {
					dir[key] = cont(key, child1, false, uint8(o1), best1)
				} else {
					dir[key] = best1
				}

			default:
				// a fringe, leaf or jump in root slot o0
				dir[key] = cont(key, child0, true, uint8(o1), best0)
			}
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

	// The descent keeps nothing but n and d: no node with a match to
	// remember, the match above the end node is stored in it, see above in
	// frozenNode. With more live variables the compiler spills, and with a
	// test per level on whether a node holds a match the CPU mispredicts:
	// with random addresses that branch has no pattern.
	nds, children := f.nodes, f.children
LOOP:
	for {
		// slot lookup, see the layout: test, rank, add
		octet := octets[d]
		wd := &nds[n].words[octet>>6]
		if !wd.hasChild.test(octet) {
			break // empty slot, the descent ends in this node
		}
		child := children[wd.childOffset+wd.hasChild.rank(octet)]

		switch child.kind() {
		case kindNode:
			n, d = child.idx(), d+1

		case kindValue:
			// a fringe is longer than any prefix in the nodes passed
			return f.values[child.idx()], true

		case kindLeaf:
			lf := &f.leaves[child.idx()]
			if nodes.CoversBits(nodes.OctetsToU128(octets), lf.base, lf.bits) {
				return lf.value, true
			}
			// the leaf is the only child in this slot, nothing deeper
			break LOOP

		default: // kindSkip
			sk := &f.skips[child.idx()]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				// ip is not below the jump target, nothing deeper
				break LOOP
			}
			n, d = sk.node, sk.depth
		}
	}

	// The descent ends in n, in an empty slot or after a leaf or jump that
	// does not match: the prefixes of n are the longest left. octets[d]
	// again, not the octet of the loop: one variable less live over it, as
	// in Table.Lookup. The only read of prefixes.
	nd := &nds[n]
	if nd.npfx != 0 {
		if top, hit := nd.prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octets[d])]); hit {
			return f.values[nd.at(top)], true
		}
	}

	// no match in n: the longest match above it, if any
	return f.value(nd.above)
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
LOOP:
	for {
		octet := octets[d]
		wd := &nds[n].words[octet>>6]
		if !wd.hasChild.test(octet) {
			break
		}
		child := children[wd.childOffset+wd.hasChild.rank(octet)]

		switch child.kind() {
		case kindNode:
			n, d = child.idx(), d+1

		case kindValue:
			return true

		case kindLeaf:
			lf := &f.leaves[child.idx()]
			if nodes.CoversBits(nodes.OctetsToU128(octets), lf.base, lf.bits) {
				return true
			}
			break LOOP

		default: // kindSkip
			sk := &f.skips[child.idx()]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				break LOOP
			}
			n, d = sk.node, sk.depth
		}
	}

	// A match above n, or a prefix of n covering the octet: LookupTbl holds
	// all prefixes covering it, any overlap is a match.
	nd := &nds[n]
	return nd.above != noMatch || nd.npfx != 0 && nd.prefixes.Overlaps(&lpm.LookupTbl[art.OctetToIdx(octets[d])])
}

// value returns the value of a fallback or of the match above a node, which
// are kindValue or kindMiss.
func (f *Frozen[T]) value(r ref) (val T, ok bool) {
	if r == noMatch {
		return val, false
	}
	return f.values[r.idx()], true
}
