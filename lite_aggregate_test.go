// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/random"
)

// The tests of Lite.AggregatePersist. The reference is golden.Aggregate,
// the brute-force aggregation on the sorted prefixes.

// parseAndCollect parses the prefixes, they must be canonical.
func parseAndCollect(pfxStrings []string) []netip.Prefix {
	pfxs := make([]netip.Prefix, len(pfxStrings))
	for i, value := range pfxStrings {
		pfxs[i] = mpp(value)
	}
	return pfxs
}

// TestLiteAggregate: explicit cases with the expected result, the sizes
// and that a second aggregation changes nothing.
func TestLiteAggregate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input []string
		want  []string
	}{
		{
			name: "empty",
		},
		{
			name:  "duplicate canonical prefix",
			input: []string{"192.0.2.0/24", "192.0.2.0/24"},
			want:  []string{"192.0.2.0/24"},
		},
		{
			name:  "prefix subsumption",
			input: []string{"10.1.2.0/24", "10.1.0.0/16", "10.0.0.0/8"},
			want:  []string{"10.0.0.0/8"},
		},
		{
			name:  "child subsumption",
			input: []string{"192.0.2.1/32", "192.0.2.128/25", "192.0.2.0/24"},
			want:  []string{"192.0.2.0/24"},
		},
		{
			name:  "ipv4 adjacent prefixes",
			input: []string{"192.0.2.0/25", "192.0.2.128/25"},
			want:  []string{"192.0.2.0/24"},
		},
		{
			name: "ipv4 recursive leaf merging",
			input: []string{
				"192.0.2.0/32",
				"192.0.2.1/32",
				"192.0.2.2/32",
				"192.0.2.3/32",
			},
			want: []string{"192.0.2.0/30"},
		},
		{
			name: "Promote each child after recursive aggregation",
			input: []string{
				"10.0.0.0/25",
				"10.0.0.128/25",
				"10.0.1.0/24",
			},
			want: []string{"10.0.0.0/23"},
		},
		{
			name: "ipv4 recursive fringe merging",
			input: []string{
				"8.0.0.0/8",
				"9.0.0.0/8",
				"10.0.0.0/8",
				"11.0.0.0/8",
			},
			want: []string{"8.0.0.0/6"},
		},
		{
			name:  "non siblings remain separate",
			input: []string{"10.0.0.0/8", "12.0.0.0/8"},
			want:  []string{"10.0.0.0/8", "12.0.0.0/8"},
		},
		{
			name:  "different prefix lengths remain separate",
			input: []string{"192.0.2.0/25", "192.0.2.128/26"},
			want:  []string{"192.0.2.0/25", "192.0.2.128/26"},
		},
		{
			name:  "ipv6 adjacent prefixes",
			input: []string{"2001:db8::/65", "2001:db8:0:0:8000::/65"},
			want:  []string{"2001:db8::/64"},
		},
		{
			name: "ipv6 recursive leaf merging",
			input: []string{
				"2001:db8::/128",
				"2001:db8::1/128",
				"2001:db8::2/128",
				"2001:db8::3/128",
			},
			want: []string{"2001:db8::/126"},
		},
		{
			name:  "default routes subsume their family",
			input: []string{"0.0.0.0/0", "10.0.0.0/8", "128.0.0.0/1", "::/0", "2001:db8::/32"},
			want:  []string{"0.0.0.0/0", "::/0"},
		},
		{
			name:  "both address families",
			input: []string{"192.0.2.0/25", "192.0.2.128/25", "2001:db8::/65", "2001:db8:0:0:8000::/65"},
			want:  []string{"192.0.2.0/24", "2001:db8::/64"},
		},

		// more corner cases
		{
			name:  "adjacent leaf siblings ipv4",
			input: []string{"10.0.0.0/24", "10.0.1.0/24"},
			want:  []string{"10.0.0.0/23"},
		},
		{
			name:  "adjacent non-byte-aligned siblings ipv4",
			input: []string{"10.0.0.0/25", "10.0.0.128/25"},
			want:  []string{"10.0.0.0/24"},
		},
		{
			name:  "adjacent siblings ipv6",
			input: []string{"2001:db8::/53", "2001:db8:0:0800::/53"},
			want:  []string{"2001:db8::/52"},
		},
		{
			name:  "zero address fringe pair ipv4",
			input: []string{"0.0.0.0/8", "1.0.0.0/8"},
			want:  []string{"0.0.0.0/7"},
		},
		{
			name:  "zero address fringe pair ipv6",
			input: []string{"::/8", "100::/8"},
			want:  []string{"::/7"},
		},
		{
			name: "covered child with multiple routes",
			input: []string{
				"10.0.0.0/8",
				"10.1.0.0/17",
				"10.1.128.0/17",
				"10.2.0.0/17",
				"10.2.128.0/17",
			},
			want: []string{"10.0.0.0/8"},
		},
		{
			name: "cascading prefix merges",
			input: []string{
				"0.0.0.0/5",
				"8.0.0.0/5",
				"16.0.0.0/5",
				"24.0.0.0/5",
			},
			want: []string{"0.0.0.0/3"},
		},
		{
			name:  "partial sibling set",
			input: []string{"0.0.0.0/8", "1.0.0.0/8", "2.0.0.0/8"},
			want:  []string{"0.0.0.0/7", "2.0.0.0/8"},
		},
		{
			name:  "non-adjacent prefixes remain separate",
			input: []string{"10.0.0.0/24", "10.0.2.0/24"},
			want:  []string{"10.0.0.0/24", "10.0.2.0/24"},
		},
		{
			name:  "single prefix",
			input: []string{"192.0.2.1/32"},
			want:  []string{"192.0.2.1/32"},
		},
		{
			name:  "default route per family",
			input: []string{"0.0.0.0/0", "10.0.0.0/8", "::/0", "2001:db8::/32"},
			want:  []string{"0.0.0.0/0", "::/0"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			table := new(Lite)
			for _, prefix := range parseAndCollect(test.input) {
				table.Insert(prefix)
			}

			table = table.AggregatePersist()

			want := parseAndCollect(test.want)
			got := slices.Collect(table.AllSorted())
			if !slices.Equal(got, want) {
				t.Fatalf("%s: AggregatePersist(), got: %v, want: %v", test.name, got, want)
			}

			want4, want6 := 0, 0
			for _, prefix := range want {
				if prefix.Addr().Is4() {
					want4++
				} else {
					want6++
				}
			}
			if table.Size() != len(want) || table.Size4() != want4 || table.Size6() != want6 {
				t.Fatalf("%s: sizes, got: (%d, %d, %d), want: (%d, %d, %d)",
					test.name, table.Size(), table.Size4(), table.Size6(), len(want), want4, want6)
			}

			first := slices.Collect(table.AllSorted())
			table = table.AggregatePersist()
			second := slices.Collect(table.AllSorted())
			if !slices.Equal(second, first) {
				t.Fatalf("%s: AggregatePersist() is not idempotent: first %v, second %v", test.name, first, second)
			}
		})
	}
}

