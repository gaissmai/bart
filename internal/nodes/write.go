// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"net/netip"

	"github.com/gaissmai/bart/internal/art"
)

// This file holds the write path: the writer, the search Find with its
// result Found, and the steps every write operation is made of. See Writing
// in the package documentation for the rules.

// ---- writer ----

// writer decides what happens before something in the trie is changed.
// It has three modes:
//
//	in place     the zero value: every change is done directly
//	persistent   persist: the nodes on the path are copied first, changed
//	             values get new leaf and fringe objects; everything else is
//	             shared with the old version, see Persistence
//	transaction  owned != nil: like persistent, but each node is copied
//	             only once; the copies and new nodes belong to the
//	             transaction and are changed in place afterwards, see
//	             Transactions
//
// All changes go through the methods below, so only the writer differs
// between these modes, not the algorithms.
type writer[T any] struct {
	persist bool

	// owned holds the nodes the transaction created or copied, nil if
	// this is no transaction.
	owned map[*Node[T]]struct{}
}

// writable returns the node to change instead of n: n itself in place or if
// the transaction owns it, otherwise a flat copy of n. The caller must make
// n's slot in the parent point to the returned node if it differs from n,
// see Writing in the package documentation.
func (w *writer[T]) writable(n *Node[T]) *Node[T] {
	switch {
	case w.owned != nil:
		if _, ok := w.owned[n]; ok {
			return n
		}
		c := n.cloneFlat()
		w.owned[c] = struct{}{}
		return c
	case w.persist:
		return n.cloneFlat()
	default:
		return n
	}
}

// newNode returns a new, empty node. New nodes are always writable; a
// transaction remembers them as its own.
func (w *writer[T]) newNode() *Node[T] {
	n := new(Node[T])
	if w.owned != nil {
		w.owned[n] = struct{}{}
	}
	return n
}

// release tells w that n is no longer part of the trie. A transaction
// removes it from its set: nothing else references n, it was created or
// copied by the transaction and its only parent slot now holds something
// else. In place and persistent there is nothing to do.
func (w *writer[T]) release(n *Node[T]) {
	if w.owned != nil {
		delete(w.owned, n)
	}
}

// leafWithValue returns a leaf with prefix of l and value val, to be put
// into the slot of l. In place l itself is changed; otherwise it is a new
// leaf, since l may be shared with older versions. A transaction doesn't
// track the leaves it created, so it always takes a new one as well.
func (w *writer[T]) leafWithValue(l *Leaf[T], val T) *Leaf[T] {
	if w.persist || w.owned != nil {
		c := *l
		c.Value = val
		return &c
	}
	l.Value = val
	return l
}

// fringeWithValue is like leafWithValue for a fringe.
func (w *writer[T]) fringeWithValue(f *Fringe[T], val T) *Fringe[T] {
	if w.persist || w.owned != nil {
		return &Fringe[T]{Value: val}
	}
	f.Value = val
	return f
}

// cloneFlat returns a copy of n with its own prefix table and slot array.
// Values are copied by assignment, slot contents are copied as pointers:
// kids, skips, leaves and fringes are shared with n. Changes to the copy's
// arrays, e.g. InsertAt or DeleteAt, don't affect n.
func (n *Node[T]) cloneFlat() *Node[T] {
	return &Node[T]{
		Prefixes: n.Prefixes.Clone(nil),
		Children: *n.Children.Clone(nil),
	}
}

// ---- simple operations ----

// Insert adds or updates pfx below the root n. pfx must be valid and masked.
// It reports whether pfx already existed.
func (n *Node[T]) Insert(pfx netip.Prefix, val T) (exists bool) {
	var w writer[T]
	return w.insertFrom(n, 0, pfx, val)
}

// InsertPersist is the persistent Insert: the trie below n stays unchanged,
// the result is a new version that shares everything off the path of pfx
// with it. n may be nil for an empty trie. It returns the root of the new
// version and whether pfx existed.
func (n *Node[T]) InsertPersist(pfx netip.Prefix, val T) (newRoot *Node[T], exists bool) {
	w := writer[T]{persist: true}
	return n.insertWith(&w, pfx, val)
}

