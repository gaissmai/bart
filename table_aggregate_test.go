// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/random"
)

// The tests of Table.AggregatePersist, with values. The reference is
// golden.AggregateValues, the brute-force aggregation on the map.

// goldenAggregateValues is the reference: tbl aggregated by
// golden.AggregateValues, rebuilt as a new Table.
func goldenAggregateValues(tbl *Table[int]) *Table[int] {
	gold := golden.Table[int]{}
	for pfx, val := range tbl.All() {
		gold.Insert(pfx, val)
	}
	gold.AggregateValues()

	want := new(Table[int])
	for pfx, val := range gold.All() {
		want.Insert(pfx, val)
	}
	return want
}

// checkAggregateValues compares tbl.AggregatePersist with the reference:
// the same prefixes and values, the same canonical trie, the sizes. Every
// probe address has the same lookup before and after. The receiver stays
// unchanged, a second aggregation returns its receiver.
func checkAggregateValues(t *testing.T, what string, tbl *Table[int], probes []netip.Addr) {
	t.Helper()
	want := goldenAggregateValues(tbl)
	snap := snapshotOf(tbl)

	agg := tbl.AggregatePersist()

	if !agg.Equal(want) {
		t.Fatalf("%s: AggregatePersist differs from the reference:\n got %v\nwant %v",
			what, agg.String(), want.String())
	}
	if agg.dumpString() != want.dumpString() {
		t.Fatalf("%s: AggregatePersist: the structure is not canonical", what)
	}
	if agg.Size4() != want.Size4() || agg.Size6() != want.Size6() {
		t.Fatalf("%s: AggregatePersist: sizes (%d, %d), want (%d, %d)",
			what, agg.Size4(), agg.Size6(), want.Size4(), want.Size6())
	}
	for _, a := range probes {
		v1, ok1 := tbl.Lookup(a)
		v2, ok2 := agg.Lookup(a)
		if v1 != v2 || ok1 != ok2 {
			t.Fatalf("%s: Lookup(%v) changed from %d,%v to %d,%v", what, a, v1, ok1, v2, ok2)
		}
	}
	snap.check(t, what+": the receiver", tbl)
	if agg.AggregatePersist() != agg {
		t.Fatalf("%s: second AggregatePersist made a new table", what)
	}
}

// probeAddrs returns addresses that test the borders: the first and the
// last address of every prefix and their neighbors outside, plus random
// addresses.
func probeAddrs(prng *rand.Rand, tbl *Table[int], nRandom int) []netip.Addr {
	var probes []netip.Addr
	for pfx := range tbl.All() {
		first := pfx.Masked().Addr()
		last := lastAddr(pfx)
		probes = append(probes, first, last)
		if p := first.Prev(); p.IsValid() {
			probes = append(probes, p)
		}
		if n := last.Next(); n.IsValid() {
			probes = append(probes, n)
		}
	}
	for range nRandom {
		probes = append(probes, random.IP(prng))
	}
	return probes
}

// lastAddr returns the last address of pfx.
func lastAddr(pfx netip.Prefix) netip.Addr {
	a := pfx.Masked().Addr().AsSlice()
	for i := pfx.Bits(); i < len(a)*8; i++ {
		a[i/8] |= 0x80 >> (i % 8)
	}
	addr, _ := netip.AddrFromSlice(a)
	return addr
}

