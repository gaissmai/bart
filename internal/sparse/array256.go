// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

// Package sparse provides a compact and efficient sparse array
// implementation for addressable key ranges from [0..255].
//
// It is optimized for use in radix tries and lookup structures
// where only a small subset of possible keys contain actual data.
//
// Internally, an Array256 combines a fixed-size BitSet256 with
// a compact packed items slice. The bitset tracks which key slots
// are occupied, while the items slice stores the associated payloads.
// The position of a payload in items is the number of set bits below
// its key, the rank. To keep this mapping cheap, the Array256 carries a
// tiny rank cache with the cumulative popcounts of the bitset words, so
// that a rank needs one popcount instead of four.
//
// Lookup is O(1). Insertion and deletion are O(1) for the bitset and the
// rank cache and O(n) only for shifting the items in items.
//
// This module avoids memory allocations where possible and provides
// predictable performance even under heavy insert/delete workloads.
package sparse

import (
	"iter"
	"math/bits"

	"github.com/gaissmai/bart/internal/bitset"
)

// Array256 is a popcount-compressed sparse array for up to 256 item slots.
//
// Internally, it consists of:
//   - a BitSet256, where each set bit marks a present slot (i.e., key i used)
//   - a compact items slice, which stores the payloads only for the set bits
//   - a rank cache, the cumulative popcounts of the bitset words
//
// Each occupied index i ∈ [0..255] can be tested using .Test(i).
// The position of its item within items is the number of set bits below i.
//
// Invariants, maintained by InsertAt and DeleteAt:
//   - len(items) equals the number of set bits in the BitSet256
//   - items[k] is the item of the k-th set bit, counted in ascending index order
//   - cum[w] equals the number of set bits in the bitset words below word w,
//     hence cum[0] is always 0 and no cum value exceeds 192
//
// Direct mutation of the embedded bitsetBitSet256 (via Set, Clear) is
// forbidden and will panic, because it would break the invariants above.
//
// This structure allows extremely fast and compact prefix-based routing,
// highly efficient child-node containers in prefix tries, or memory-safe
// alternatives to map[uint8]T with deterministic iteration.
//
// On 64-bit platforms an Array256 occupies 64 bytes: 32 bytes for the bitset,
// 24 bytes for the slice header and 4 bytes for the rank cache plus 4 bytes
// of padding.
//
// Example layout:
//
//	BitSet256:   [0 1 0 0 0 1 0..]   // bits 1 and 5 set
//	items:       [T0, T1]            // a.items[0] <-> key 1, a.items[1] <-> key 5
type Array256[T any] struct {
	bitset.BitSet256
	items []T

	// cum is the rank cache: cum[w] is the number of set bits in the words
	// below w. It is read by rank0 and updated by InsertAt and DeleteAt.
	// The values never exceed 192 (three full words), so uint8 is sufficient.
	cum [4]uint8
}

// Set panics. The bitset is internally coupled with items[] and the rank cache.
// Use InsertAt to add or overwrite at index i.
func (a *Array256[T]) Set(uint8) {
	panic("forbidden, use InsertAt")
}

// Clear panics. The bitset is internally coupled with items[] and the rank cache.
// Use DeleteAt to remove index i.
func (a *Array256[T]) Clear(uint8) {
	panic("forbidden, use DeleteAt")
}

// Len returns the number of elements in a.
func (a *Array256[T]) Len() int {
	return len(a.items)
}

// rank0 returns the number of set bits strictly below index i.
//
// If the bit for i is set, rank0(i) is the position of its item in items.
// If the bit for i is not set, rank0(i) is the position at which an item
// for i must be inserted to keep items ordered by index.
//
// The result is computed from the cumulative word counts in cum plus one
// popcount of the bits below i in its own word.
func (a *Array256[T]) rank0(i uint8) int {
	wi := i >> 6
	mask := uint64(1)<<(i&63) - 1
	return int(a.cum[wi]) + bits.OnesCount64(a.BitSet256[wi]&mask)
}

// incrCum updates the rank cache after a bit was set at index i:
// every word above the word of i now has one more set bit below it.
func (a *Array256[T]) incrCum(i uint8) {
	for w := i>>6 + 1; w < 4; w++ {
		a.cum[w]++
	}
}

// decrCum updates the rank cache after the bit at index i was cleared:
// every word above the word of i now has one less set bit below it.
func (a *Array256[T]) decrCum(i uint8) {
	for w := i>>6 + 1; w < 4; w++ {
		a.cum[w]--
	}
}

