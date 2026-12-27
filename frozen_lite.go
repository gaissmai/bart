// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

// The layout of LiteFrozen, for maintenance; for the use see LiteFrozen. It
// is built like Frozen, see frozen.go: flat arrays indexed by uint32, slot
// entries with a kind, direct pointing over the first two octets.
//
// But Contains is a simpler question than Lookup, not which prefix is the
// longest, only whether there is one. So Freeze can answer it in advance for
// most octets of a node, and the node stores the answers, not the prefixes:
//
//	yes    every address below the octet is contained: a prefix of the
//	       node covers it, or the slot holds a fringe
//	inner  not yet decided, a node, leaf or jump is below: go on there
//	-      neither bit: no address below the octet is contained
//
// Contains descends as long as the inner bit is set and ends with the yes
// bit. It needs no prefixes, no match above a node and no fallback: where a
// prefix covers a node, a leaf or a jump, this is not frozen at all, the yes
// bit in the node above has the answer. In a full Internet table, without
// routes longer than /24, nearly every IPv4 lookup reads exactly one node: at
// depth 2, or one of two shared nodes, see sharedNodes.
//
// The same holds upwards: a node with the yes bit set for all 256 octets is
// not stored, it is a yes bit in the node above. So prefixes that change
// nothing for Contains cost nothing, or little, in the frozen copy, even
// without an AggregatePersist before.

import (
	"net/netip"
	"slices"

	"github.com/gaissmai/bart/internal/bitset"
	"github.com/gaissmai/bart/internal/nodes"
)

// LiteFrozen is an immutable copy of a Lite for fast Contains, made by
// [Lite.Freeze]. For when it pays off and how to use it see [Frozen].
//
// It keeps only what Contains needs, not the prefixes: what a shorter prefix
// covers is not stored, neighbors that fill an octet are merged. The full
// IPv4 Internet table takes about 1 MiB, and Contains of an address with a
// match little more than a quarter of the time of [Lite.Contains], for IPv6
// two thirds, in the caches. An [Lite.AggregatePersist] before Freeze is not
// necessary. Freezing the full IPv4 table takes about 8 ms.
//
// The zero value and a nil *LiteFrozen are not valid, use Lite.Freeze.
type LiteFrozen struct {
	// root node per IP version, noNode for an empty version
	root4, root6 uint32

	// direct pointing per IP version, nil below frozenDirMin prefixes: what
	// to do after the first two octets, see the dir* constants. dirValue
	// is contained, without an index. dir4 has neither dirMiss nor dirValue
	// but the shared nodes instead, see sharedNodes.
	dir4, dir6 []uint32

	nodes   []liteNode
	entries []uint32 // the inner slots: kindNode, kindLeaf or kindSkip
	leaves  []frozenLeaf[struct{}]
	skips   []frozenSkip
}

// liteNode is a node of a LiteFrozen, 80 bytes. The two bits of an octet lie
// in one group of 16 bytes, and a group never crosses a cache line, like in
// frozenNode. first is only read where the descent goes on.
type liteNode struct {
	words [4]liteWord

	// first is for word w the index in entries of its first inner slot
	first [4]uint32
}

// liteWord is word w of the two bitsets of a node, never both bits set.
type liteWord struct {
	yes   uint64 // contained
	inner uint64 // go on below
}

// Freeze returns an immutable copy of l for fast Contains, see
// [LiteFrozen]. l is not changed and can still be used and modified, the
// frozen copy shares nothing with it.
func (l *Lite) Freeze() *LiteFrozen {
	// Initialize the frozen table here to allow the caller to take
	// advantage of mid-stack inlining to eliminate this allocation.
	lf := &LiteFrozen{root4: noNode, root6: noNode}
	lf.freeze(&l.tbl, frozenDirMin)
	return lf
}