// TestLiteAggregatePreservesMembership: the addresses at the borders of
// merged prefixes are contained before and after.
func TestLiteAggregatePreservesMembership(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		input  []string
		probes []string
	}{
		{
			name:  "ipv4 boundaries",
			input: []string{"192.0.2.0/25", "192.0.2.128/25"},
			probes: []string{
				"192.0.1.255",
				"192.0.2.0",
				"192.0.2.127",
				"192.0.2.128",
				"192.0.2.255",
				"192.0.3.0",
			},
		},
		{
			name:  "ipv6 boundaries",
			input: []string{"2001:db8::/65", "2001:db8:0:0:8000::/65"},
			probes: []string{
				"2001:db7:ffff:ffff:ffff:ffff:ffff:ffff",
				"2001:db8::",
				"2001:db8:0:0:ffff:ffff:ffff:ffff",
				"2001:db9::",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			before := new(Lite)
			for _, prefix := range parseAndCollect(test.input) {
				before.Insert(prefix)
			}

			after := before.AggregatePersist()

			for _, address := range test.probes {
				ip := netip.MustParseAddr(address)

				beforeContains := before.Contains(ip)
				afterContains := after.Contains(ip)

				if afterContains != beforeContains {
					t.Errorf("Contains(%s) changed from %v to %v", address, beforeContains, afterContains)
				}
			}
		})
	}
}

// TestLiteAggregateShared: AggregatePersist leaves the receiver and the
// tables sharing nodes with it unchanged.
func TestLiteAggregateShared(t *testing.T) {
	t.Parallel()
	lite := new(Lite)
	for _, s := range []string{"10.0.0.0/8", "10.1.0.0/16", "192.168.0.0/25", "192.168.0.128/25"} {
		lite.Insert(mpp(s))
	}
	shared := lite.InsertPersist(mpp("172.16.0.0/12"))
	agg := lite.AggregatePersist()

	if got := slices.Collect(agg.AllSorted()); !slices.Equal(got, []netip.Prefix{mpp("10.0.0.0/8"), mpp("192.168.0.0/24")}) {
		t.Fatalf("AggregatePersist: %v", got)
	}
	if lite.Size() != 4 || shared.Size() != 5 {
		t.Fatalf("AggregatePersist changed the receiver or a table sharing nodes: sizes %d, %d", lite.Size(), shared.Size())
	}
}