// insertWith inserts pfx with writer w, starting with a writable root. n may
// be nil for an empty trie. It returns the root after the insert.
func (n *Node[T]) insertWith(w *writer[T], pfx netip.Prefix, val T) (newRoot *Node[T], exists bool) {
	if n == nil {
		newRoot = w.newNode()
	} else {
		newRoot = w.writable(n)
	}
	exists = w.insertFrom(newRoot, 0, pfx, val)
	return newRoot, exists
}

// Delete removes pfx below the root n. pfx must be valid and masked.
// It reports whether pfx existed.
func (n *Node[T]) Delete(pfx netip.Prefix) (exists bool) {
	var f Found[T]
	n.Find(pfx, &f)
	if !f.Exists() {
		return false
	}
	f.Delete()
	return true
}

// Get returns the value of the exact prefix pfx below the root n and
// whether it exists. pfx must be valid and masked. A nil root has no
// prefixes.
func (n *Node[T]) Get(pfx netip.Prefix) (val T, exists bool) {
	if n == nil {
		return val, false
	}
	var f Found[T]
	n.Find(pfx, &f)
	return f.Value()
}

// insertFrom adds or updates pfx, starting at the node n at depth d. It
// reports whether pfx already existed. n must be on the path of pfx, with
// d <= strideCount of pfx, and writable. Insert starts at the root,
// Found.Store at the node where the search ended.
//
// insertFrom descends along the octets of pfx until it reaches the place
// given by the placement rules. On the way it may meet a slot that is
// occupied by something not on the path of pfx; that collision is resolved
// by a split, which creates exactly one new node. See Placement and Split
// in the package documentation.
//
// Every node that is changed is made writable first, top down: before the
// loop descends into a kid, the kid is made writable and, if that gave a
// different node, linked into the slot of the already writable parent.
func (w *writer[T]) insertFrom(n *Node[T], d int, pfx netip.Prefix, val T) (exists bool) {
	pfxLen := pfx.Bits()
	strideCount, modBits := divMod8(pfxLen)
	a := ToU128(pfx.Addr())

	// The deepest possible node: depth 3 for IPv4, 15 for IPv6. A /32 or
	// /128 is never stored in a prefix table, it is a fringe at this depth
	// or a leaf above.
	maxDepth := pfx.Addr().BitLen()/8 - 1

	// Loop invariant: n is a writable node at depth d on the path of pfx,
	// d <= strideCount.
	for {
		octet := a.octet(d)
		// pfx ends in the stride of this node: it belongs into the prefix
		// table. InsertAt reports whether the index was already set.
		if d == strideCount {
			return n.Prefixes.InsertAt(art.PfxToIdx(octet, modBits), val)
		}

		// pfx ends deeper. Look at the slot of the next octet on its path.
		anyKid, ok := n.Children.Get(octet)

		// Free slot: store pfx right here, as fringe or leaf. This is the
		// leaf compression of BART, no nodes are created for the rest of
		// the path.
		if !ok {
			n.Children.InsertAt(octet, newLeafOrFringe(d, pfx, val))
			return false
		}

		// Occupied slot: descend or resolve the collision.
		switch kid := anyKid.(type) {
		case *Node[T]:
			// Plain edge, the kid is at depth d+1 and on the path of pfx
			// (same octet). strideCount > d, so we can't overshoot.
			// Make it writable, relink it if that gave another node.
			wkid := w.writable(kid)
			if wkid != kid {
				n.Children.InsertAt(octet, wkid)
			}
			n, d = wkid, d+1

		case *Skip[T]:
			// Jump edge. We may descend only if the skipped octets match
			// pfx (covers) and pfx does not end above the jump target
			// (kid.depth <= strideCount).
			if kid.depth <= strideCount && kid.Covers(a) {
				// Make the target writable. A skip is never changed: if
				// that gave another node, a new skip with the same base
				// and depth points to it.
				target := w.writable(kid.node)
				if target != kid.node {
					n.Children.InsertAt(octet, &Skip[T]{base: kid.base, depth: kid.depth, node: target})
				}
				n, d = target, kid.depth
				continue
			}

			// Split the jump, see Split in the package documentation.
			//
			// k is the depth of the new node mid:
			//  - commonOctets: the paths of pfx and the jump diverge at
			//    octet k, so mid must decide on that octet,
			//  - strideCount: or pfx ends earlier, then it goes into the
			//    prefix table of mid,
			//  - kid.depth: never chosen, one of the two above is always
			//    smaller (otherwise the jump would have covered pfx
			//    above); a bound for the reader and against a broken
			//    invariant, not a case of its own.
			// Also k > d: pfx and the jump share the slot octet d.
			k := min(commonOctets(a, kid.base), kid.depth, strideCount) // d < k < kid.depth
			mid := w.newNode()

			// The old jump continues below mid, at its own octet k.
			// Base and depth of a skip are absolute, so the same object
			// stays valid, the jump just got shorter. Neither the skip nor
			// its target is changed, so neither needs to be writable. If
			// mid is directly above the target, the jump vanishes and a
			// plain edge is used (invariant 2).
			if kid.depth == k+1 {
				mid.Children.InsertAt(kid.base.octet(k), kid.node) // the jump vanishes
			} else {
				mid.Children.InsertAt(kid.base.octet(k), kid) // same skip, shorter jump
			}

			// mid takes the old slot, as plain edge or as new jump.
			n.Children.InsertAt(octet, newEdge(mid, d, k, a))

			// Continue the loop in mid: pfx goes into its prefix table
			// (k == strideCount) or into a slot that is free for sure,
			// since the paths diverge at octet k.
			n, d = mid, k

		case *Leaf[T]:
			// Same prefix: just update the value.
			if kid.Prefix() == pfx {
				n.Children.InsertAt(octet, w.leafWithValue(kid, val))
				return true
			}

			// Split the leaf, see Split in the package documentation.
			//
			// The new node mid gets both prefixes. Its depth k is the
			// first depth where the two prefixes can be told apart:
			//  - commonOctets: their paths diverge at octet k,
			//  - strideCount, leaf strideCount: or one of them ends
			//    earlier and goes into the prefix table of mid,
			//  - maxDepth: never decides alone: prefixes with different
			//    addresses have at most maxDepth common octets, of two with
			//    the same address the shorter one ends at maxDepth or
			//    before. Two host routes differing only in the last octet
			//    get k = maxDepth from commonOctets and become fringes
			//    there. A bound for the reader, not a case.
			// Also k > d: both share the slot octet d.
			//
			// This is the decisive difference to BART: BART pushes the leaf
			// down one level and loops, which builds a chain of nodes for
			// every common octet. Here the split lands directly at depth k.
			la := ToU128(kid.Prefix().Addr())
			k := min(commonOctets(a, la), strideCount, kid.Prefix().Bits()>>3, maxDepth) // k > d
			mid := w.newNode()
			mid.placeLeaf(k, kid, la)
			n.Children.InsertAt(octet, newEdge(mid, d, k, a))

			// Continue the loop in mid. pfx can't collide again: either one
			// of the two ends in mid's stride and goes into its prefix
			// table, or their octets differ at depth k.
			n, d = mid, k

		case *Fringe[T]:
			// Same prefix: a fringe at depth d is the prefix of length
			// 8(d+1) on this path. Just update the value.
			if isFringe(d, pfxLen) {
				n.Children.InsertAt(octet, w.fringeWithValue(kid, val))
				return true
			}

			// pfx is more specific and lies below the fringe. A node at
			// depth d+1 is needed now, and the fringe moves into it as its
			// default route, index 1, see Placement. No search for a
			// diverging depth is needed: the fringe ends exactly at d+1.
			mid := w.newNode()
			mid.Prefixes.InsertAt(1, kid.Value)
			n.Children.InsertAt(octet, mid)
			n, d = mid, d+1

		default:
			panic("logic error, wrong node type")
		}
	}
}