// freeze is Freeze with the threshold for direct pointing as parameter, as
// Table.freeze.
func (lf *LiteFrozen) freeze(t *Table[struct{}], dirMin int) {
	if t.root4 != nil {
		lf.root4, _ = lf.freezeNode(t.root4)
		if t.size4 >= dirMin {
			miss, hit := lf.sharedNodes()
			lf.dir4 = lf.directPointing(lf.root4, miss, hit)
		}
	}
	if t.root6 != nil {
		lf.root6, _ = lf.freezeNode(t.root6)
		if t.size6 >= dirMin {
			lf.dir6 = lf.directPointing(lf.root6, dirMiss, dirValue<<dirShift)
		}
	}

	// to their exact length, see Table.freeze
	lf.nodes = slices.Clone(lf.nodes)
	lf.entries = slices.Clone(lf.entries)
	lf.leaves = slices.Clone(lf.leaves)
	lf.skips = slices.Clone(lf.skips)
}

// freezeNode appends n and, recursively, everything below it that is not
// decided in n, and returns the index of n. No prefix above covers n. full
// reports whether every address below n is contained: then n is the last
// node, nothing below it is stored, and the caller can drop it.
func (lf *LiteFrozen) freezeNode(n *nodes.Node[struct{}]) (self uint32, full bool) {
	self = idx(len(lf.nodes))
	lf.nodes = append(lf.nodes, liteNode{})

	var yes, inner bitset.BitSet256
	if n.Prefixes.Len() != 0 {
		for octet := range 256 {
			if n.Prefixes.Covers(uint8(octet)) {
				yes.Set(uint8(octet))
			}
		}
	}

	// The entries of the slots, in the order of the octets. They are
	// appended after the recursion: how many are left is only known then.
	var buf [256]uint32 // on the stack
	entries := buf[:0]
	kids := n.Children.Items()
	for i, octet := range n.Children.AllEnumerate() {
		if yes.Test(octet) {
			continue // covered, whatever is below
		}

		var e uint32
		switch kid := kids[i].(type) {
		case *nodes.Fringe[struct{}]:
			yes.Set(octet)
			continue
		case *nodes.Node[struct{}]:
			target, full := lf.freezeNode(kid)
			if full {
				lf.nodes = lf.nodes[:target]
				yes.Set(octet)
				continue
			}
			e = kindNode<<kindShift | target
		case *nodes.Leaf[struct{}]:
			e = lf.leaf(kid.Base(), kid.Bits())
		case *nodes.Skip[struct{}]:
			target, full := lf.freezeNode(kid.Target())
			if full {
				// everything below the jump: a leaf with its base
				lf.nodes = lf.nodes[:target]
				e = lf.leaf(kid.Base(), 8*kid.Depth())
				break
			}
			e = kindSkip<<kindShift | idx(len(lf.skips))
			lf.skips = append(lf.skips, frozenSkip{kid.Base(), kid.Depth(), target})
		default:
			panic("logic error, wrong node type")
		}
		inner.Set(octet)
		entries = append(entries, e)
	}

	nd := &lf.nodes[self]
	next := run(len(lf.entries), len(entries))
	for w := range 4 {
		nd.words[w] = liteWord{yes: yes[w], inner: inner[w]}
		nd.first[w] = next
		next += popcount(inner[w])
	}
	lf.entries = append(lf.entries, entries...)

	return self, yes.OnesCount() == 256
}

// leaf appends a leaf and returns its slot entry.
func (lf *LiteFrozen) leaf(base nodes.U128, bits int) uint32 {
	e := kindLeaf<<kindShift | idx(len(lf.leaves))
	lf.leaves = append(lf.leaves, frozenLeaf[struct{}]{
		base: base,
		bits: uint8(bits), //nolint:gosec // G115: 0..128
	})
	return e
}

// slot returns the entry of an octet of node n: inner if the walk goes on
// with entry e, else yes is the answer. Used by directPointing; Contains has
// the same code inline.
func (lf *LiteFrozen) slot(n uint32, octet uint8) (e uint32, inner, yes bool) {
	nd := &lf.nodes[n]
	wd := &nd.words[octet>>6]
	bit := uint64(1) << (octet & 63)
	if wd.inner&bit == 0 {
		return 0, false, wd.yes&bit != 0
	}
	return lf.entries[nd.first[octet>>6]+popcount(wd.inner&(bit-1))], true, false
}

