// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"net/netip"

	"github.com/gaissmai/bart/internal/nodes"
)

// Txn is a transaction on a [Table]: it batches many updates into one new
// table, much cheaper than one persistent update per change.
//
// A persistent update copies the whole path of the prefix, also the root
// with its large slot array, even if the previous update copied the same
// nodes and nobody sees that intermediate version. A transaction copies
// each node only once; its copies and new nodes are its own and are changed
// in place afterwards. After a burst of updates, e.g. a BGP session reset,
// most of them only cost the change itself.
//
//	tx := current.Load().Txn()
//	for _, u := range updates {
//		if u.withdraw {
//			tx.Delete(u.pfx)
//		} else {
//			tx.Insert(u.pfx, u.route)
//		}
//	}
//	current.Store(tx.Commit())
//
// The table the transaction started from stays unchanged during and after
// the transaction, readers may keep using it. Get, Lookup and Contains on
// the transaction see its current state.
//
// A Txn must only be used by one goroutine. Commit returns the new table
// and ends the transaction; any further use panics. To discard a
// transaction, just drop it. A Txn must not be copied by value, a copy
// panics on first use: original and copy would share writable nodes but
// count prefixes separately.
//
// Values are not copied: the committed table shares them with the table
// the transaction started from. If T is or contains a pointer, slice or
// map, never change a value from either table in place, also not the old
// value in a Modify callback; store a new value instead. See Persistent
// updates in [Table].
type Txn[T any] struct {
	_    noCopy  // go vet copylocks reports copies
	self *Txn[T] // set by Table.Txn, a copy by value doesn't match

	root4 *nodes.Node[T]
	root6 *nodes.Node[T]
	size4 int
	size6 int

	w *nodes.TxnWriter[T]
}

// Txn starts a transaction on t, see [Txn].
func (t *Table[T]) Txn() *Txn[T] {
	tx := &Txn[T]{
		root4: t.root4,
		root6: t.root6,
		size4: t.size4,
		size6: t.size6,
		w:     nodes.NewTxnWriter[T](),
	}
	tx.self = tx
	return tx
}

// Commit ends the transaction and returns the new table. Any further use of
// the transaction panics: its nodes now belong to the returned table.
func (tx *Txn[T]) Commit() *Table[T] {
	tx.mustBeOpen()
	tx.w.Close()
	tx.w = nil
	return &Table[T]{root4: tx.root4, root6: tx.root6, size4: tx.size4, size6: tx.size6}
}