// TestTableAggregate: explicit cases with values.
func TestTableAggregate(t *testing.T) {
	t.Parallel()
	type pv struct {
		pfx string
		val int
	}
	tests := []struct {
		name  string
		input []pv
		want  []pv
	}{
		{name: "empty"},
		{
			name:  "covered, same value",
			input: []pv{{"10.0.0.0/8", 1}, {"10.1.0.0/16", 1}, {"10.1.2.0/24", 1}},
			want:  []pv{{"10.0.0.0/8", 1}},
		},
		{
			name:  "covered, other value",
			input: []pv{{"10.0.0.0/8", 1}, {"10.1.0.0/16", 2}},
			want:  []pv{{"10.0.0.0/8", 1}, {"10.1.0.0/16", 2}},
		},
		{
			name:  "the nearest cover decides",
			input: []pv{{"10.0.0.0/8", 1}, {"10.1.0.0/16", 2}, {"10.1.2.0/24", 1}},
			want:  []pv{{"10.0.0.0/8", 1}, {"10.1.0.0/16", 2}, {"10.1.2.0/24", 1}},
		},
		{
			name:  "siblings, same value",
			input: []pv{{"192.168.0.0/25", 7}, {"192.168.0.128/25", 7}},
			want:  []pv{{"192.168.0.0/24", 7}},
		},
		{
			name:  "siblings, other value",
			input: []pv{{"192.168.0.0/25", 7}, {"192.168.0.128/25", 8}},
			want:  []pv{{"192.168.0.0/25", 7}, {"192.168.0.128/25", 8}},
		},
		{
			name:  "siblings overwrite a shadowed parent",
			input: []pv{{"192.168.0.0/24", 1}, {"192.168.0.0/25", 7}, {"192.168.0.128/25", 7}},
			want:  []pv{{"192.168.0.0/24", 7}},
		},
		{
			name:  "merged prefix covered by the same value",
			input: []pv{{"10.0.0.0/8", 3}, {"10.1.0.0/24", 3}, {"10.1.1.0/24", 3}},
			want:  []pv{{"10.0.0.0/8", 3}},
		},
		{
			name: "a new parent merges before the shorter siblings",
			input: []pv{
				{"0.0.0.0/1", 1}, {"128.0.0.0/1", 1},
				{"0.0.0.0/3", 2}, {"32.0.0.0/3", 2}, {"64.0.0.0/3", 2}, {"96.0.0.0/3", 2},
			},
			want: []pv{{"0.0.0.0/1", 2}, {"128.0.0.0/1", 1}},
		},
		{
			name:  "fringe pair, same value",
			input: []pv{{"10.1.4.0/24", 5}, {"10.1.5.0/24", 5}},
			want:  []pv{{"10.1.4.0/23", 5}},
		},
		{
			name:  "fringe pair, other value",
			input: []pv{{"10.1.4.0/24", 5}, {"10.1.5.0/24", 6}},
			want:  []pv{{"10.1.4.0/24", 5}, {"10.1.5.0/24", 6}},
		},
		{
			name:  "a whole subtree with the cover's value",
			input: []pv{{"10.0.0.0/8", 1}, {"10.1.0.0/16", 1}, {"10.1.2.0/24", 1}, {"10.1.2.128/25", 1}},
			want:  []pv{{"10.0.0.0/8", 1}},
		},
		{
			name:  "ipv6 across a jump",
			input: []pv{{"2001:db8::/32", 9}, {"2001:db8:1:2:3::/80", 9}, {"2001:db8:1:2:4::/80", 4}},
			want:  []pv{{"2001:db8::/32", 9}, {"2001:db8:1:2:4::/80", 4}},
		},
		{
			name:  "cascading merges",
			input: []pv{{"0.0.0.0/8", 1}, {"1.0.0.0/8", 1}, {"2.0.0.0/8", 1}, {"3.0.0.0/8", 1}},
			want:  []pv{{"0.0.0.0/6", 1}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			tbl := new(Table[int])
			for _, x := range test.input {
				tbl.Insert(mpp(x.pfx), x.val)
			}
			want := new(Table[int])
			for _, x := range test.want {
				want.Insert(mpp(x.pfx), x.val)
			}

			agg := tbl.AggregatePersist()
			if !agg.Equal(want) {
				t.Fatalf("got\n%vwant\n%v", agg.String(), want.String())
			}
			if agg.dumpString() != want.dumpString() {
				t.Fatalf("the structure is not canonical")
			}
			prng := rand.New(rand.NewPCG(1, 2))
			checkAggregateValues(t, test.name, tbl, probeAddrs(prng, tbl, 100))
		})
	}
}

