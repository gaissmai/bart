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
// # Layout
//
// The trie is exactly the trie of the table: the same nodes, slots,
// prefixes, fringes, leaves and jumps (skips), see the terms in
// internal/nodes/doc.go. Only the representation differs, flat arrays
// indexed by uint32 instead of pointers:
//
//	hot      []frozenHot    per node: what the descent reads, one cache line
//	cold     []frozenCold   per node: the prefixes, read only when backtracking
//	entries  []uint32       the slot entries of all nodes, see below
//	values   []T            the values of the prefixes and fringes
//	leaves   []frozenLeaf   prefix and value of each leaf
//	skips    []frozenSkip   base, depth and target node of each jump
//
// A node is an index into hot and cold, both have the same length. The
// slots of a node are a contiguous run in entries, the prefix values a
// contiguous run in values, both in bitset order. Instead of a pointer to
// the run and a rank cache, a node stores for each of the 4 bitset words
// the absolute index of its first element (slotIdx, pfxIdx): the index of
// the slot or prefix i is then
//
//	slotIdx[i>>6] + popcount(slots[i>>6] & (1<<(i&63) - 1))
//
// one load, one popcount, one add.
//
// A slot entry is an uint32: the kind in the top 2 bits (kindNode,
// kindFringe, kindLeaf, kindSkip) and the index into hot, values, leaves
// or skips in the low 30 bits. This replaces the interface value and the
// type switch of the table.
//
// # Direct pointing
//
// For an IP version with at least frozenDirMin prefixes, two arrays over the
// first two octets, 65,536 entries each:
//
//	dir[key]       what the walk of Lookup through depth 0 and 1 ends
//	               with, for key = octet0<<8 | octet1: a final value, a
//	               miss, the node at depth 2 to continue with, or a leaf or
//	               jump to check first
//	fallback[key]  the longest prefix match of depth 0 and 1 for key, as
//	               value index + 1, 0 for none: the answer if nothing deeper
//	               matches
//
// Both are computed once by directPointing, by doing the walk of Lookup
// for depth 0 and 1 for all 65,536 keys. Together they cost 512 KiB per IP
// version; below frozenDirMin prefixes a lookup starts at the root instead.
//
// # Lookup
//
// The same algorithm as Table.Lookup: descend along the octets and push
// every node on a stack indexed by depth, return at a fringe or a leaf that
// matches, and when the descent ends, backtrack the stack for the longest
// prefix in the nodes passed. With direct pointing the descent starts at
// depth 2 and the stack holds no entries for depth 0 and 1; their longest
// match is fallback[key], the last resort.
//
// # Contains
//
// Contains needs any match, not the longest, like Table.Contains: it tests
// the prefixes of every node on the way down and stops at the first match,
// without stack and backtracking. With direct pointing, fallback[key] != 0
// already means a match in depth 0 or 1; for ACLs with many short prefixes
// that is a single array access.
//
// # Lite
//
// Lite.Freeze freezes the Table[struct{}] inside a Lite, LiteFrozen wraps
// the Frozen[struct{}] with only Contains. values is then a slice of
// empty structs, it takes no memory.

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
// direct pointing. Below, the 512 KiB of the arrays would be the larger part
// of the frozen table, and a small trie is shallow and in the cache anyway.
const frozenDirMin = 1024

// Frozen is an immutable copy of a Table for fast lookups, made by
// [Table.Freeze]. On a full Internet table a lookup is about 30% faster
// for IPv4 and 15-25% for IPv6 than on the table, and the frozen table
// needs half the memory for IPv4 and two thirds for IPv6, less with small
// values: a frozen Lite needs a third of the memory of the Lite for IPv4.
//
// A frozen table never changes. It is meant for large tables that are read
// much more often than they change, e.g. a forwarding table: keep the Table
// for updates, freeze a snapshot and publish it, e.g. with atomic.Pointer;
// the readers use the frozen table without locks while the next one is
// made. Freezing the full IPv4 Internet table takes about 50 ms with
// pointer values, 14 ms for a Lite: freeze after a batch of updates, not
// after each one.
//
//	var fib atomic.Pointer[bart.Frozen[*Route]]
//
//	// writer, after a batch of updates
//	fib.Store(rib.Freeze())
//
//	// readers
//	route, ok := fib.Load().Lookup(ip)
//
// Combined with [Table.AggregatePersist], rib.AggregatePersist().Freeze(),
// the frozen table is smaller again and every lookup gives the same result,
// see there.
//
// The frozen table has its own trie, but its values are copies by
// assignment: a pointer value points to the same object as in the table,
// see Table.Freeze.
//
// The zero value and a nil *Frozen are not valid, use Table.Freeze.
type Frozen[T any] struct {
	// root node per IP version, noNode for an empty version
	root4, root6 uint32

	// direct pointing per IP version, nil below frozenDirMin prefixes,
	// see the layout description at the top of this file:
	// dir: what to do after the first two octets, see the dir* constants;
	// fallback: the longest match of depth 0 and 1 as value index + 1,
	// 0 for none, the answer if nothing deeper matches
	dir4, dir6           []uint32
	fallback4, fallback6 []uint32

	hot     []frozenHot
	cold    []frozenCold
	entries []uint32
	values  []T
	leaves  []frozenLeaf[T]
	skips   []frozenSkip
}