// ---- Find and Found ----

// location says where Find found the prefix.
type location uint8

const (
	locNone   location = iota // not in the trie
	locTable                  // in the prefix table of Found.node, at Found.idx
	locLeaf                   // as leaf in slot Found.octet of Found.node
	locFringe                 // as fringe in slot Found.octet of Found.node
)

// frame is one ancestor on the path recorded by Find.
type frame[T any] struct {
	node  *Node[T]
	depth int
	octet uint8 // the slot in node through which the path continues
}

// Found is the result of Find: where the prefix is, or where the search for
// it ended, and the path of ancestors from the root. It allows to read,
// store and delete the prefix without searching again, see Modify.
//
// A Found is only valid as long as the trie is not changed by anything
// else; after Store or Delete it must not be used again.
type Found[T any] struct {
	pfx    netip.Prefix
	a      U128 // pfx.Addr() as U128
	is4    bool
	pfxLen int

	// node at depth holds pfx (loc != locNone), or is the node where the
	// search ended: the place to start an insert from.
	node  *Node[T]
	depth int
	loc   location
	octet uint8 // slot of a leaf or fringe
	idx   uint8 // ART index of a table prefix

	// path holds the ancestors of node, from the root down; sp is their
	// number. Delete needs the parent of the node it merges.
	path [maxTreeDepth]frame[T]
	sp   int
}

