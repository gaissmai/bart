// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

// The layout of LiteFrozen, for maintenance; for the use see LiteFrozen. It
// is built like Frozen, see frozen.go: flat arrays indexed by uint32,
// children as refs with a kind, direct pointing over the first two octets.
//
// But Contains is a simpler question than Lookup, not which prefix is the
// longest, only whether there is one. So Freeze can answer it in advance for
// most octets of a node, and the node stores the answers, not the prefixes:
//
//	contained  every address below the octet is contained: a prefix of
//	           the node covers it, or the slot holds a fringe
//	hasChild   not yet decided, a node, leaf or jump is below: go on there
//	-          neither bit: no address below the octet is contained
//
// Contains descends as long as the hasChild bit is set and ends with the
// contained bit, or with the check of a leaf or jump. It needs no prefixes,
// no match above a node and no fallback: where a prefix covers a node, a leaf
// or a jump, this is not frozen at all, the contained bit in the node above
// has the answer. In a full Internet table, without routes longer than /24,
// nearly every IPv4 lookup reads exactly one node: at depth 2, or one of two
// shared nodes, see sharedNodes.
//
// The same holds upwards: a node with the contained bit set for all 256
// octets is not stored, it is a contained bit in the node above, or a leaf
// below a jump. So prefixes that change nothing for Contains cost nothing, or
// little, in the frozen copy, even without an AggregatePersist before.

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

	// direct pointing per IP version, nil below frozenDirMin prefixes: where
	// to go on after the first two octets. kindValue is contained, without
	// an index. dir4 has neither kindMiss nor kindValue but the shared nodes
	// instead, see sharedNodes.
	dir4, dir6 []ref

	// the undecided children of all nodes: kindNode, kindLeaf or kindSkip
	children []ref

	// what the refs point into
	nodes  []liteNode
	leaves []frozenLeaf[struct{}]
	skips  []frozenSkip
}

// liteNode is a node of a LiteFrozen, 80 bytes. The two bits of an octet lie
// in one group of 16 bytes, and a group never crosses a cache line, like in
// frozenNode. childOffset is only read where the descent goes on.
type liteNode struct {
	words [4]liteWord

	// childOffset is per word where its children begin in children
	childOffset [4]uint32
}

// liteWord is word w of the two bitsets of a node, for 64 of its 256 octets,
// never both bits of an octet set. Neither bit: no address below the octet
// is contained.
type liteWord struct {
	contained uint64 // every address below the octet is contained
	hasChild  uint64 // not decided here, go on in children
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
			lf.dir6 = lf.directPointing(lf.root6, noMatch, newRef(kindValue, 0))
		}
	}

	// to their exact length, see Table.freeze
	lf.children = slices.Clone(lf.children)
	lf.nodes = slices.Clone(lf.nodes)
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

	var contained, hasChild bitset.BitSet256
	if n.Prefixes.Len() != 0 {
		for octet := range 256 {
			if n.Prefixes.Covers(uint8(octet)) {
				contained.Set(uint8(octet))
			}
		}
	}

	// The undecided children, in the order of the octets. They are appended
	// after the recursion: how many are left is only known then.
	var buf [256]ref // on the stack
	children := buf[:0]
	kids := n.Children.Items()
	for i, octet := range n.Children.AllEnumerate() {
		if contained.Test(octet) {
			continue // covered, whatever is below
		}

		var child ref // kid, frozen
		switch kid := kids[i].(type) {
		case *nodes.Fringe[struct{}]:
			contained.Set(octet)
			continue
		case *nodes.Node[struct{}]:
			target, full := lf.freezeNode(kid)
			if full {
				lf.nodes = lf.nodes[:target]
				contained.Set(octet)
				continue
			}
			child = newRef(kindNode, target)
		case *nodes.Leaf[struct{}]:
			child = lf.leaf(kid.Base(), kid.Bits())
		case *nodes.Skip[struct{}]:
			target, full := lf.freezeNode(kid.Target())
			if full {
				// everything below the jump: a leaf with its base
				lf.nodes = lf.nodes[:target]
				child = lf.leaf(kid.Base(), 8*kid.Depth())
				break
			}
			child = newRef(kindSkip, idx(len(lf.skips)))
			lf.skips = append(lf.skips, frozenSkip{kid.Base(), kid.Depth(), target})
		default:
			panic("logic error, wrong node type")
		}
		hasChild.Set(octet)
		children = append(children, child)
	}

	nd := &lf.nodes[self]
	next := run(len(lf.children), len(children))
	for w := range 4 {
		nd.words[w] = liteWord{contained: contained[w], hasChild: hasChild[w]}
		nd.childOffset[w] = next
		next += popcount(hasChild[w])
	}
	lf.children = append(lf.children, children...)

	return self, contained.OnesCount() == 256
}

