// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"maps"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/oracle"
	"github.com/gaissmai/bart/internal/tests/random"
)

// The read operations of the node, tested here on random clustered tries
// with many jumps, against the oracle and golden in internal/tests. The
// bart package tests them again through Table and Lite, with real routes.

// pv is a prefix with its value.
type pv = oracle.PV

// randTrie returns a trie of n random clustered prefixes and its model.
func randTrie(r *rand.Rand, is4 bool, n int) (*Node[int], model) {
	root := new(Node[int])
	m := model{}
	for i := range n {
		p := random.ClusterPrefix(r, is4)
		root.Insert(p, i)
		m[p] = i
	}
	return root, m
}

func collectPV(seq func(func(netip.Prefix, int) bool)) []pv {
	var out []pv
	for p, v := range seq {
		out = append(out, pv{Pfx: p, Val: v})
	}
	return out
}

// TestReadAll: Walk yields every prefix once, AllSorted in canonical order.
func TestReadAll(t *testing.T) {
	t.Parallel()
	for seed := range uint64(20) {
		r := rand.New(rand.NewPCG(seed, 51))
		is4 := seed%2 == 0
		root, m := randTrie(r, is4, 300)
		want := oracle.New(m).All()

		if got := collectPV(root.AllSorted(is4)); !slices.Equal(got, want) {
			t.Fatalf("seed %d: AllSorted differs from the model", seed)
		}
		var got []pv
		if !root.Walk(is4, func(p netip.Prefix, v int) bool { got = append(got, pv{Pfx: p, Val: v}); return true }) {
			t.Fatalf("seed %d: Walk returned false, yield never stopped it", seed)
		}
		slices.SortFunc(got, func(a, b pv) int { return golden.CmpPrefix(a.Pfx, b.Pfx) })
		if !slices.Equal(got, want) {
			t.Fatalf("seed %d: Walk differs from the model", seed)
		}

		// early stop: Walk stops at once and reports it
		calls := 0
		if root.Walk(is4, func(netip.Prefix, int) bool { calls++; return false }) || calls != 1 {
			t.Fatalf("seed %d: Walk after a stop: %d calls, want 1 and false", seed, calls)
		}
		for range root.AllSorted(is4) {
			break
		}
	}

	var empty *Node[int]
	if !empty.Walk(true, func(netip.Prefix, int) bool { t.Fatal("nil root: Walk yields"); return true }) {
		t.Fatal("nil root: Walk returned false")
	}
}

// TestReadSupernetsSubnetsOverlapsPrefix: the prefix queries against the
// model, for random queries and every length of the stored prefixes.
func TestReadSupernetsSubnetsOverlapsPrefix(t *testing.T) {
	t.Parallel()
	for seed := range uint64(20) {
		r := rand.New(rand.NewPCG(seed, 52))
		is4 := seed%2 == 0
		root, m := randTrie(r, is4, 150)
		o := oracle.New(m)

		check := func(q netip.Prefix) {
			t.Helper()
			wantSuper, wantSub, wantOverlap := o.Supernets(q), o.Subnets(q), o.OverlapsPrefix(q)

			var gotSuper, gotSub []pv
			root.Supernets(q, func(p netip.Prefix, v int) bool { gotSuper = append(gotSuper, pv{Pfx: p, Val: v}); return true })
			root.Subnets(q, func(p netip.Prefix, v int) bool { gotSub = append(gotSub, pv{Pfx: p, Val: v}); return true })

			if !slices.Equal(gotSuper, wantSuper) {
				t.Fatalf("seed %d: Supernets(%v):\n got %v\nwant %v", seed, q, gotSuper, wantSuper)
			}
			if !slices.Equal(gotSub, wantSub) {
				t.Fatalf("seed %d: Subnets(%v):\n got %v\nwant %v", seed, q, gotSub, wantSub)
			}
			if got := root.OverlapsPrefix(q); got != wantOverlap {
				t.Fatalf("seed %d: OverlapsPrefix(%v) = %v, want %v", seed, q, got, wantOverlap)
			}
		}

		for range 300 {
			check(random.ClusterPrefix(r, is4))
		}
		// every length of a few stored prefixes, the first in CIDR order
		sorted := o.All()
		for _, e := range sorted[:min(3, len(sorted))] {
			for bits := range e.Pfx.Addr().BitLen() + 1 {
				q, _ := e.Pfx.Addr().Prefix(bits)
				check(q)
			}
		}

		// early break of the iterators: queries with a guaranteed hit, so
		// that each must call back exactly once and then stop. A stored
		// prefix is its own supernet; every prefix is a subnet of /0.
		stored := sorted[0].Pfx
		nSuper, nSub := 0, 0
		root.Supernets(stored, func(netip.Prefix, int) bool { nSuper++; return false })
		root.Subnets(netip.PrefixFrom(stored.Addr(), 0).Masked(), func(netip.Prefix, int) bool { nSub++; return false })
		if nSuper != 1 || nSub != 1 {
			t.Fatalf("seed %d: early break: Supernets called back %d times, Subnets %d times, want 1 each", seed, nSuper, nSub)
		}
	}

	var empty *Node[int]
	empty.Supernets(mpp("10.0.0.0/8"), func(netip.Prefix, int) bool { t.Fatal("nil root yields"); return false })
	empty.Subnets(mpp("10.0.0.0/8"), func(netip.Prefix, int) bool { t.Fatal("nil root yields"); return false })
	if empty.OverlapsPrefix(mpp("0.0.0.0/0")) {
		t.Fatal("nil root overlaps")
	}
}