// frozenHot is the part of a node the descent reads: the slot bitset and
// where the slot entries are. 64 bytes, a cache line.
type frozenHot struct {
	slots bitset.BitSet256

	// slotIdx[w] is the index in entries of the first slot of bitset word w,
	// the rank cache of the table plus the start of the run of this node
	slotIdx [4]uint32

	// npfx is the number of prefixes of the node, the backtracking skips a
	// node without prefixes without touching its cold part
	npfx uint32

	_ [12]byte // pad to a cache line
}

// frozenCold is the part of a node only the backtracking reads.
type frozenCold struct {
	prefixes bitset.BitSet256

	// pfxIdx[w] is the index in values of the first prefix of bitset word w
	pfxIdx [4]uint32
}

// frozenLeaf is a leaf of the table: the complete prefix, a leaf may sit in
// a slot above the stride it ends in.
type frozenLeaf[T any] struct {
	prefix netip.Prefix
	value  T
}

// frozenSkip is a jump of the table to the node at depth with this base.
type frozenSkip struct {
	base  nodes.U128 // masked to depth*8 bits, see nodes.Skip
	depth int        // int as in nodes.Skip, no conversion; padded anyway
	node  uint32     // index of the target node
}

// The kind of a slot entry, in its top 2 bits; the low 30 bits are the
// index into hot, values, leaves or skips.
const (
	kindNode   = 0
	kindFringe = 1
	kindLeaf   = 2
	kindSkip   = 3

	kindShift = 30
	idxMask   = 1<<kindShift - 1
)

// The kind of a direct pointing entry, in its top 3 bits; the low 29 bits
// are the index into values, hot, leaves or skips. The zero entry is a
// miss, so a fresh array means no match anywhere.
const (
	dirMiss  = 0 // no prefix covers the key
	dirValue = 1 // final: the value with this index
	dirNode  = 2 // continue at this node, at depth 2
	dirLeaf  = 3 // check this leaf, else fallback
	dirSkip  = 4 // check this jump and continue at its target, else fallback

	dirShift = 29
	dirMask  = 1<<dirShift - 1
)

// noNode is the root of an empty IP version.
const noNode = ^uint32(0)

// idx converts a length or count of the arrays to an index. Every index
// must fit into the 29 bits of a direct pointing entry (and so into the 30
// bits of a slot entry): with more than 2^29 elements in an array, about
// 32 GiB of nodes, freezing panics instead of corrupting the indices. All
// int -> uint32 conversions of Freeze go through here.
func idx(n int) uint32 {
	if n < 0 || n > dirMask {
		panic("bart: table too large to freeze")
	}
	return uint32(n)
}

// run returns the index of the first element of a run of n elements that
// starts at index start, the runs of prefix values and slot entries of a
// node. Not only the start, every index of the run must fit: the last one
// is checked too, an index equal to dirMask is still valid.
func run(start, n int) uint32 {
	if n > 0 {
		idx(start + n - 1) // panics if the last index does not fit
	}
	return idx(start)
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
	return t.freeze(frozenDirMin)
}

// freeze is Freeze with the threshold for direct pointing as parameter,
// the tests freeze the same table with and without direct pointing.
func (t *Table[T]) freeze(dirMin int) *Frozen[T] {
	f := &Frozen[T]{root4: noNode, root6: noNode}
	if t.root4 != nil {
		f.root4 = f.freezeNode(t.root4)
		if t.size4 >= dirMin {
			f.dir4, f.fallback4 = f.directPointing(f.root4)
		}
	}
	if t.root6 != nil {
		f.root6 = f.freezeNode(t.root6)
		if t.size6 >= dirMin {
			f.dir6, f.fallback6 = f.directPointing(f.root6)
		}
	}

	// The arrays grew by append, with spare capacity of up to a quarter;
	// a frozen table never grows, copy them to their exact length.
	f.hot = slices.Clone(f.hot)
	f.cold = slices.Clone(f.cold)
	f.entries = slices.Clone(f.entries)
	f.values = slices.Clone(f.values)
	f.leaves = slices.Clone(f.leaves)
	f.skips = slices.Clone(f.skips)
	return f
}