// leaf appends a leaf and returns its ref.
func (lf *LiteFrozen) leaf(base nodes.U128, bits int) ref {
	child := newRef(kindLeaf, idx(len(lf.leaves)))
	lf.leaves = append(lf.leaves, frozenLeaf[struct{}]{
		base: base,
		bits: uint8(bits), //nolint:gosec // G115: 0..128
	})
	return child
}

// child returns what node n knows about octet: hasChild if the walk goes on
// with child, else contained is the answer. Used by directPointing; Contains
// has the same code inline.
func (lf *LiteFrozen) child(n uint32, octet uint8) (child ref, hasChild, contained bool) {
	nd := &lf.nodes[n]
	wd := &nd.words[octet>>6]
	bit := uint64(1) << (octet & 63)
	if wd.hasChild&bit == 0 {
		return 0, false, wd.contained&bit != 0
	}
	return lf.children[nd.childOffset[octet>>6]+popcount(wd.hasChild&(bit-1))], true, false
}

// sharedNodes appends two nodes, one without any address contained and one
// with all, and returns the refs of both for dir. All IPv4 keys that are
// decided after two octets share them.
//
// Of random IPv4 addresses in random routes of the full table about a third
// is decided in dir, the others in a node at depth 2, without a pattern: a
// branch on it is often predicted wrong, which costs more than to read one
// bit more. The idea is from netipz by Gregory Oschwald, which reads a bit
// for every /16. For IPv6 the branch has a pattern and saves the node: dir
// decides nearly all random addresses without a match, but hardly any with a
// match or near a route.
func (lf *LiteFrozen) sharedNodes() (miss, hit ref) {
	n := run(len(lf.nodes), 2)
	var none, all liteNode
	for w := range all.words {
		all.words[w].contained = ^uint64(0)
	}
	lf.nodes = append(lf.nodes, none, all)
	return newRef(kindNode, n), newRef(kindNode, n+1)
}

// directPointing computes dir for the trie at root: for every key of the
// first two octets it does the walk of Contains through depth 0 and 1 once,
// see Frozen.directPointing. miss and hit are the refs for a key that is
// decided by then.
func (lf *LiteFrozen) directPointing(root uint32, miss, hit ref) []ref {
	dir := make([]ref, 1<<16)

	for o0 := range 256 {
		child0, hasChild0, contained0 := lf.child(root, uint8(o0))

		for o1 := range 256 {
			child, hasChild, contained := child0, hasChild0, contained0

			// a node at depth 1: go on there
			fromRoot := true
			if hasChild && child.kind() == kindNode {
				child, hasChild, contained = lf.child(child.idx(), uint8(o1))
				fromRoot = false
			}

			switch {
			case contained:
				child = hit
			case !hasChild:
				child = miss
			case fromRoot && child.kind() == kindSkip:
				// a jump from the root passes depth 1 without a node: only
				// the keys with its second octet are below it, and they have
				// checked the whole base already if the target is at depth 2
				sk := &lf.skips[child.idx()]
				if sk.base.Octet(1) != uint8(o1) {
					child = miss
				} else if sk.depth == 2 {
					child = newRef(kindNode, sk.node)
				}
			}
			dir[o0<<8|o1] = child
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
		start := dir[int(octets[0])<<8|int(octets[1])]
		switch start.kind() {
		case kindMiss:
			return false
		case kindValue:
			return true
		case kindNode:
			n, d = start.idx(), 2
		case kindLeaf:
			l := &lf.leaves[start.idx()]
			return nodes.CoversBits(nodes.OctetsToU128(octets), l.base, l.bits)
		default: // kindSkip
			sk := &lf.skips[start.idx()]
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
		if wd.hasChild&bit == 0 {
			return wd.contained&bit != 0 // decided
		}
		child := lf.children[nd.childOffset[octet>>6]+popcount(wd.hasChild&(bit-1))]

		switch child.kind() {
		case kindNode:
			n, d = child.idx(), d+1
		case kindLeaf:
			l := &lf.leaves[child.idx()]
			return nodes.CoversBits(nodes.OctetsToU128(octets), l.base, l.bits)
		default: // kindSkip
			sk := &lf.skips[child.idx()]
			if !nodes.CoversBase(nodes.OctetsToU128(octets), sk.base, sk.depth) {
				return false
			}
			n, d = sk.node, sk.depth
		}
	}
}