// TestReadOverlaps: small tries against each other, so that both answers
// are frequent; symmetric.
func TestReadOverlaps(t *testing.T) {
	t.Parallel()
	hits := 0
	const rounds = 2000
	for seed := range uint64(rounds) {
		r := rand.New(rand.NewPCG(seed, 53))
		is4 := seed%2 == 0
		a, ma := randTrie(r, is4, 1+r.IntN(6))
		b, mb := randTrie(r, is4, 1+r.IntN(6))

		want := ma.Overlaps(mb)
		if want {
			hits++
		}
		if got := a.Overlaps(b, is4); got != want {
			t.Fatalf("seed %d: Overlaps = %v, want %v\na: %v\nb: %v", seed, got, want, slices.SortedFunc(maps.Keys(ma), golden.CmpPrefix), slices.SortedFunc(maps.Keys(mb), golden.CmpPrefix))
		}
		if got := b.Overlaps(a, is4); got != want {
			t.Fatalf("seed %d: Overlaps not symmetric", seed)
		}
	}
	if hits < rounds/10 || hits > rounds*9/10 {
		t.Errorf("unbalanced test data: %d of %d overlap", hits, rounds)
	}

	var empty *Node[int]
	full, _ := randTrie(rand.New(rand.NewPCG(1, 1)), true, 10)
	if empty.Overlaps(full, true) || full.Overlaps(empty, true) {
		t.Fatal("nil root overlaps")
	}
}

// TestReadEqual: equal content in any insert order is equal, a changed
// value or prefix is not; shared nodes are equal.
func TestReadEqual(t *testing.T) {
	t.Parallel()
	for seed := range uint64(20) {
		r := rand.New(rand.NewPCG(seed, 54))
		is4 := seed%2 == 0
		a, m := randTrie(r, is4, 200)

		// b: the same prefixes in another order; sorted first, the map order
		// is random, so that the seed reproduces the order and pfxs[0]
		pfxs := slices.SortedFunc(maps.Keys(m), golden.CmpPrefix)
		r.Shuffle(len(pfxs), func(i, j int) { pfxs[i], pfxs[j] = pfxs[j], pfxs[i] })
		b := new(Node[int])
		for _, p := range pfxs {
			b.Insert(p, m[p])
		}
		if !a.Equal(b) || !b.Equal(a) {
			t.Fatalf("seed %d: equal content, not Equal", seed)
		}

		// a persistent change of one value, then of one prefix
		p := pfxs[0]
		c, _ := b.InsertPersist(p, -1)
		if a.Equal(c) {
			t.Fatalf("seed %d: changed value, still Equal", seed)
		}
		var f Found[int]
		b.Find(p, &f)
		d := f.DeletePersist()
		if a.Equal(d) {
			t.Fatalf("seed %d: missing prefix, still Equal", seed)
		}
		self := b // b.Equal(b) on purpose, without a linter warning
		if !b.Equal(self) {
			t.Fatalf("seed %d: not Equal to itself", seed)
		}
	}

	var empty *Node[int]
	if !empty.Equal(nil) {
		t.Fatal("nil roots not Equal")
	}
	full, _ := randTrie(rand.New(rand.NewPCG(1, 1)), true, 10)
	if empty.Equal(full) || full.Equal(empty) {
		t.Fatal("nil root Equal to a full trie")
	}
}

