// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"iter"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/random"
)

// The tests of Lite.AggregatePersist.

// helper
func parseAndCollect(pfxStrings []string) []netip.Prefix {
	pfxs := make([]netip.Prefix, len(pfxStrings))
	for i, value := range pfxStrings {
		pfxs[i] = mpp(value)
	}
	return pfxs
}

func TestLiteAggregate(t *testing.T) {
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

func TestLiteAggregatePreservesMembership(t *testing.T) {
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

func TestTableAggregateCompare(t *testing.T) {
	t.Parallel()
	n := workLoadN()

	for i := range 50 {
		t.Run("subtest", func(t *testing.T) {
			t.Parallel()

			prng := rand.New(rand.NewPCG(uint64(n), uint64(i)))
			pfxs := random.RealWorldPrefixes(prng, n)

			gold := new(golden.Table[any])
			lite := new(Lite)

			for _, pfx := range pfxs {
				gold.Insert(pfx, nil)
				lite.Insert(pfx)
			}

			gold.Aggregate()
			lite = lite.AggregatePersist()

			goldSorted := gold.FlatSorted().SortKeys()
			liteSorted := slices.Collect(lite.AllSorted())

			if !slices.Equal(goldSorted, liteSorted) {
				t.Fatal("AggregatePersist(): tables are different!")
			}
		})
	}
}

func TestTableAggregateStructuralCompare(t *testing.T) {
	t.Parallel()
	n := workLoadN()

	for i := range 50 {
		t.Run("subtest", func(t *testing.T) {
			t.Parallel()

			prng := rand.New(rand.NewPCG(uint64(n), uint64(i)))
			pfxs := random.RealWorldPrefixes(prng, n)

			gold := new(golden.Table[any])
			lt1 := new(Lite)
			lt2 := new(Lite)

			for _, pfx := range pfxs {
				gold.Insert(pfx, nil)
				lt1.Insert(pfx)
			}

			gold.Aggregate()
			lt1 = lt1.AggregatePersist()

			// build lt2 with aggregated prefixes
			for pfx := range gold.All() {
				lt2.Insert(pfx)
			}

			lt1Sorted := slices.Collect(lt1.AllSorted())
			lt2Sorted := slices.Collect(lt2.AllSorted())

			if !slices.Equal(lt1Sorted, lt2Sorted) {
				t.Fatal("AggregatePersist(): the tables have different prefixes!")
			}

			// the structure is canonical: equal prefixes, equal tries
			if !lt1.Equal(lt2) || lt1.tbl.dumpString() != lt2.tbl.dumpString() {
				t.Fatal("AggregatePersist(): the tables have mismatched internal structures!")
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

// aggregateReference is the reference for Lite.AggregatePersist: the aggregated
// prefixes of tbl, computed on its prefixes in CIDR order, rebuilt as new
// Lite table.
func aggregateReference(lite *Lite) *Lite {
	ref := new(Lite)
	for _, seq := range []iter.Seq2[netip.Prefix, struct{}]{lite.tbl.AllSorted4(), lite.tbl.AllSorted6()} {
		for _, pfx := range aggregateSorted(seq, lite.Size()) {
			ref.Insert(pfx)
		}
	}
	return ref
}

// aggregateSorted returns the aggregated prefixes of seq, which must be in
// canonical CIDR order, see Lite.AggregatePersist. size is the number of prefixes
// in seq, the result is often much smaller.
//
// One pass with a stack of disjoint prefixes in CIDR order:
//
//   - In CIDR order a supernet comes before its subnets, and everything
//     between them is inside the supernet as well. So a prefix covered by
//     any kept prefix is covered by the top of the stack: skip it.
//   - Otherwise push it. While the two top prefixes are siblings, replace
//     them by their parent; the parent may again be the sibling of the
//     prefix below.
func aggregateSorted(seq iter.Seq2[netip.Prefix, struct{}], size int) []netip.Prefix {
	// Not the full size: real tables aggregate to a fraction, a full sized
	// buffer would cost more to allocate and clear than growing.
	stack := make([]netip.Prefix, 0, min(size, 4096))
	for pfx := range seq {
		if n := len(stack); n > 0 {
			top := stack[n-1]
			if top.Bits() <= pfx.Bits() && top.Contains(pfx.Addr()) {
				continue // covered
			}
		}

		stack = append(stack, pfx)
		for n := len(stack); n >= 2; n = len(stack) {
			parent, ok := siblingsParent(stack[n-2], stack[n-1])
			if !ok {
				break
			}
			stack[n-2] = parent
			stack = stack[:n-1]
		}
	}
	return stack
}

// siblingsParent returns the parent of a and b if they are the two halves
// of it: same length > 0, same parent, different prefixes.
func siblingsParent(a, b netip.Prefix) (netip.Prefix, bool) {
	bits := a.Bits()
	if bits == 0 || bits != b.Bits() || a == b {
		return netip.Prefix{}, false
	}
	// equal length and different: siblings if b lies in the parent of a
	parent, _ := a.Addr().Prefix(bits - 1)
	return parent, parent.Contains(b.Addr())
}

// TestLiteAggregateAgainstReference: the structural Aggregate against the
// reference on the sorted prefixes, for clustered tables with many jumps,
// nested prefixes and sibling pairs: same prefixes, same canonical trie,
// correct size, shared tables unchanged.
func TestLiteAggregateAgainstReference(t *testing.T) {
	t.Parallel()
	seeds := 3000
	if testing.Short() {
		seeds = 500
	}
	for seed := range seeds {
		prng := rand.New(rand.NewPCG(uint64(seed), 141))
		lite := new(Lite)
		n := 1 + prng.IntN(60)
		for range n {
			// mostly long prefixes from a tiny alphabet: many siblings
			a := clusterAddr(prng, prng.IntN(2) == 0)
			bits := a.BitLen() - prng.IntN(a.BitLen()/4+1)
			if prng.IntN(10) == 0 {
				bits = prng.IntN(a.BitLen() + 1)
			}
			pfx, _ := a.Prefix(bits)
			lite.Insert(pfx)
			// often add the sibling as well
			if bits > 0 && prng.IntN(2) == 0 {
				sib, _ := a.Prefix(bits)
				addr := sib.Addr().AsSlice()
				addr[(bits-1)/8] ^= 0x80 >> ((bits - 1) % 8)
				s, _ := netip.AddrFromSlice(addr)
				lite.Insert(netip.PrefixFrom(s, bits))
			}
		}

		want := aggregateReference(lite)
		liteDump := lite.tbl.dumpString()

		agg := lite.AggregatePersist()

		if !agg.Equal(want) {
			t.Fatalf("seed %d: AggregatePersist differs from the reference:\n got %v\nwant %v",
				seed, slices.Collect(agg.AllSorted()), slices.Collect(want.AllSorted()))
		}
		if agg.tbl.dumpString() != want.tbl.dumpString() {
			t.Fatalf("seed %d: AggregatePersist: structure not canonical", seed)
		}
		if agg.Size() != want.Size() || agg.Size4() != want.Size4() {
			t.Fatalf("seed %d: AggregatePersist: size %d, want %d", seed, agg.Size(), want.Size())
		}
		if lite.tbl.dumpString() != liteDump {
			t.Fatalf("seed %d: AggregatePersist changed the receiver", seed)
		}

		// idempotent: nothing left to aggregate returns the receiver
		if agg.AggregatePersist() != agg {
			t.Fatalf("seed %d: second AggregatePersist made a new table", seed)
		}
	}
}

func TestLiteAggregateTier1(t *testing.T) {
	t.Parallel()
	lite := new(Lite)
	for _, pfx := range append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...) {
		lite.Insert(pfx)
	}
	want := aggregateReference(lite)
	agg := lite.AggregatePersist()
	if !agg.Equal(want) || agg.Size() != want.Size() {
		t.Fatalf("AggregatePersist on tier1: %d prefixes, reference %d", agg.Size(), want.Size())
	}
}