// Find searches the exact prefix pfx below the root n and writes the result
// to f, overwriting all of it. pfx must be valid and masked. Find only
// reads, it never changes the trie.
//
// f is passed in and not returned: a Found holds the whole path and is a
// few hundred bytes large, returning it costs a copy on every call.
//
// The descent is the one of Insert: follow the octets of pfx until it ends
// in the stride of a node (then it can only be in the prefix table), or
// until a slot holds no edge on its path (then it can only be the leaf or
// fringe in that slot, or it is not in the trie).
func (n *Node[T]) Find(pfx netip.Prefix, f *Found[T]) {
	f.pfx = pfx
	f.a = ToU128(pfx.Addr())
	f.is4 = pfx.Addr().Is4()
	f.pfxLen = pfx.Bits()
	f.loc = locNone
	f.sp = 0
	strideCount, modBits := divMod8(f.pfxLen)

	d := 0
	for {
		octet := f.a.octet(d)
		// on return, n at depth d is where pfx is or would be inserted
		f.node, f.depth = n, d

		// pfx ends in the stride of this node: only the prefix table
		if d == strideCount {
			f.idx = art.PfxToIdx(octet, modBits)
			if n.Prefixes.Test(f.idx) {
				f.loc = locTable
			}
			return
		}

		// pfx ends deeper: follow the slot of the next octet
		anyKid, ok := n.Children.Get(octet)
		if !ok {
			return // free slot, not in the trie
		}

		switch kid := anyKid.(type) {
		case *Node[T]:
			// plain edge: remember the way back and descend
			f.path[f.sp&depthMask] = frame[T]{n, d, octet}
			f.sp++
			n, d = kid, d+1

		case *Skip[T]:
			// Jump edge: pfx can only be below the target if the skipped
			// octets match and pfx does not end above the target. In both
			// other cases pfx is not in the trie: the jump says that nothing
			// else exists in this slot.
			if kid.depth > strideCount || !kid.Covers(f.a) {
				return
			}
			f.path[f.sp&depthMask] = frame[T]{n, d, octet}
			f.sp++
			n, d = kid.node, kid.depth

		case *Leaf[T]:
			// a leaf holds exactly one prefix, it must be pfx
			if kid.Prefix() == pfx {
				f.loc, f.octet = locLeaf, octet
			}
			return

		case *Fringe[T]:
			// a fringe holds exactly the prefix of length 8(d+1) on this path
			if isFringe(d, f.pfxLen) {
				f.loc, f.octet = locFringe, octet
			}
			return

		default:
			panic("logic error, wrong node type")
		}
	}
}

// Exists reports whether Find found the prefix.
func (f *Found[T]) Exists() bool {
	return f.loc != locNone
}

// Value returns the value of the found prefix and whether it exists.
func (f *Found[T]) Value() (val T, exists bool) {
	switch f.loc {
	case locTable:
		return f.node.Prefixes.MustGet(f.idx), true
	case locLeaf:
		return f.node.Children.MustGet(f.octet).(*Leaf[T]).Value, true
	case locFringe:
		return f.node.Children.MustGet(f.octet).(*Fringe[T]).Value, true
	default:
		return val, false
	}
}