// sibling returns the other half of the parent of p, p.Bits() > 0.
func sibling(p netip.Prefix) netip.Prefix {
	a := p.Addr().AsSlice()
	bit := p.Bits() - 1
	a[bit/8] ^= 0x80 >> (bit % 8)
	s, _ := netip.AddrFromSlice(a)
	return netip.PrefixFrom(s, p.Bits())
}

// TestReadAggregatePersist: the result against the brute force model, a
// canonical structure, the original trie unchanged, the count, and nothing
// left to aggregate the second time. Both implementations: without values
// (struct{}, as in Lite) against golden Aggregate, and with values against
// golden AggregateValues.
func TestReadAggregatePersist(t *testing.T) {
	t.Parallel()
	t.Run("struct{}", func(t *testing.T) {
		t.Parallel()
		checkReadAggregate(t,
			func(*rand.Rand) struct{} { return struct{}{} },
			golden.Table[struct{}].Aggregate)
	})
	t.Run("values", func(t *testing.T) {
		t.Parallel()
		checkReadAggregate(t,
			func(r *rand.Rand) int { return r.IntN(3) },
			golden.Table[int].AggregateValues)
	})

	var empty *Node[int]
	if agg, size := empty.AggregatePersist(true, 0); agg != nil || size != 0 {
		t.Fatal("nil root: AggregatePersist not nil, 0")
	}
}

// checkReadAggregate runs the checks of TestReadAggregatePersist on random
// tries with values from val, the reference is aggregate.
func checkReadAggregate[T comparable](t *testing.T, val func(*rand.Rand) T, aggregate func(golden.Table[T])) {
	t.Helper()
	changed := 0
	const seeds = 400
	for seed := range uint64(seeds) {
		r := rand.New(rand.NewPCG(seed, 55))
		is4 := seed%2 == 0

		// clustered prefixes plus their siblings: many pairs to merge
		root := new(Node[T])
		m := golden.Table[T]{}
		for range 1 + r.IntN(40) {
			p := random.ClusterPrefix(r, is4)
			v := val(r)
			root.Insert(p, v)
			m[p] = v
			if p.Bits() > 0 && r.IntN(2) == 0 {
				s := sibling(p)
				root.Insert(s, v)
				m[s] = v
			}
		}
		before, beforeContents := dump(root, is4), contents(root, is4)

		agg, size := root.AggregatePersist(is4, root.countPrefixes())
		want := maps.Clone(m)
		aggregate(want)

		if size != len(want) {
			t.Fatalf("seed %d: size %d, want %d", seed, size, len(want))
		}

		got := maps.Collect(agg.AllSorted(is4))
		if !maps.Equal(got, map[netip.Prefix]T(want)) {
			t.Fatalf("seed %d: AggregatePersist:\n got %v\nwant %v", seed, got, want)
		}

		// canonical: the same structure as a trie built from the result
		fresh := new(Node[T])
		for p, v := range want {
			fresh.Insert(p, v)
		}
		if dump(agg, is4) != dump(fresh, is4) {
			t.Fatalf("seed %d: AggregatePersist: structure not canonical", seed)
		}
		if n := checkInvariants(t, agg, is4); n != size {
			t.Fatalf("seed %d: invariants: counted %d, want %d", seed, n, size)
		}

		// the original is unchanged
		if dump(root, is4) != before || contents(root, is4) != beforeContents {
			t.Fatalf("seed %d: AggregatePersist changed the original", seed)
		}

		// nothing left: the same root back
		if again, _ := agg.AggregatePersist(is4, agg.countPrefixes()); again != agg {
			t.Fatalf("seed %d: second AggregatePersist made a copy", seed)
		}
		if agg != root {
			changed++
		}
	}
	if changed < seeds/2 {
		t.Errorf("weak test data: only %d of %d tries changed", changed, seeds)
	}
}
