// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package art

import (
	"net/netip"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
)

// TestRankPermutation: RankOfIdx is a bijection from the indices 1..255 to
// the ranks 0..254, IdxOfRank its inverse.
func TestRankPermutation(t *testing.T) {
	t.Parallel()
	var seen [255]bool
	for i := 1; i <= 255; i++ {
		idx := uint8(i)
		rank := RankOfIdx(idx)
		if rank > 254 || seen[rank] {
			t.Fatalf("RankOfIdx(%d) = %d, out of range or taken twice", idx, rank)
		}
		seen[rank] = true
		if got := IdxOfRank(rank); got != idx {
			t.Fatalf("IdxOfRank(RankOfIdx(%d)) = %d", idx, got)
		}
	}
}

// TestRankCIDROrder: the ranks are the canonical CIDR order of
// golden.CmpPrefix, the order of the tests and of Table.AllSorted. The
// prefixes of the stride are taken as IPv4 prefixes octet/len, consecutive
// ranks must be strictly ascending in that order.
func TestRankCIDROrder(t *testing.T) {
	t.Parallel()
	pfxOf := func(rank uint8) netip.Prefix {
		octet, pfxLen := IdxToPfx(IdxOfRank(rank))
		return netip.PrefixFrom(netip.AddrFrom4([4]byte{octet}), int(pfxLen))
	}
	for rank := range uint8(254) {
		a, b := pfxOf(rank), pfxOf(rank+1)
		if golden.CmpPrefix(a, b) >= 0 {
			t.Fatalf("rank %d: %s is not before %s in CIDR order", rank, a, b)
		}
	}
}

// TestRankExamples: the first ranks, from the documentation.
func TestRankExamples(t *testing.T) {
	t.Parallel()
	for rank, want := range []struct{ octet, pfxLen uint8 }{
		{0, 0}, {0, 1}, {0, 2}, {0, 3}, {0, 4}, {0, 5}, {0, 6}, {0, 7}, // all on 0
		{2, 7},         // 1 is no prefix address, 2 = 0b10 needs 7 bits
		{4, 6}, {4, 7}, // 4 = 0b100
		{6, 7},
		{8, 5}, {8, 6}, {8, 7},
	} {
		if octet, pfxLen := IdxToPfx(IdxOfRank(uint8(rank))); octet != want.octet || pfxLen != want.pfxLen {
			t.Errorf("rank %d: %d/%d, want %d/%d", rank, octet, pfxLen, want.octet, want.pfxLen)
		}
	}
}