// Store sets the value of the prefix in place: an update if it exists,
// otherwise an insert, which starts at the node where Find ended and not at
// the root again. It reports whether the prefix existed.
func (f *Found[T]) Store(val T) (existed bool) {
	var w writer[T]
	return f.store(&w, val)
}

// Delete removes the found prefix in place and restores invariant 1 by
// merging the node it changed into its parent, if needed, see Merge in the
// package documentation. The prefix must exist.
func (f *Found[T]) Delete() {
	var w writer[T]
	f.delete(&w)
}

// StorePersist is the persistent Store: the trie Find searched stays
// unchanged, the result is a new version that shares everything off the
// path with it. It returns the root of the new version and whether the
// prefix existed.
func (f *Found[T]) StorePersist(val T) (newRoot *Node[T], existed bool) {
	w := writer[T]{persist: true}
	return f.storeWith(&w, val)
}

// DeletePersist is the persistent Delete, see StorePersist. It returns the
// root of the new version. The prefix must exist.
func (f *Found[T]) DeletePersist() (newRoot *Node[T]) {
	w := writer[T]{persist: true}
	return f.deleteWith(&w)
}

// storeWith makes the path writable with w, then stores. It returns the
// writable root.
func (f *Found[T]) storeWith(w *writer[T], val T) (newRoot *Node[T], existed bool) {
	newRoot = f.makeWritable(w)
	existed = f.store(w, val)
	return newRoot, existed
}

// deleteWith makes the path writable with w, then deletes. It returns the
// writable root.
func (f *Found[T]) deleteWith(w *writer[T]) (newRoot *Node[T]) {
	newRoot = f.makeWritable(w)
	f.delete(w)
	return newRoot
}

// store sets the value with writer w, see Store. f.node must be writable.
func (f *Found[T]) store(w *writer[T], val T) (existed bool) {
	switch f.loc {
	case locTable:
		f.node.Prefixes.InsertAt(f.idx, val)
	case locLeaf:
		leaf := f.node.Children.MustGet(f.octet).(*Leaf[T])
		f.node.Children.InsertAt(f.octet, w.leafWithValue(leaf, val))
	case locFringe:
		fringe := f.node.Children.MustGet(f.octet).(*Fringe[T])
		f.node.Children.InsertAt(f.octet, w.fringeWithValue(fringe, val))
	default:
		// Not in the trie: the insert continues where the search ended.
		// That node is on the path of pfx, at a depth <= its strideCount,
		// the precondition of insertFrom.
		w.insertFrom(f.node, f.depth, f.pfx, val)
		return false
	}
	return true
}

// delete removes the found prefix, see Delete. f.node and the nodes on the
// path must be writable. It changes only those nodes, the merge moves
// shared skips and leaves or creates new objects; w only learns which
// node a merge removed, see release.
func (f *Found[T]) delete(w *writer[T]) {
	switch f.loc {
	case locTable:
		f.node.Prefixes.DeleteAt(f.idx)
	case locLeaf, locFringe:
		f.node.Children.DeleteAt(f.octet)
	default:
		panic("logic error, Delete of a prefix that doesn't exist")
	}
	f.merge(w)
}

// makeWritable makes the recorded path writable top down, from the root to
// f.node, and returns the writable root. The path entries and f.node are
// replaced by their writable nodes, so store, delete and merge change only
// those.
//
// Each node on the path is linked into the slot of its already writable
// parent (rule 2 in Writing): a plain edge gets the node itself, a jump a
// new skip with the same base and depth. In place this changes nothing,
// writable returns the nodes themselves.
func (f *Found[T]) makeWritable(w *writer[T]) (root *Node[T]) {
	// the node below path[i] is path[i+1], and f.node below the last one
	child := func(i int) (*Node[T], int) {
		if i+1 < f.sp {
			return f.path[i+1].node, f.path[i+1].depth
		}
		return f.node, f.depth
	}

	if f.sp == 0 {
		// f.node is the root itself
		f.node = w.writable(f.node)
		return f.node
	}

	root = w.writable(f.path[0].node)
	f.path[0].node = root

	for i := range f.sp {
		parent := f.path[i] // writable already
		kid, kidDepth := child(i)
		wkid := w.writable(kid)

		if wkid != kid {
			if kidDepth == parent.depth+1 {
				parent.node.Children.InsertAt(parent.octet, wkid)
			} else {
				// the slot holds a skip, keep its base and depth
				old := parent.node.Children.MustGet(parent.octet).(*Skip[T])
				parent.node.Children.InsertAt(parent.octet, &Skip[T]{base: old.base, depth: old.depth, node: wkid})
			}
		}

		if i+1 < f.sp {
			f.path[i+1].node = wkid
		} else {
			f.node = wkid
		}
	}
	return root
}