// freezeNode appends n and, recursively, everything below it to the arrays
// and returns the index of n.
func (f *Frozen[T]) freezeNode(n *nodes.Node[T]) uint32 {
	// The index of n first: the kids below get the following indices. hot
	// and cold may be reallocated by the recursion, so the node is assembled
	// in local variables and stored at the end, by index.
	self := idx(len(f.hot))
	f.hot = append(f.hot, frozenHot{})
	f.cold = append(f.cold, frozenCold{})

	// The prefixes: the bitset unchanged, the values in bitset order, which
	// is the order of Items. pfxIdx[w] counts the bits of the words below w.
	var cold frozenCold
	cold.prefixes = n.Prefixes.BitSet256
	next := run(len(f.values), n.Prefixes.Len())
	for w := range 4 {
		cold.pfxIdx[w] = next
		next += popcount(cold.prefixes[w])
	}
	// copied by assignment, pointees are shared, see Table.Freeze
	f.values = append(f.values, n.Prefixes.Items()...)

	// The slots: the run of entries of this node is reserved before the
	// recursion, so that it is contiguous; the kids append their own runs
	// behind it.
	var hot frozenHot
	hot.slots = n.Children.BitSet256
	hot.npfx = idx(n.Prefixes.Len())
	first := run(len(f.entries), n.Children.Len())
	next = first
	for w := range 4 {
		hot.slotIdx[w] = next
		next += popcount(hot.slots[w])
	}
	kids := n.Children.Items()
	f.entries = append(f.entries, make([]uint32, len(kids))...)

	for i, kid := range kids {
		var e uint32
		switch kid := kid.(type) {
		case *nodes.Node[T]:
			e = kindNode<<kindShift | f.freezeNode(kid)
		case *nodes.Fringe[T]:
			e = kindFringe<<kindShift | idx(len(f.values))
			f.values = append(f.values, kid.Value)
		case *nodes.Leaf[T]:
			e = kindLeaf<<kindShift | idx(len(f.leaves))
			f.leaves = append(f.leaves, frozenLeaf[T]{kid.Prefix, kid.Value})
		case *nodes.Skip[T]:
			target := f.freezeNode(kid.Target())
			e = kindSkip<<kindShift | idx(len(f.skips))
			f.skips = append(f.skips, frozenSkip{kid.Base(), kid.Depth(), target})
		default:
			panic("logic error, wrong node type")
		}
		f.entries[first+idx(i)] = e
	}

	f.cold[self] = cold
	f.hot[self] = hot
	return self
}

// slot returns the entry of slot octet of node n, false for an empty slot.
// Used by directPointing; Lookup has the same code inline.
func (f *Frozen[T]) slot(n uint32, octet uint8) (uint32, bool) {
	h := &f.hot[n]
	wi := octet >> 6
	bit := uint64(1) << (octet & 63)
	w := h.slots[wi]
	if w&bit == 0 {
		return 0, false
	}
	return f.entries[h.slotIdx[wi]+popcount(w&(bit-1))], true
}

// lpm returns the longest prefix of node n covering octet, as value index
// + 1, 0 for none. Used by directPointing; Lookup has the same code inline.
func (f *Frozen[T]) lpm(n uint32, octet uint8) uint32 {
	c := &f.cold[n]
	top, hit := c.prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octet)])
	if !hit {
		return 0
	}
	wi := top >> 6
	return c.pfxIdx[wi] + popcount(c.prefixes[wi]&(uint64(1)<<(top&63)-1)) + 1
}