// goldenAggregate is the reference: the prefixes of lite aggregated by
// golden.Aggregate, rebuilt as a new Lite.
func goldenAggregate(lite *Lite) *Lite {
	gold := golden.Table[struct{}]{}
	for pfx := range lite.All() {
		gold.Insert(pfx, struct{}{})
	}
	gold.Aggregate()

	want := new(Lite)
	for pfx := range gold.AllKeys() {
		want.Insert(pfx)
	}
	return want
}

// checkAggregate compares lite.AggregatePersist with the reference: the
// same prefixes, the same canonical trie, the sizes per IP version. The
// receiver stays unchanged, and a second aggregation has nothing left to
// do and returns its receiver.
func checkAggregate(t *testing.T, what string, lite *Lite) {
	t.Helper()
	want := goldenAggregate(lite)
	before := lite.tbl.dumpString()

	agg := lite.AggregatePersist()

	if !agg.Equal(want) {
		t.Fatalf("%s: AggregatePersist differs from the reference:\n got %v\nwant %v",
			what, slices.Collect(agg.AllSorted()), slices.Collect(want.AllSorted()))
	}
	if agg.tbl.dumpString() != want.tbl.dumpString() {
		t.Fatalf("%s: AggregatePersist: the structure is not canonical", what)
	}
	if agg.Size4() != want.Size4() || agg.Size6() != want.Size6() {
		t.Fatalf("%s: AggregatePersist: sizes (%d, %d), want (%d, %d)",
			what, agg.Size4(), agg.Size6(), want.Size4(), want.Size6())
	}
	if lite.tbl.dumpString() != before {
		t.Fatalf("%s: AggregatePersist changed the receiver", what)
	}
	if agg.AggregatePersist() != agg {
		t.Fatalf("%s: second AggregatePersist made a new table", what)
	}
}

// TestLiteAggregateRandom: random tables of two kinds against the
// reference.
//
//   - clustered: mostly long prefixes from a tiny alphabet, often with
//     their sibling, so many merges, nested prefixes and jumps
//   - real world: random.RealWorldPrefixes, the length distribution of
//     real routing tables
func TestLiteAggregateRandom(t *testing.T) {
	t.Parallel()
	seeds := 3000
	if testing.Short() {
		seeds = 500
	}

	t.Run("clustered", func(t *testing.T) {
		t.Parallel()
		for seed := range seeds {
			prng := rand.New(rand.NewPCG(uint64(seed), 141))
			lite := new(Lite)
			for range 1 + prng.IntN(60) {
				a := random.ClusterAddr(prng, prng.IntN(2) == 0)
				bits := a.BitLen() - prng.IntN(a.BitLen()/4+1)
				if prng.IntN(10) == 0 {
					bits = prng.IntN(a.BitLen() + 1)
				}
				pfx, _ := a.Prefix(bits)
				lite.Insert(pfx)

				// often the sibling as well: flip the last prefix bit
				if bits > 0 && prng.IntN(2) == 0 {
					addr := pfx.Addr().AsSlice()
					addr[(bits-1)/8] ^= 0x80 >> ((bits - 1) % 8)
					sib, _ := netip.AddrFromSlice(addr)
					lite.Insert(netip.PrefixFrom(sib, bits))
				}
			}
			checkAggregate(t, fmt.Sprintf("seed %d", seed), lite)
		}
	})

	t.Run("real world", func(t *testing.T) {
		t.Parallel()
		n := workLoadN()
		for seed := range 50 {
			prng := rand.New(rand.NewPCG(uint64(n), uint64(seed)))
			lite := new(Lite)
			for _, pfx := range random.RealWorldPrefixes(prng, n) {
				lite.Insert(pfx)
			}
			checkAggregate(t, fmt.Sprintf("seed %d", seed), lite)
		}
	})
}

// TestLiteAggregateTier1: the full Internet routing table.
func TestLiteAggregateTier1(t *testing.T) {
	t.Parallel()
	lite := new(Lite)
	for _, pfx := range tier1.routes4() {
		lite.Insert(pfx)
	}
	for _, pfx := range tier1.routes6() {
		lite.Insert(pfx)
	}
	checkAggregate(t, "tier1", lite)
}