// sharedNodes appends two nodes, one without any address contained and one
// with all, and returns the entries of dir for them. All IPv4 keys that are
// decided after two octets share them.
//
// In the full table about a third of the IPv4 addresses with a match is
// decided in dir, the others in a node at depth 2, without a pattern: a
// branch on it is often predicted wrong, which costs more than to read one
// bit more. The idea is from netipz by Gregory Oschwald, which reads a bit
// for every /16. For IPv6 the branch has a pattern and saves the node: dir
// decides nearly all random addresses without a match, but hardly any with a
// match or near a route.
func (lf *LiteFrozen) sharedNodes() (miss, hit uint32) {
	n := run(len(lf.nodes), 2)
	var none, all liteNode
	for w := range all.words {
		all.words[w].yes = ^uint64(0)
	}
	lf.nodes = append(lf.nodes, none, all)
	return dirNode<<dirShift | n, dirNode<<dirShift | (n + 1)
}

// directPointing computes dir for the trie at root: for every key of the
// first two octets it does the walk of Contains through depth 0 and 1 once,
// see Frozen.directPointing. miss and hit are the entries for a key that is
// decided by then.
func (lf *LiteFrozen) directPointing(root, miss, hit uint32) []uint32 {
	dir := make([]uint32, 1<<16)

	final := func(yes bool) uint32 {
		if yes {
			return hit
		}
		return miss
	}

	for o0 := range 256 {
		e0, inner0, yes0 := lf.slot(root, uint8(o0))

		for o1 := range 256 {
			e, inner, yes := e0, inner0, yes0

			// a node at depth 1: go on there
			fromRoot := true
			if inner && e>>kindShift == kindNode {
				e, inner, yes = lf.slot(e&idxMask, uint8(o1))
				fromRoot = false
			}

			key := o0<<8 | o1
			if !inner {
				dir[key] = final(yes)
				continue
			}

			i := e & idxMask
			switch e >> kindShift {
			case kindNode: // at depth 2
				dir[key] = dirNode<<dirShift | i
			case kindLeaf:
				dir[key] = dirLeaf<<dirShift | i
			default: // kindSkip
				sk := &lf.skips[i]
				switch {
				case fromRoot && sk.base.Octet(1) != uint8(o1):
					// a jump from the root passes depth 1 without a node:
					// only the keys with its second octet are below it
					dir[key] = miss
				case sk.depth == 2:
					// the key has checked the whole base already
					dir[key] = dirNode<<dirShift | sk.node
				default:
					dir[key] = dirSkip<<dirShift | i
				}
			}
		}
	}
	return dir
}

// Contains reports whether any prefix matches ip, like [Lite.Contains] on
// the table that was frozen.
func (lf *LiteFrozen) Contains(ip netip.Addr) bool {
	// the IP version from the octets, see Table.Contains
	octets := ip.AsSlice()
	n, dir := lf.root6, lf.dir6
	if len(octets) == 4 {
		n, dir = lf.root4, lf.dir4
	}
	if octets == nil || n == noNode {
		return false // invalid ip or empty version
	}

	d := 0
	if dir != nil {
		e := dir[int(octets[0])<<8|int(octets[1])]
		switch e >> dirShift {
		case dirMiss:
			return false
		case dirValue:
			return true
		case dirNode:
			n, d = e&dirMask, 2
		case dirLeaf:
			l := &lf.leaves[e&dirMask]
			return nodes.CoversBits(nodes.OctetsToU128(octets), l.base, l.bits)
		default: // dirSkip
			sk := &lf.skips[e&dirMask]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return false
			}
			n, d = sk.node, sk.depth
		}
	}

	nds := lf.nodes
	for {
		octet := octets[d]
		nd := &nds[n]
		wd := &nd.words[octet>>6]
		bit := uint64(1) << (octet & 63)
		if wd.inner&bit == 0 {
			return wd.yes&bit != 0 // decided
		}
		e := lf.entries[nd.first[octet>>6]+popcount(wd.inner&(bit-1))]

		switch e >> kindShift {
		case kindNode:
			n, d = e&idxMask, d+1
		case kindLeaf:
			l := &lf.leaves[e&idxMask]
			return nodes.CoversBits(nodes.OctetsToU128(octets), l.base, l.bits)
		default: // kindSkip
			sk := &lf.skips[e&idxMask]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return false
			}
			n, d = sk.node, sk.depth
		}
	}
}