// directPointing computes dir and fallback for the trie at root, see the
// layout description at the top of this file: for every key of the first
// two octets it does the walk of Lookup through depth 0 and 1 once.
func (f *Frozen[T]) directPointing(root uint32) (dir, fallback []uint32) {
	dir = make([]uint32, 1<<16)
	fallback = make([]uint32, 1<<16)

	// final is the entry for a walk that ends here, with the longest
	// match v as value index + 1, 0 for a miss.
	final := func(v uint32) uint32 {
		if v == 0 {
			return dirMiss
		}
		return dirValue<<dirShift | (v - 1)
	}

	// cont is the entry for a walk that has to go on after the first two
	// octets, at slot entry e of the node at depth d (0 or 1). best is the
	// longest match so far, it becomes fallback[key]. For a jump from the
	// root, o1 is the second octet of the key, see below.
	cont := func(key int, e uint32, d int, o1 uint8, best uint32) uint32 {
		idx := e & idxMask
		switch e >> kindShift {
		case kindFringe:
			// the fringe is longer than any prefix of depth 0 and 1 on
			// this path, it is the match
			return dirValue<<dirShift | idx
		case kindLeaf:
			// a leaf must be checked against the whole address
			fallback[key] = best
			return dirLeaf<<dirShift | idx
		case kindNode:
			// only from depth 1: a node at depth 2, start there; a node
			// at depth 1 is handled by the caller
			fallback[key] = best
			return dirNode<<dirShift | idx
		default: // kindSkip
			sk := &f.skips[idx]
			if d == 0 {
				// A jump from the root passes depth 1 without a node:
				// only the keys with the second octet of its base can be
				// below the target, the others end with the root match.
				if sk.base.Octet(1) != o1 {
					return final(best)
				}
				// A target at depth 2 is fully checked by the key itself,
				// no jump check needed.
				if sk.depth == 2 {
					fallback[key] = best
					return dirNode<<dirShift | sk.node
				}
			}
			fallback[key] = best
			return dirSkip<<dirShift | idx
		}
	}

	for o0 := range 256 {
		// depth 0: the root, slot o0
		best0 := f.lpm(root, uint8(o0))
		e0, ok0 := f.slot(root, uint8(o0))

		for o1 := range 256 {
			key := o0<<8 | o1
			switch {
			case !ok0:
				// empty root slot: only the root prefixes match
				dir[key] = final(best0)

			case e0>>kindShift == kindNode:
				// depth 1: the node in root slot o0, slot o1; its
				// prefixes are longer than those of the root
				n1 := e0 & idxMask
				best1 := f.lpm(n1, uint8(o1))
				if best1 == 0 {
					best1 = best0
				}
				if e1, ok1 := f.slot(n1, uint8(o1)); ok1 {
					dir[key] = cont(key, e1, 1, uint8(o1), best1)
				} else {
					dir[key] = final(best1)
				}

			default:
				// a fringe, leaf or jump in root slot o0
				dir[key] = cont(key, e0, 0, uint8(o1), best0)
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
	key := 0
	if dir != nil {
		key = int(octets[0])<<8 | int(octets[1])
		e := dir[key]
		switch e >> dirShift {
		case dirMiss:
			return val, false
		case dirValue:
			return f.values[e&dirMask], true
		case dirNode:
			n, d = e&dirMask, 2
		case dirLeaf:
			lf := &f.leaves[e&dirMask]
			if len(octets) == 16 {
				ip = netip.PrefixFrom(ip, 0).Addr() // strip the zone, see Table.Lookup
			}
			if lf.prefix.Contains(ip) {
				return lf.value, true
			}
			return f.fallbackValue(fallback[key])
		default: // dirSkip
			sk := &f.skips[e&dirMask]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return f.fallbackValue(fallback[key])
			}
			n, d = sk.node, sk.depth
		}
	}

	// Node index + 1 by depth, as in Table.Lookup. 0 marks a depth without
	// a node: skipped by a jump, or depth 0 and 1 with direct pointing,
	// whose match is fallback[key]. uint32 instead of pointers: no write
	// barrier. noNode + 1 cannot occur, an index is at most dirMask.
	var stack [16]uint32

	// ---- phase 1: descend ----
	hot, entries := f.hot, f.entries
LOOP:
	for {
		d &= 15 // BCE
		stack[d] = n + 1

		// slot lookup, see the layout: test, popcount, add
		h := &hot[n]
		octet := octets[d]
		wi := octet >> 6
		bit := uint64(1) << (octet & 63)
		w := h.slots[wi]
		if w&bit == 0 {
			break // empty slot
		}
		e := entries[h.slotIdx[wi]+popcount(w&(bit-1))]

		switch e >> kindShift {
		case kindNode:
			n, d = e&idxMask, d+1

		case kindFringe:
			// a fringe is longer than any prefix in the nodes passed
			return f.values[e&idxMask], true

		case kindLeaf:
			lf := &f.leaves[e&idxMask]
			if len(octets) == 16 {
				ip = netip.PrefixFrom(ip, 0).Addr() // strip the zone
			}
			if lf.prefix.Contains(ip) {
				return lf.value, true
			}
			// the leaf is the only entry in this slot, nothing deeper
			break LOOP

		default: // kindSkip
			sk := &f.skips[e&idxMask]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				// ip is not below the jump target, nothing deeper
				break LOOP
			}
			n, d = sk.node, sk.depth
		}
	}

	// ---- phase 2: backtrack for the longest prefix match ----
	for ; d >= 0; d-- {
		d &= 15 // BCE
		s := stack[d]
		if s == 0 || hot[s-1].npfx == 0 {
			continue // no node at this depth, or a node without prefixes
		}
		// as in Table.Lookup: the highest index in the intersection of the
		// stored prefixes and the prefixes covering the octet is the
		// longest match in this node
		c := &f.cold[s-1]
		top, hit := c.prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octets[d])])
		if !hit {
			continue
		}
		wi := top >> 6
		return f.values[c.pfxIdx[wi]+popcount(c.prefixes[wi]&(uint64(1)<<(top&63)-1))], true
	}

	// nothing below depth 2 matched: the match of depth 0 and 1, if any
	if dir != nil {
		return f.fallbackValue(fallback[key])
	}
	return val, false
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

	d := 0
	if dir != nil {
		key := int(octets[0])<<8 | int(octets[1])
		e := dir[key]
		switch e >> dirShift {
		case dirMiss:
			return false
		case dirValue:
			return true
		}
		// A leaf, a jump or a node at depth 2 follows. fallback[key] is the
		// match of depth 0 and 1: any match will do, no need to look
		// deeper for a longer one.
		if fallback[key] != 0 {
			return true
		}
		switch e >> dirShift {
		case dirNode:
			n, d = e&dirMask, 2
		case dirLeaf:
			lf := &f.leaves[e&dirMask]
			if len(octets) == 16 {
				ip = netip.PrefixFrom(ip, 0).Addr() // strip the zone
			}
			return lf.prefix.Contains(ip)
		default: // dirSkip
			sk := &f.skips[e&dirMask]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return false
			}
			n, d = sk.node, sk.depth
		}
	}

	hot, entries := f.hot, f.entries
	for {
		octet := octets[d&15] // BCE

		// Any prefix of this node covering the octet? LookupTbl holds all
		// prefixes covering it, any overlap is a match, see Table.Contains.
		h := &hot[n]
		if h.npfx != 0 && f.cold[n].prefixes.Overlaps(&lpm.LookupTbl[art.OctetToIdx(octet)]) {
			return true
		}

		// the slot, as in Lookup
		wi := octet >> 6
		bit := uint64(1) << (octet & 63)
		w := h.slots[wi]
		if w&bit == 0 {
			return false
		}
		e := entries[h.slotIdx[wi]+popcount(w&(bit-1))]

		switch e >> kindShift {
		case kindNode:
			n, d = e&idxMask, d+1

		case kindFringe:
			return true

		case kindLeaf:
			lf := &f.leaves[e&idxMask]
			if len(octets) == 16 {
				ip = netip.PrefixFrom(ip, 0).Addr() // strip the zone
			}
			return lf.prefix.Contains(ip)

		default: // kindSkip
			sk := &f.skips[e&idxMask]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return false
			}
			n, d = sk.node, sk.depth
		}
	}
}

// fallbackValue returns the value of a fallback entry: value index + 1,
// 0 for none.
func (f *Frozen[T]) fallbackValue(v uint32) (val T, ok bool) {
	if v == 0 {
		return val, false
	}
	return f.values[v-1], true
}

// LiteFrozen is an immutable copy of a Lite for fast Contains, made by
// [Lite.Freeze], see [Frozen].
//
// The zero value and a nil *LiteFrozen are not valid, use Lite.Freeze.
type LiteFrozen struct {
	// by value, not a pointer: Contains needs no extra load
	frozen Frozen[struct{}]
}

// Freeze returns an immutable copy of l for fast Contains, see [Frozen]
// and [LiteFrozen]. l is not changed and can still be used and modified,
// the frozen copy shares nothing with it, a Lite has no values.
func (l *Lite) Freeze() *LiteFrozen {
	return &LiteFrozen{frozen: *l.tbl.Freeze()}
}

// Contains reports whether any prefix matches ip, like [Lite.Contains] on
// the table that was frozen.
func (lf *LiteFrozen) Contains(ip netip.Addr) bool {
	return lf.frozen.Contains(ip)
}