// Get returns the value at index i and whether it exists.
//
// If the bit for i is not set, ok is false and value is the zero-value of T.
//
// example: a.Get(5) -> a.items[1]
//
//	                        ⬇
//	BitSet256:   [0|0|1|0|0|1|0|...|1] <- 3 bits set
//	items:       [*|*|*]               <- len(items) = 3
//	                ⬆
//
//	BitSet256.Test(5):     true
//	a.rank0(5):            1   (the set bit at index 2 lies below index 5)
func (a *Array256[T]) Get(i uint8) (value T, ok bool) {
	// The word of the bitset is loaded once and used for both the presence test
	// and the rank, which also keeps the inline cost low.
	wi := i >> 6
	bit := uint64(1) << (i & 63)

	// Test() manually inlined
	w := a.BitSet256[wi]
	if w&bit == 0 {
		return
	}

	// rank0 manually inlined
	return a.items[int(a.cum[wi])+bits.OnesCount64(w&(bit-1))], true
}

// MustGet returns the value at index i without checking if it exists.
//
// Use only after ensuring i is set (via Test(i)); otherwise it returns the
// item of the next higher set bit, or panics if there is none. Intended
// only for tight, validated loops.
func (a *Array256[T]) MustGet(i uint8) T {
	return a.items[a.rank0(i)]
}

// MustGetFirst returns the value of the first (lowest) populated item
// in the sparse array without checking if the array is empty.
//
// It directly accesses a.items[0], corresponding to the item at the lowest set bit
// in the underlying BitSet256.
//
// Calling MustGetFirst on an empty Array256 will cause a runtime panic (index out of range).
func (a *Array256[T]) MustGetFirst() T {
	return a.items[0]
}

// All returns a pair iterator (`iter.Seq2[uint8, T]`) yielding the sparse index
// (uint8) and the corresponding value (T) for each occupied slot in strictly ascending order.
//
// It enables idiomatic range-over-func loops:
//
//	for idx, val := range a.All() {
//	    // ...
//	}
//
// The iteration safely supports early termination via `break` or `return`.
//
// Structural modifications (InsertAt, DeleteAt) must not be performed while iterating.
func (a *Array256[T]) All() iter.Seq2[uint8, T] {
	return func(yield func(uint8, T) bool) {
		for i, idx := range a.AllEnumerate() {
			if !yield(idx, a.items[i]) {
				return
			}
		}
	}
}

// AllPtr returns a pair iterator yielding the sparse index (uint8) and a mutable pointer
// to the corresponding value (*T) for each occupied slot in strictly ascending order.
//
// Yielding pointers allows callers to directly inspect, mutate, or overwrite
// the array slots in-place during iteration without requiring a separate lookup:
//
//	for idx, valPtr := range a.AllPtr() {
//	    *valPtr = computeNewValue(*valPtr) // overwrite the slot in-place
//	}
//
// The iteration safely supports early termination via `break` or `return`.
//
// Structural modifications (InsertAt, DeleteAt) must not be performed while iterating.
func (a *Array256[T]) AllPtr() iter.Seq2[uint8, *T] {
	return func(yield func(uint8, *T) bool) {
		for i, idx := range a.AllEnumerate() {
			if !yield(idx, &a.items[i]) {
				return
			}
		}
	}
}

// Clone returns a copy of the Array, optionally cloning the values if cloneFn is not nil.
// Cloning a nil receiver returns nil.
func (a *Array256[T]) Clone(cloneFn func(T) T) *Array256[T] {
	if a == nil {
		return nil
	}

	c := &Array256[T]{
		BitSet256: a.BitSet256,
		items:     make([]T, len(a.items)),
		cum:       a.cum,
	}

	// just copy the values
	if cloneFn == nil {
		copy(c.items, a.items)
		return c
	}

	// cloning the values
	for i, val := range a.items {
		c.items[i] = cloneFn(val)
	}

	return c
}