// TestTableAggregateRandom compares with the reference on random tables
// with few distinct values, clustered so that many prefixes nest and many
// siblings meet.
func TestTableAggregateRandom(t *testing.T) {
	t.Parallel()
	seeds := 3000
	if testing.Short() {
		seeds = 500
	}
	for seed := range seeds {
		prng := rand.New(rand.NewPCG(uint64(seed), 142))
		nvals := 1 + prng.IntN(3)
		tbl := new(Table[int])
		for range 1 + prng.IntN(60) {
			a := random.ClusterAddr(prng, prng.IntN(2) == 0)
			bits := a.BitLen() - prng.IntN(a.BitLen()/4+1)
			if prng.IntN(10) == 0 {
				bits = prng.IntN(a.BitLen() + 1)
			}
			pfx, _ := a.Prefix(bits)
			tbl.Insert(pfx, prng.IntN(nvals))

			// often the sibling as well, mostly with the same value
			if bits > 0 && prng.IntN(2) == 0 {
				addr := pfx.Addr().AsSlice()
				addr[(bits-1)/8] ^= 0x80 >> ((bits - 1) % 8)
				sib, _ := netip.AddrFromSlice(addr)
				tbl.Insert(netip.PrefixFrom(sib, bits), prng.IntN(nvals))
			}
		}
		checkAggregateValues(t, fmt.Sprintf("seed %d", seed), tbl, probeAddrs(prng, tbl, 200))
	}
}

// TestTableAggregateLikeLite: with one value for all prefixes the result
// has the prefixes of Lite.AggregatePersist.
func TestTableAggregateLikeLite(t *testing.T) {
	t.Parallel()
	for seed := range 200 {
		prng := rand.New(rand.NewPCG(uint64(seed), 143))
		tbl, lite := new(Table[int]), new(Lite)
		for _, pfx := range random.RealWorldPrefixes(prng, 500) {
			tbl.Insert(pfx, 42)
			lite.Insert(pfx)
		}
		agg, aggLite := tbl.AggregatePersist(), lite.AggregatePersist()
		if agg.Size() != aggLite.Size() {
			t.Fatalf("seed %d: size %d, Lite %d", seed, agg.Size(), aggLite.Size())
		}
		for pfx := range aggLite.All() {
			if v, ok := agg.Get(pfx); !ok || v != 42 {
				t.Fatalf("seed %d: %v missing", seed, pfx)
			}
		}
	}
}

// TestTableAggregateTier1: the full Internet routing table, with next hops
// by the first octet of the prefix, so that neighbors often share one. The
// reference is too slow for this size: every probe address and the first
// and last address of every original prefix keep their lookup, the
// receiver stays unchanged, a second aggregation returns its receiver.
func TestTableAggregateTier1(t *testing.T) {
	if testing.Short() {
		t.Skip("the full table is slow")
	}
	t.Parallel()
	tbl := new(Table[int])
	for _, pfx := range tier1.routes4() {
		tbl.Insert(pfx, int(pfx.Addr().As4()[0])%13)
	}
	for _, pfx := range tier1.routes6() {
		tbl.Insert(pfx, int(pfx.Addr().As16()[2])%13)
	}
	prng := rand.New(rand.NewPCG(7, 7))
	probes := make([]netip.Addr, 0, 200_000)
	for range 200_000 {
		probes = append(probes, random.IP(prng))
	}
	for pfx := range tbl.All() {
		probes = append(probes, pfx.Masked().Addr(), lastAddr(pfx))
	}
	snap := snapshotOf(tbl)

	agg := tbl.AggregatePersist()

	if agg.Size() >= tbl.Size() {
		t.Fatalf("tier1: size %d, not less than %d", agg.Size(), tbl.Size())
	}
	for _, a := range probes {
		v1, ok1 := tbl.Lookup(a)
		v2, ok2 := agg.Lookup(a)
		if v1 != v2 || ok1 != ok2 {
			t.Fatalf("tier1: Lookup(%v) changed from %d,%v to %d,%v", a, v1, ok1, v2, ok2)
		}
	}
	snap.check(t, "tier1: the receiver", tbl)
	if agg.AggregatePersist() != agg {
		t.Fatalf("tier1: second AggregatePersist made a new table")
	}
}
