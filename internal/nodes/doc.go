// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

// Package nodes implements the trie of [bart.Table]: the BART multibit
// trie with leaf and fringe compression, extended by internal path
// compression via skip edges.
//
// This file is the reference for the terms, the placement rules, the
// invariants and the structural operations (split and merge). The code in
// the other files refers to the sections below by name.
//
// # Terms
//
//	depth     The trie level, counted in octets. The root is at depth 0, a
//	          node at depth d decides on octet d of the address. IPv4 uses
//	          the depths 0..3, IPv6 the depths 0..15.
//
//	stride    The 8 bits of one octet. A node handles one stride.
//
//	base      The leading d octets of every address below a node at depth d,
//	          written as a prefix of length 8d, e.g. 2001:db8::/32 for a
//	          node at depth 4. Nodes don't store their base, it is implied by
//	          the path from the root, only skip edges store one.
//
//	children  The array of the 256 slots of a node, the field
//	          Node.Children. Sparse: only occupied slots use memory.
//
//	slot      One of the 256 positions in the children of a node, indexed
//	          by octet. Children.Get(octet) returns the content of a slot,
//	          not the slot itself.
//
//	content   What an occupied slot holds: a node, a skip, a leaf or a
//	          fringe, see Node types.
//
//	edge      A slot content that leads to a deeper node: a plain node
//	          pointer or a skip. Leaves and fringes are no edges, they end
//	          the path.
//
//	jump      An edge from depth d to a node at a depth > d+1. The octets in
//	          between are skipped; all addresses below the jump share them.
//
//	entries   The prefixes in the prefix table plus the occupied slots of a
//	          node. Leaves and fringes count as entries of the node whose
//	          slot holds them.
//
// # Node types
//
// The node is the BART node: an ART prefix table for the prefixes that end
// inside its stride (relative lengths /0../7), plus 256 slots. A slot of a
// node at depth d holds one of:
//
//	*Node[T]    plain edge, the kid is at depth d+1
//	*Skip[T]    jump edge, the kid is at depth skip.depth > d+1,
//	            skip.base holds the skipped octets
//	*Leaf[T]    a single prefix with its value, stored as far up as possible
//	*Fringe[T]  a single prefix of length 8(d+1): base + slot octet;
//	            the prefix is implied by the position, only the value is stored
//
// Example, a node at depth 1 with base 10.0.0.0/8:
//
//	slot 1:  fringe          -> 10.1.0.0/16
//	slot 2:  leaf            -> 10.2.3.0/24
//	slot 3:  *Node           -> node at depth 2, base 10.3.0.0/16
//	slot 4:  skip(depth 3)   -> node at depth 3, base e.g. 10.4.7.0/24
//
// Jumps are recognized by the type switch alone, without loading the target
// node. Only jump edges pay for base and depth, one small object each; the
// node itself stays the 128 byte, cache line aligned BART node.
//
// # Placement
//
// Where a prefix of length L is stored follows from its strideCount
// s = L/8, i.e. the depth of the stride in which the prefix ends. Seen from
// a node at depth d on the path of the prefix:
//
//	s == d                    prefix table of this node,
//	                          index art.PfxToIdx(octet[d], L%8)
//	s >  d, slot free, L == 8(d+1)
//	                          fringe in slot octet[d]
//	s >  d, slot free, otherwise
//	                          leaf in slot octet[d]
//	s >  d, slot occupied     descend, or resolve the collision (see Split)
//
// A stride aligned prefix of length 8(d+1) has two possible homes: as
// fringe in slot octet[d] of the node at depth d, or as default route
// (index 1) in the prefix table of the node at depth d+1. It is a fringe as
// long as the slot is free; once a node at depth d+1 is needed, the fringe
// moves into that node at index 1, and back when the node is merged away.
//
// # Invariants
//
//  1. Every node except the root has at least two entries.
//     Hence there are at most N nodes for N > 0 prefixes, independent of
//     the prefix distribution: every prefix is one entry, in a prefix
//     table or as leaf or fringe in a slot, and every node except the root
//     is one entry in the slot of its parent, N + nodes - 1 entries in
//     total. With at least two per node and one in the root,
//     2(nodes - 1) + 1 <= N + nodes - 1, so nodes <= N.
//  2. A skip is only used for real jumps (skip.depth > d+1), its base is
//     masked to skip.depth*8 bits and lies on the path of its slot.
//  3. A leaf is never a fringe candidate in its slot (L != 8(d+1)) and never
//     belongs into the prefix table of its node (s > d).
//  4. The structure is canonical: it depends only on the set of prefixes,
//     not on the order of inserts and deletes. Equal relies on this.
//
// Insert keeps the invariants by splitting, Delete by merging.
//
// # Split
//
// A split resolves a collision during Insert: the slot octet[d] on the path
// of the new prefix is occupied by a leaf, a fringe or a jump that does not
// match the new prefix. A new node mid is created at depth k, the first
// depth where the two paths diverge, or where one of the prefixes ends. The
// old slot content and the new prefix both move below mid, and mid takes
// the old slot. No intermediate nodes are created, that is the difference
// to BART, which pushes a colliding leaf down one level at a time and thus
// builds chains.
//
// Split of a leaf, example with two IPv6 host routes:
//
//	before:  root ── slot 0x20 ── leaf 2001:db8::1/128
//	insert:  2001:db8::2/128
//
//	common octets: 15, both end below depth 15, so k = 15, the deepest
//	depth (maxDepth)
//
//	after:   root ── slot 0x20 ── skip(depth 15, base 2001:db8::/120)
//	                                 └── mid (depth 15)
//	                                       ├── slot 1: fringe 2001:db8::1/128
//	                                       └── slot 2: fringe 2001:db8::2/128
//
// Both host routes became fringes, because a /128 is stride aligned at depth
// 15. In BART the same insert creates a chain of 15 nodes.
//
// Split of a jump, example:
//
//	before:  n (depth 2) ── slot 0x0d ── skip(depth 8, base 2001:db8:1::/64)
//	insert:  2001:db8:9::/64
//
//	octets:  2001:db8:1:: = 20 01 0d b8 00 01 00 00
//	         2001:db8:9:: = 20 01 0d b8 00 09 00 00
//	common octets: 5, the jump target is at depth 8, pfx ends in stride 8,
//	so k = min(5, 8, 8) = 5
//
//	after:   n ── slot 0x0d ── skip(depth 5, base 2001:db8::/40)
//	                              └── mid (depth 5)
//	                                    ├── slot 0x01: old skip(depth 8)
//	                                    └── slot 0x09: leaf 2001:db8:9::/64
//
// The old skip object is reused unchanged: its base and depth are absolute,
// so it is valid in every slot along its path, only the jump got shorter.
// If k is directly above the old target (k+1 == skip.depth), the old skip is
// dropped and mid gets a plain edge to the target.
//
// A fringe collides only with a longer prefix in its own slot. It needs no
// search for the diverging depth: the fringe moves to index 1 of a new node
// at depth d+1, see Placement.
//
// # Merge
//
// A merge restores invariant 1 during Delete. Only the node that lost the
// prefix can violate it. By invariant 1 it had two or more entries before,
// so it is never left empty (the root is never merged; an empty root is
// released by the table). A node left with exactly one entry is replaced in
// its parent slot by that entry:
//
//	last entry      replacement in the parent slot
//	----------      ------------------------------
//	skip            the same skip object (pointer move)
//	leaf            the same leaf object (pointer move)
//	*Node (plain)   a new skip to that node, it is now a real jump
//	fringe          a new leaf, a fringe of depth d is never a fringe of
//	                the parent depth
//	table prefix    a new leaf, or a fringe if it is the default route
//	                (index 1) and the parent is directly above
//
// Skips and leaves keep their meaning in every slot along their path,
// because they store an absolute base or prefix. That's why most merges are
// pointer moves, and why the parent count does not change: the merge ends
// after one replacement.
//
// Example, the reverse of the leaf split above:
//
//	delete:  2001:db8::2/128
//	mid is left with one entry, fringe 2001:db8::1/128 in slot 1
//	-> mid is replaced in the root slot 0x20 by leaf 2001:db8::1/128
//	-> the skip to mid is gone with mid
//
// # Lookup
//
// Lookup and Contains are methods of [bart.Table], not of the node: the
// traversal is written directly in the table method, as in the former
// table without path compression.
// A node method would cost a second function call per query, which is not
// inlinable for generic code and measurably slows down the short queries.
// That's why this package exports the node fields and the skip accessors.
//
// They descend like BART. At a jump they verify the skip base against the
// address before descending, so every node passed is on the path of the
// address, and fringe and leaf hits may return at once. Lookup keeps the
// deepest node whose prefixes cover the octet of its depth, no stack and
// no backtracking.
//
// # Prefix queries
//
// LookupPrefix, Supernets, Subnets and OverlapsPrefix take a prefix pfx
// instead of an address. They descend along the address of pfx, but only
// down to lastDepth, the depth of the stride in which pfx ends: everything
// below the node at lastDepth is longer than pfx. A leaf or fringe above
// lastDepth matches as supernet only if it is not longer than pfx.
//
// A jump needs one rule more than in Lookup, it depends on where its
// target lies relative to lastDepth:
//
//	target depth <= lastDepth   the target is on the path of pfx if the
//	                            skip base matches pfx; then descend,
//	                            otherwise nothing below is related to pfx
//	target depth >  lastDepth   everything below the target starts with
//	                            the skip base and is longer than pfx: the
//	                            whole subtree is inside pfx if pfx covers
//	                            the base, otherwise disjoint to it
//
// So LookupPrefix and Supernets never take a jump past lastDepth, Subnets
// yields the whole target subtree or nothing, OverlapsPrefix answers with
// a single containment check.
//
// At lastDepth, the prefixes of the node related to pfx follow from the
// ART index of pfx in that stride: its ancestors (lpm.LookupTbl) are the
// supernets, its ART subtree and its slot range (the allot tables) the
// subnets.
//
// # Comparing two tries
//
// Equal compares structurally. The structure is canonical (invariant 4),
// so equal content means equal shape: same bitsets in every node, same
// kind of entry in every slot, same jumps. A shared node is equal to
// itself without looking inside, comparing two versions costs only the
// paths where they differ.
//
// Overlaps walks both tries in parallel and always compares two nodes at
// the same position, same depth and same base: table prefixes against
// table prefixes and slots of the other node, then the slots both nodes
// share, recursively. Only jumps break this: in the same slot, one side
// may hold a plain node at depth d+1 and the other a jump to depth 9, or
// both jumps to different depths.
//
// Then the shallower side descends along the octets of the deeper side's
// base until both are at the same depth again (overlapsAligned).
// Everything of the deeper side lies inside its base, a region of
// 8*depth bits, and is not empty. So on the way down, a table prefix or a
// fringe of the shallower side on that path covers the region: overlap.
// An empty slot means no overlap, a leaf is checked against the deeper
// subtree. If the shallower side meets a jump of its own that goes even
// deeper, the roles change. At equal depth the parallel walk goes on.
//
// # Aggregation
//
// AggregatePersist works bottom up on the node level. Without values, for
// Lite.AggregatePersist, as the aggregation of the former Lite: per node,
// prefixes and slots covered by a prefix of the table are removed with the
// allot tables, and aligned pairs of sibling prefixes or fringes are merged
// with BitSet256.AlignedPairs. With values, for Table.AggregatePersist,
// the same two rules compare values, per pair and per prefix, and a covered
// prefix or slot is removed only if its cover has an equal value, see
// aggregateNodeValues for the order of its steps. In both, a node that
// shrinks to a single entry is replaced in its parent slot by lastEntry, as
// after a Delete, so the structure stays canonical across jumps, leaves and
// fringes.
//
// It copies only the nodes that change, the rest is shared with the
// original trie. A change below is detected by the returned pointer, so it
// needs a copying writer; in place it could not tell which slots to
// repair.
//
// # Debugging
//
// Node.Stats collects structural statistics (counts, distribution by depth,
// jumps, fill degree, path lengths), Node.Dump writes the trie as a tree
// with one entry per line, ART indices and values optional. Example:
//
//	● ::/0  depth 0
//	├─[0x20] skip 01:0d:b8:00 ⇒ node  2001:db8::/40  depth 5
//	│  ├─[0x00] skip 00:00:00:00:00:00:00:00:00 ⇒ node  2001:db8::/120  depth 15
//	│  │  ├─[0x01] fringe  2001:db8::1/128
//	│  │  └─[0x02] fringe  2001:db8::2/128
//	│  └─[0x01] fringe  2001:db8:1::/48
//	└─[0xfe] leaf  fe80::/10
//
// # Writing
//
// All write operations are made of a few building blocks (write.go):
//
//	Find        descend read-only to the exact prefix and record the path:
//	            where the prefix is (prefix table, leaf, fringe) or where
//	            the search ended, and the ancestors from the root
//	insertFrom  the insert loop, starting at any node on the path
//	Store       update in place, or insertFrom where Find ended
//	Delete      remove at the found place, then merge that node into its
//	            parent if needed, the parent comes from the recorded path
//
// Insert is insertFrom at the root, Delete is Find plus Delete, Get is
// Find plus Value. Modify in bart.Table combines them in one descent: Find,
// call the callback once, then Store or Delete from the found place.
//
// Every change goes through a writer, which decides what happens before
// something is changed. The rules:
//
//  1. Before a node is changed it is made writable, w.writable(n); only the
//     returned node may be changed.
//  2. If that gave a different node, the slot in the parent must point to
//     it. Changes happen top down, so the parent is writable already. For a
//     jump this means a new skip with the same base and depth.
//  3. Skips are never changed; leaf and fringe values only through the
//     writer (leafWithValue, fringeWithValue). New nodes come from
//     w.newNode().
//
// In place (the zero writer) writable returns the node itself and values
// are changed directly.
//
// # Persistence
//
// The persistent writer copies instead of changing, so the old trie stays
// valid and unchanged and the new one shares everything off the path:
//
//	writable(n)          a flat copy of n (cloneFlat): own prefix table and
//	                     slot array, the slot contents are shared pointers
//	leafWithValue,       a new leaf or fringe with the new value, the old
//	fringeWithValue      one may belong to an older version
//	newNode              a new node, as in place
//
// Skips, leaves and fringes are never changed, only replaced, so copied
// nodes may share them with the old version. Values are shared as well.
//
// Insert copies the root and then every node it descends into (insertFrom
// applies rule 2). Store and Delete after Find first copy the recorded path
// top down (Found.makeWritable): each copy is linked into the copy of its
// parent, a jump through a new skip with the same base and depth. Then they
// run unchanged on the copies, the merge included.
//
// Example, update of 10.1.2.0/24 below the root, a node 10/8 and a node
// 10.1/16: three nodes are copied, the new root shares all other slots with
// the old root, the new 10/8 all slots but 1, the new 10.1/16 all slots but
// the fringe 2, which is a new fringe. The old version still has the old
// fringe with the old value.
//
// # Transactions
//
// A persistent update copies the whole path, even if the previous update
// copied the same nodes and nobody will ever see that intermediate
// version. A transaction avoids this: its writer remembers the nodes it
// created or copied in a set (owned). writable returns an owned node
// itself and copies only nodes outside the set, which belong to the
// version the transaction started from or to its older versions. So each
// node is copied at most once per transaction, after that it is changed in
// place; many updates on the same region cost only the changes themselves.
//
// The relinking rule of Writing still holds: the first writable call on a
// node returns a copy, the parent must point to it. The parent is writable
// itself at that moment, so it is owned and is changed in place.
//
// Leaves and fringes are not tracked: a transaction always puts a new
// object into the slot, as a persistent update does. Tracking them would
// cost a map entry per changed value to save a small allocation.
//
// A node removed by a merge leaves the set (release), and so does a root
// left empty by a delete, which the transaction drops (TxnWriter.Delete).
// Neither is reachable from the new root; kept in the set it would stay
// alive until the transaction ends and be counted by Owned. So the set
// holds exactly the owned nodes of the current trie.
//
// The set grows with the number of nodes the transaction touches. A
// transaction over most of a large table holds a map entry for most of its
// nodes until the commit. A possible extension is a bounded set: when it
// is full, the transaction would start a new generation, i.e. treat all
// its nodes as shared again; this trades some copies for bounded memory.
//
// After Close the writer must not be used again: the trie is published,
// its nodes may be read concurrently. TxnWriter panics on any use after
// Close instead of silently falling back to in place changes.
package nodes
