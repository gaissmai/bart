// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package lpm

// The tests don't repeat the algorithm of the generator (walk up with
// idx >>= 1), that would only compare the generator with itself. They
// derive every entry from what it means: the prefixes behind the indices,
// decoded with art.IdxToPfx, and which of them cover which.
//
// Example, the entry for idx 13:
//
//	idx 13 is the prefix 0b101/3 (octet 160, the addresses 160..191)
//
//	 1  =   /0   covers 101/3  -> bit  1 set
//	 3  =  1/1   covers 101/3  -> bit  3 set
//	 6  = 10/2   covers 101/3  -> bit  6 set
//	13  = 101/3  covers itself -> bit 13 set
//	 7  = 11/2   does not      -> bit  7 clear
//	26  = 1010/4 more specific -> bit 26 clear
//
// That is exactly the generated entry [1←3←6←13].

import (
	"math/rand/v2"
	"testing"

	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/bitset"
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

func TestLookupTblIdxZero(t *testing.T) {
	t.Parallel()
	if !LookupTbl[0].IsEmpty() {
		t.Fatalf("LookupTbl[0] = %v, want empty, 0 is not a valid index", LookupTbl[0].Bits())
	}
}

// TestLookupTblByCoverage: bit j of entry i is set exactly when the prefix
// j covers the prefix i.
func TestLookupTblByCoverage(t *testing.T) {
	t.Parallel()
	for i := 1; i < 256; i++ {
		for j := range 256 {
			want := j > 0 && covers(uint8(j), uint8(i))
			if got := LookupTbl[i].Test(uint8(j)); got != want {
				o, l := art.IdxToPfx(uint8(i))
				t.Fatalf("LookupTbl[%d] (prefix %d/%d): bit %d = %v, want %v", i, o, l, j, got, want)
			}
		}
	}
}

// randomPrefixSet returns a random set of stored prefixes, the prefix table
// of a node, with about the given density in percent.
func randomPrefixSet(prng *rand.Rand, density int) (set bitset.BitSet256) {
	for idx := 1; idx < 256; idx++ {
		if prng.IntN(100) < density {
			set.Set(uint8(idx))
		}
	}
	return set
}

// longestCovering returns the longest prefix in set that covers the prefix
// idx, by checking every stored prefix: the brute force answer.
func longestCovering(set *bitset.BitSet256, idx uint8) (lpm uint8, ok bool) {
	bestLen := -1
	for _, j := range set.Bits() {
		if _, l := art.IdxToPfx(j); covers(j, idx) && int(l) > bestLen {
			lpm, bestLen, ok = j, int(l), true
		}
	}
	return lpm, ok
}

// TestLookupTblLongestMatch checks the usage in the package doc: the
// highest bit of set AND LookupTbl[idx] is the longest stored prefix that
// covers idx, because an ancestor always has a smaller index.
func TestLookupTblLongestMatch(t *testing.T) {
	t.Parallel()
	prng := rand.New(rand.NewPCG(42, 42))
	for _, density := range []int{1, 5, 20, 50, 90} {
		for range 200 {
			set := randomPrefixSet(prng, density)
			for idx := 1; idx < 256; idx++ {
				want, wantOK := longestCovering(&set, uint8(idx))
				got, gotOK := set.AndTop(&LookupTbl[idx])
				if got != want || gotOK != wantOK {
					t.Fatalf("set %v, idx %d: AndTop = (%d, %v), want (%d, %v)",
						set.Bits(), idx, got, gotOK, want, wantOK)
				}
			}
		}
	}
}

// TestLookupTblOctet checks the lookup of an address octet: the stored
// prefixes of a node are /0../7, LookupTbl[art.OctetToIdx(octet)] must find
// the longest of them that contains the octet. art.OctetToIdx returns the
// /7 parent of the octet, so the /8 level itself is never needed.
func TestLookupTblOctet(t *testing.T) {
	t.Parallel()
	prng := rand.New(rand.NewPCG(7, 7))
	for _, density := range []int{1, 5, 20, 50} {
		for range 200 {
			set := randomPrefixSet(prng, density)
			for octet := range 256 {
				// brute force: the longest stored prefix whose range holds octet
				var want uint8
				wantOK, bestLen := false, -1
				for _, j := range set.Bits() {
					first, last := art.IdxToRange(j)
					if _, l := art.IdxToPfx(j); int(first) <= octet && octet <= int(last) && int(l) > bestLen {
						want, wantOK, bestLen = j, true, int(l)
					}
				}

				got, gotOK := set.AndTop(&LookupTbl[art.OctetToIdx(uint8(octet))])
				if got != want || gotOK != wantOK {
					t.Fatalf("set %v, octet %d: AndTop = (%d, %v), want (%d, %v)",
						set.Bits(), octet, got, gotOK, want, wantOK)
				}
			}
		}
	}
}