// merge restores invariant 1 after f.node lost an entry, see Merge in the
// package documentation.
//
// Only f.node can violate the invariant now, its ancestors are unchanged.
// The root is never merged. Any other node had two or more entries before
// the delete (invariant 1), so it has at least one left: with one entry it
// is replaced in its parent slot by that entry, which keeps the number of
// entries of the parent, and the merge ends there. With two or more, there
// is nothing to do.
//
// The replaced node is no longer part of the trie, w releases it.
func (f *Found[T]) merge(w *writer[T]) {
	if f.sp == 0 {
		return // f.node is the root
	}
	n, d := f.node, f.depth
	parent := f.path[(f.sp-1)&depthMask]

	switch n.entries() {
	case 0:
		// impossible by invariant 1, see above; removing the empty node
		// would cascade up to the ancestors
		panic("logic error, merge of an empty node, invariant 1 violated")
	case 1:
		// one slot before, one slot after: the parent keeps its count
		parent.node.Children.InsertAt(parent.octet, n.lastEntry(d, f.a, f.is4, parent.depth))
		w.release(n)
	}
}

// ---- transactions ----

// TxnWriter is the writer of a transaction, for bart.Txn: it copies each
// node at most once, then changes its copies in place. See Transactions in
// the package documentation.
//
// A TxnWriter must only be used by one goroutine. After Close it must not
// be used again: the trie it worked on may be published, its nodes are no
// longer its own.
type TxnWriter[T any] struct {
	w      writer[T]
	closed bool
}

// NewTxnWriter returns a writer for a new transaction.
func NewTxnWriter[T any]() *TxnWriter[T] {
	return &TxnWriter[T]{w: writer[T]{owned: map[*Node[T]]struct{}{}}}
}

// Insert inserts or updates pfx below root, which may be nil. It returns
// the root after the insert and whether pfx existed.
func (tw *TxnWriter[T]) Insert(root *Node[T], pfx netip.Prefix, val T) (newRoot *Node[T], exists bool) {
	tw.mustBeOpen()
	return root.insertWith(&tw.w, pfx, val)
}

// Store stores val for the prefix found with Find on the current root of
// the transaction. It returns the root after the store and whether the
// prefix existed.
func (tw *TxnWriter[T]) Store(f *Found[T], val T) (newRoot *Node[T], existed bool) {
	tw.mustBeOpen()
	return f.storeWith(&tw.w, val)
}

// Delete deletes the prefix found with Find on the current root of the
// transaction, it must exist. It returns the root after the delete. A root
// that is empty afterwards leaves the owned set: the caller drops it (an
// empty IP version has no root), kept in the set it would stay alive until
// the transaction ends and be counted by Owned.
func (tw *TxnWriter[T]) Delete(f *Found[T]) (newRoot *Node[T]) {
	tw.mustBeOpen()
	newRoot = f.deleteWith(&tw.w)
	if newRoot.IsEmpty() {
		tw.w.release(newRoot)
	}
	return newRoot
}

// Owned returns the number of nodes the transaction created or copied.
func (tw *TxnWriter[T]) Owned() int {
	return len(tw.w.owned)
}

// Close ends the transaction: the writer forgets its nodes and panics on
// any further use.
func (tw *TxnWriter[T]) Close() {
	tw.w.owned = nil
	tw.closed = true
}

// mustBeOpen panics if the transaction is closed. A closed writer would
// fall back to in place changes on nodes that may be published already.
func (tw *TxnWriter[T]) mustBeOpen() {
	if tw.closed {
		panic("bart: transaction used after Commit")
	}
}