// Insert adds or updates pfx with value val, see [Table.Insert].
func (tx *Txn[T]) Insert(pfx netip.Prefix, val T) {
	tx.mustBeOpen()
	if !pfx.IsValid() {
		return
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	rp := tx.rootPtr(is4)
	var exists bool
	*rp, exists = tx.w.Insert(*rp, pfx, val)
	if !exists {
		tx.sizeAdd(is4, 1)
	}
}

// Delete removes the exact prefix pfx, see [Table.Delete].
func (tx *Txn[T]) Delete(pfx netip.Prefix) {
	tx.mustBeOpen()
	if !pfx.IsValid() {
		return
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	rp := tx.rootPtr(is4)
	if *rp == nil {
		return
	}
	var f nodes.Found[T]
	(*rp).Find(pfx, &f)
	if !f.Exists() {
		return
	}
	*rp = tx.w.Delete(&f)
	if (*rp).IsEmpty() {
		*rp = nil
	}
	tx.sizeAdd(is4, -1)
}

// Modify reads, changes or deletes the value of pfx in one descent, see
// [Table.Modify] for the callback.
//
// As with [Table.ModifyPersist], the callback gets the stored value
// itself, which may still be shared with the table the transaction started
// from: don't change data it points to, return a new value instead.
func (tx *Txn[T]) Modify(pfx netip.Prefix, cb func(old T, found bool) (T, Op)) (val T, exists bool) {
	tx.mustBeOpen()
	if !pfx.IsValid() {
		return val, false
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()
	rp := tx.rootPtr(is4)

	var f nodes.Found[T]
	var old T
	var found bool
	if *rp != nil {
		(*rp).Find(pfx, &f)
		old, found = f.Value()
	}
	newVal, op := cb(old, found)

	switch op {
	case OpKeep:
		return old, found

	case OpStore:
		var existed bool
		if *rp == nil {
			*rp, existed = tx.w.Insert(nil, pfx, newVal)
		} else {
			*rp, existed = tx.w.Store(&f, newVal)
		}
		if !existed {
			tx.sizeAdd(is4, 1)
		}
		return newVal, true

	case OpDelete:
		if found {
			*rp = tx.w.Delete(&f)
			if (*rp).IsEmpty() {
				*rp = nil
			}
			tx.sizeAdd(is4, -1)
		}
		return val, false

	default:
		panic(fmt.Sprintf("bart: Txn.Modify callback returned invalid %v", op))
	}
}

// Union inserts all prefixes of o into the transaction, see
// [Table.Union]. o may be the table the transaction started from or any
// other table; it isn't changed.
func (tx *Txn[T]) Union(o *Table[T]) {
	tx.mustBeOpen()
	for pfx, val := range o.All() {
		tx.Insert(pfx, val)
	}
}

// Get returns the value of the exact prefix pfx in the current state of the
// transaction, see [Table.Get].
func (tx *Txn[T]) Get(pfx netip.Prefix) (val T, exists bool) {
	tx.mustBeOpen()
	view := tx.view()
	return view.Get(pfx)
}

// Lookup performs a longest-prefix match in the current state of the
// transaction, see [Table.Lookup].
func (tx *Txn[T]) Lookup(ip netip.Addr) (val T, ok bool) {
	tx.mustBeOpen()
	view := tx.view()
	return view.Lookup(ip)
}

// LookupPrefix is [Table.LookupPrefix] on the current state of the
// transaction.
func (tx *Txn[T]) LookupPrefix(pfx netip.Prefix) (val T, ok bool) {
	tx.mustBeOpen()
	view := tx.view()
	return view.LookupPrefix(pfx)
}

// LookupPrefixLPM is [Table.LookupPrefixLPM] on the current state of the
// transaction.
func (tx *Txn[T]) LookupPrefixLPM(pfx netip.Prefix) (lpmPfx netip.Prefix, val T, ok bool) {
	tx.mustBeOpen()
	view := tx.view()
	return view.LookupPrefixLPM(pfx)
}

// Contains reports whether any prefix covers ip in the current state of the
// transaction, see [Table.Contains].
func (tx *Txn[T]) Contains(ip netip.Addr) bool {
	tx.mustBeOpen()
	view := tx.view()
	return view.Contains(ip)
}

// Size returns the prefix count in the current state of the transaction.
func (tx *Txn[T]) Size() int {
	tx.mustBeOpen()
	return tx.size4 + tx.size6
}

// view returns a table value on the current roots, for the read methods.
// It lives on the stack of the caller, the read methods don't keep it.
func (tx *Txn[T]) view() Table[T] {
	return Table[T]{root4: tx.root4, root6: tx.root6, size4: tx.size4, size6: tx.size6}
}

func (tx *Txn[T]) rootPtr(is4 bool) **nodes.Node[T] {
	if is4 {
		return &tx.root4
	}
	return &tx.root6
}

func (tx *Txn[T]) sizeAdd(is4 bool, delta int) {
	if is4 {
		tx.size4 += delta
	} else {
		tx.size6 += delta
	}
}

// mustBeOpen panics after Commit, on a copy by value and on a Txn that
// was not created by Table.Txn, e.g. the zero value.
func (tx *Txn[T]) mustBeOpen() {
	if tx.self != tx {
		panic("bart: Txn not created by Table.Txn, or copied by value")
	}
	if tx.w == nil {
		panic("bart: Txn used after Commit")
	}
}

// noCopy makes go vet's copylocks check report copies of a struct that
// embeds it. Lock and Unlock are never called.
type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}
