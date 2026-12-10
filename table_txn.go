// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"net/netip"
	"sync"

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
// the transaction, readers may keep using it. It must not be updated in
// place while the transaction is open or while the committed table is in
// use: they share nodes, see Table. Get, Lookup and Contains on the
// transaction see its current state.
//
// A Txn must only be used by one goroutine. Commit returns the new table
// and ends the transaction; any further use panics. To discard a
// transaction, just drop it. A Txn must not be copied by value, see Copies
// below.
//
// Values are not copied: the committed table shares them with the table
// the transaction started from. If T is or contains a pointer, slice or
// map, never change a value from either table in place, also not the old
// value in a Modify callback; store a new value instead. See Persistent
// updates in [Table].
//
// # Copies
//
// A Txn is used through the pointer that [Table.Txn] returns and must not
// be copied by value. Original and copy would share the nodes the
// transaction owns and change them in place, but count the prefixes
// separately: after a commit the size of the table could be wrong.
//
// Two checks catch copies:
//
//   - At compile time, go vet's copylocks check reports a copy, because a
//     Txn contains a zero-length sync.Mutex array, as Table does.
//   - At run time, every method panics on a copy, see below.
//
// For the run time check, Table.Txn stores the address of the new Txn in
// the Txn itself, and every method compares it with its receiver. A copy
// by value copies that field too, but lies at another address, so in a
// method called on the copy the stored address doesn't match:
//
//	original  at 0xc000100000, stored 0xc000100000: equal, ok
//	copy      at 0xc000200000, stored 0xc000100000: different, panic
//
// The original stays usable, only the copy is blocked. The zero value, a
// Txn not created by Table.Txn, has no address stored and panics the same
// way; it would have no writer anyway. The check costs one comparison of
// two pointers per method call. The address is stable: Table.Txn returns
// a pointer, the Txn lives on the heap, and Go doesn't move heap objects.
//
// The run time check sees what go vet doesn't, e.g. copies made with
// reflect. It reports the use of a copy, not the copying itself; and a
// copy written back to the address of the original passes it. The same
// technique protects strings.Builder in the standard library.
type Txn[T any] struct {
	// used by -copylocks checker from `go vet`, as in Table
	_ [0]sync.Mutex

	// the address of this Txn, set by Table.Txn; a copy by value carries
	// the address of the original, see Copies and mustBeOpen
	self *Txn[T]

	root4 *nodes.Node[T]
	root6 *nodes.Node[T]
	size4 int
	size6 int

	w *nodes.TxnWriter[T]

	// set while Modify runs its callback, see mustBeWritable
	inModify bool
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
	tx.mustBeWritable()
	tx.w.Close()
	tx.w = nil
	return &Table[T]{root4: tx.root4, root6: tx.root6, size4: tx.size4, size6: tx.size6}
}

// Insert adds or updates pfx with value val, see [Table.Insert].
func (tx *Txn[T]) Insert(pfx netip.Prefix, val T) {
	tx.mustBeWritable()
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
	tx.mustBeWritable()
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
// cb must not change the transaction: Insert, Delete, Modify, Union or
// Commit on tx in cb panics, reads are allowed.
//
// As with [Table.ModifyPersist], the callback gets the stored value
// itself, which may still be shared with the table the transaction started
// from: don't change data it points to, return a new value instead.
func (tx *Txn[T]) Modify(pfx netip.Prefix, cb func(old T, found bool) (T, Op)) (val T, exists bool) {
	tx.mustBeWritable()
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
	newVal, op := tx.callModify(cb, old, found)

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
	tx.mustBeWritable()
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

// mustBeWritable is mustBeOpen for the methods that change the
// transaction or end it. It also panics in a Modify callback: Modify
// changes the trie at the position it found before the callback, a change
// in between would make that position stale.
func (tx *Txn[T]) mustBeWritable() {
	tx.mustBeOpen()
	if tx.inModify {
		panic("bart: Txn updated in a Modify callback")
	}
}

// callModify calls the Modify callback cb, a change of tx in cb panics,
// see mustBeWritable. The flag is reset also if cb panics.
func (tx *Txn[T]) callModify(cb func(old T, found bool) (T, Op), old T, found bool) (T, Op) {
	tx.inModify = true
	defer func() { tx.inModify = false }()
	return cb(old, found)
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