// InsertAt inserts or overwrites the value at sparse index i and reports
// whether the slot already existed.
//
// If the slot exists, its value is overwritten in place, nothing else changes
// and exists=true is returned.
//
// If the slot is new, the bit for i is set, the rank cache is updated and the
// value is inserted into items at its sorted position, shifting the following
// items one slot to the right. exists=false is returned.
func (a *Array256[T]) InsertAt(i uint8, value T) (exists bool) {
	// slot exists, just overwrite value
	if a.Test(i) {
		a.items[a.rank0(i)] = value
		return true
	}

	// new slot: set the bit and update the rank cache first. The words above
	// the word of i are adjusted, so cum[i>>6] and the bits below i in its own
	// word are untouched and rank0(i) is exactly the insertion position.
	a.BitSet256.Set(i)
	a.incrCum(i)

	a.insertItem(a.rank0(i), value)

	return false
}

// DeleteAt removes the value at index i from the sparse array,
// shifting remaining items down in the slice, clearing the bit and
// updating the rank cache.
//
// If the entry exists, it is returned together with true.
// If i is not present, the zero value and false are returned.
func (a *Array256[T]) DeleteAt(i uint8) (value T, exists bool) {
	if !a.Test(i) {
		return value, false
	}

	// the position must be determined while the bit is still set
	// and the rank cache is still unchanged
	value = a.deleteItem(a.rank0(i))

	a.BitSet256.Clear(i)
	a.decrCum(i)

	return value, true
}

// DeleteMany removes the values at all indices in set from the sparse
// array, in one pass: the remaining items are compacted once and the rank
// cache is updated. Indices in set that are not present are ignored.
//
// For many deletions this is O(n) instead of O(n) per deletion with
// DeleteAt, which shifts the items each time.
func (a *Array256[T]) DeleteMany(set *bitset.BitSet256) {
	del := a.And(set)
	if del.IsEmpty() {
		return
	}

	// Walk the set bits of the array in index order, they correspond to
	// the items in order; keep the items whose index is not deleted.
	var zero T
	kept := 0
	pos := 0
	for i, ok := a.FirstSet(); ok; i, ok = a.NextSet(i + 1) {
		if !del.Test(i) {
			a.items[kept] = a.items[pos]
			kept++
		}
		pos++
		if i == 255 {
			break
		}
	}

	// clear the tail, the deleted values must not be kept alive
	for j := kept; j < len(a.items); j++ {
		a.items[j] = zero
	}
	a.items = a.items[:kept]

	// clear the bits and update the rank cache, per deleted index
	a.BitSet256 = a.Xor(&del)
	for i, ok := del.FirstSet(); ok; i, ok = del.NextSet(i + 1) {
		a.decrCum(i)
		if i == 255 {
			break
		}
	}
}

// insertItem inserts a new element at the given index position i in the items slice,
// shifting all following elements one position to the right to make space.
//
// This method must be called with the correct insertion index - that is,
// the rank0 value of the corresponding bit index i in BitSet256.
//
// The slice will be extended by one element. If the capacity allows, this is done
// without reallocation (fast path); otherwise slice growth occurs (slow path).
//
// Example (inserting at rank0 == 2):
//
//	items before: [A B C D]
//	After insertItem(2, X): [A B X C D]
//
// Panics if i is out of range (i < 0 or i > len(items)).
func (a *Array256[T]) insertItem(i int, item T) {
	if len(a.items) < cap(a.items) {
		a.items = a.items[:len(a.items)+1] // fast resize, no alloc
	} else {
		var zero T
		a.items = append(a.items, zero) // append one item, mostly enlarge cap by more than one item
	}

	_ = a.items[i]                   // BCE
	copy(a.items[i+1:], a.items[i:]) // shift one slot right, starting at [i]
	a.items[i] = item                // insert new item at [i]
}

// deleteItem removes the item at index i from the items slice and returns it,
// shifting all subsequent items one position to the left,
// and clearing the final (now duplicate) slot.
//
// This is used to remove items[i] in response to a BitSet256.Clear(i)
// operation, where i is guaranteed to be set and valid.
//
// Example (deleting rank0 == 1):
//
//	items before: [A B C D]
//	After deleteItem(1): [A C D]
//
// The tail item is explicitly cleared (assigned the zero-value of T)
// to avoid holding references (important for GC with pointer types).
//
// Panics if i is out of range (i < 0 or i >= len(items)).
func (a *Array256[T]) deleteItem(i int) (item T) {
	var zero T

	item = a.items[i]
	copy(a.items[i:], a.items[i+1:]) // shift left, overwrite item at [i]

	nl := len(a.items) - 1 // new len

	a.items[nl] = zero     // clear the tail item
	a.items = a.items[:nl] // new len, cap is unchanged

	return item
}
