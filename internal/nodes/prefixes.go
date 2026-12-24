// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"github.com/gaissmai/bart/internal/allot"
	"github.com/gaissmai/bart/internal/bitset"
	"github.com/gaissmai/bart/internal/sparse"
)

// Prefixes is the prefix table of a node: the sparse array of the ART
// indices with their values, and covered, the octets of the stride that a
// stored prefix covers.
//
// covered answers in a lookup with one bit test whether this node holds a
// match for the octet, instead of an AND with lpm.LookupTbl. It only
// depends on the prefixes of this node, so it changes only together with
// them, in the same copy of the node: no child is touched, skips and
// leaves stay valid in every slot.
//
// The write methods of the sparse array are overridden to keep covered up
// to date, every change of the prefixes goes through them. Invariant
// checked by CheckInvariants: covered is the union of
// allot.FringeRoutesLookupTbl over the stored indices.
type Prefixes[T any] struct {
	sparse.Array256[T]
	covered bitset.BitSet256
}

// Covers reports whether a stored prefix covers the octet.
func (p *Prefixes[T]) Covers(octet uint8) bool {
	return p.covered.Test(octet)
}

// InsertAt inserts or overwrites the value at index i, see
// sparse.Array256.InsertAt. The octets of i are covered from now on.
func (p *Prefixes[T]) InsertAt(i uint8, value T) (exists bool) {
	p.covered = p.covered.Or(&allot.FringeRoutesLookupTbl[i])
	return p.Array256.InsertAt(i, value)
}

// DeleteAt deletes the value at index i, see sparse.Array256.DeleteAt.
// covered is computed again from the remaining prefixes: other prefixes
// may cover some of the octets of i too.
func (p *Prefixes[T]) DeleteAt(i uint8) (value T, exists bool) {
	value, exists = p.Array256.DeleteAt(i)
	if exists {
		p.recover()
	}
	return value, exists
}

// DeleteMany deletes the indices in set, see sparse.Array256.DeleteMany.
func (p *Prefixes[T]) DeleteMany(set *bitset.BitSet256) {
	p.Array256.DeleteMany(set)
	p.recover()
}

// Clone returns a copy of p, see sparse.Array256.Clone. It returns a value,
// not a pointer: too large to be inlined, it would allocate the copy on the
// heap, only to be copied into the new node.
func (p *Prefixes[T]) Clone(cloneFn func(T) T) Prefixes[T] {
	return Prefixes[T]{Array256: *p.Array256.Clone(cloneFn), covered: p.covered}
}

// recover computes covered from the stored indices.
func (p *Prefixes[T]) recover() {
	p.covered = coveredOf(&p.BitSet256)
}

// coveredOf returns the octets covered by the indices in pfxs.
func coveredOf(pfxs *bitset.BitSet256) (c bitset.BitSet256) {
	for idx := range pfxs.All() {
		c = c.Or(&allot.FringeRoutesLookupTbl[idx])
	}
	return c
}
