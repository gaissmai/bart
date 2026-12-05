// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package allot

// The tests don't repeat the allot algorithm of the generator (descend to
// the children 2j and 2j+1), that would only compare the generator with
// itself. They derive every entry from what it means:
//
//   - PfxRoutesLookupTbl[i]: the prefixes /0../7 that the prefix i covers,
//     decoded with art.IdxToPfx
//   - FringeRoutesLookupTbl[i]: the octets in the address range of the
//     prefix i, from art.IdxToRange
//
// Example, idx 13 is the prefix 0b101/3, the addresses 160..191:
//
//	prefixes:  13 = 101/3, 26..27 = 101x/4, ..., 208..223 = 101xxxx/7
//	octets:    160..191
//
// and they check how both tables relate to lpm.LookupTbl, which points in
// the other direction, from a prefix up to the ones that cover it.

import (
	"testing"

	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/lpm"
)

// covers reports whether the prefix with index a covers the prefix with
// index b, both in 1..255: a is not longer than b and both agree in the
// first bits of a.
func covers(a, b uint8) bool {
	octA, lenA := art.IdxToPfx(a)
	octB, lenB := art.IdxToPfx(b)
	if lenA > lenB {
		return false
	}
	// compare the first lenA bits; for lenA == 0 both shifts give 0,
	// the default route covers everything
	return octA>>(8-lenA) == octB>>(8-lenA)
}

func TestAllotIdxZero(t *testing.T) {
	t.Parallel()
	if !PfxRoutesLookupTbl[0].IsEmpty() || !FringeRoutesLookupTbl[0].IsEmpty() {
		t.Fatal("entry 0 must be empty in both tables, 0 is not a valid index")
	}
}

// TestPfxRoutesByCoverage: bit j of entry i is set exactly when the prefix
// i covers the prefix j.
func TestPfxRoutesByCoverage(t *testing.T) {
	t.Parallel()
	for i := 1; i < 256; i++ {
		for j := range 256 {
			want := j > 0 && covers(uint8(i), uint8(j))
			if got := PfxRoutesLookupTbl[i].Test(uint8(j)); got != want {
				o, l := art.IdxToPfx(uint8(i))
				t.Fatalf("PfxRoutesLookupTbl[%d] (prefix %d/%d): bit %d = %v, want %v", i, o, l, j, got, want)
			}
		}
	}
}

// TestFringeRoutesByRange: bit o of entry i is set exactly when the octet o
// lies in the address range of the prefix i.
func TestFringeRoutesByRange(t *testing.T) {
	t.Parallel()
	for i := 1; i < 256; i++ {
		first, last := art.IdxToRange(uint8(i))
		for o := range 256 {
			want := int(first) <= o && o <= int(last)
			if got := FringeRoutesLookupTbl[i].Test(uint8(o)); got != want {
				t.Fatalf("FringeRoutesLookupTbl[%d] (octets %d..%d): bit %d = %v, want %v", i, first, last, o, got, want)
			}
		}
	}
}

// TestPfxRoutesTransposed: PfxRoutesLookupTbl is lpm.LookupTbl transposed.
// "i covers j" read from j upwards is lpm.LookupTbl[j], read from i
// downwards it is PfxRoutesLookupTbl[i].
func TestPfxRoutesTransposed(t *testing.T) {
	t.Parallel()
	for i := range 256 {
		for j := range 256 {
			down := PfxRoutesLookupTbl[i].Test(uint8(j))
			up := lpm.LookupTbl[j].Test(uint8(i))
			if down != up {
				t.Fatalf("PfxRoutesLookupTbl[%d] bit %d = %v, lpm.LookupTbl[%d] bit %d = %v", i, j, down, j, i, up)
			}
		}
	}
}

// TestFringeRoutesTransposed: the octet o is in the range of i exactly when
// i is an ancestor of the /8 index 256+o, i.e. i is in the lpm entry of its
// /7 parent art.OctetToIdx(o).
func TestFringeRoutesTransposed(t *testing.T) {
	t.Parallel()
	for i := range 256 {
		for o := range 256 {
			down := FringeRoutesLookupTbl[i].Test(uint8(o))
			up := lpm.LookupTbl[art.OctetToIdx(uint8(o))].Test(uint8(i))
			if down != up {
				t.Fatalf("FringeRoutesLookupTbl[%d] bit %d = %v, lpm.LookupTbl[OctetToIdx(%d)] bit %d = %v", i, o, down, o, i, up)
			}
		}
	}
}
