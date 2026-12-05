// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"cmp"
	"maps"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"
)

// The read operations of the node, tested here against a brute force model
// on random clustered tries with many jumps. The bart package tests them
// again through Table and Lite, against real routes and the former table.

// pv is a prefix with its value.
type pv struct {
	pfx netip.Prefix
	val int
}

// cmpCIDR is the canonical CIDR order: by address, then shorter first.
func cmpCIDR(a, b netip.Prefix) int {
	if c := a.Addr().Compare(b.Addr()); c != 0 {
		return c
	}
	return cmp.Compare(a.Bits(), b.Bits())
}

// randTrie returns a trie of n random clustered prefixes and its model.
func randTrie(r *rand.Rand, is4 bool, n int) (*Node[int], model) {
	root := new(Node[int])
	m := model{}
	for i := range n {
		p := randPfx(r, is4)
		root.Insert(p, i)
		m[p] = i
	}
	return root, m
}

// modelSorted returns the model in canonical CIDR order.
func modelSorted(m model) []pv {
	out := make([]pv, 0, len(m))
	for p, v := range m {
		out = append(out, pv{p, v})
	}
	slices.SortFunc(out, func(a, b pv) int { return cmpCIDR(a.pfx, b.pfx) })
	return out
}

func collectPV(seq func(func(netip.Prefix, int) bool)) []pv {
	var out []pv
	for p, v := range seq {
		out = append(out, pv{p, v})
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
		want := modelSorted(m)

		if got := collectPV(root.AllSorted(is4)); !slices.Equal(got, want) {
			t.Fatalf("seed %d: AllSorted differs from the model", seed)
		}
		var got []pv
		if !root.Walk(is4, func(p netip.Prefix, v int) bool { got = append(got, pv{p, v}); return true }) {
			t.Fatalf("seed %d: Walk returned false, yield never stopped it", seed)
		}
		slices.SortFunc(got, func(a, b pv) int { return cmpCIDR(a.pfx, b.pfx) })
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

		check := func(q netip.Prefix) {
			t.Helper()
			var wantSuper, wantSub []pv
			wantOverlap := false
			for _, e := range modelSorted(m) {
				if e.pfx.Bits() <= q.Bits() && e.pfx.Contains(q.Addr()) {
					wantSuper = append(wantSuper, e)
				}
				if q.Bits() <= e.pfx.Bits() && q.Contains(e.pfx.Addr()) {
					wantSub = append(wantSub, e)
				}
				wantOverlap = wantOverlap || e.pfx.Overlaps(q)
			}
			slices.SortStableFunc(wantSuper, func(a, b pv) int { return cmp.Compare(b.pfx.Bits(), a.pfx.Bits()) })

			var gotSuper, gotSub []pv
			root.Supernets(q, func(p netip.Prefix, v int) bool { gotSuper = append(gotSuper, pv{p, v}); return true })
			root.Subnets(q, func(p netip.Prefix, v int) bool { gotSub = append(gotSub, pv{p, v}); return true })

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
			check(randPfx(r, is4))
		}
		// every length of a few stored prefixes, the first in CIDR order
		sorted := modelSorted(m)
		for _, e := range sorted[:min(3, len(sorted))] {
			for bits := range e.pfx.Addr().BitLen() + 1 {
				q, _ := e.pfx.Addr().Prefix(bits)
				check(q)
			}
		}

		// early break of the iterators
		n := 0
		root.Supernets(netip.PrefixFrom(clusterAddr(r, is4), clusterAddr(r, is4).BitLen()), func(netip.Prefix, int) bool { n++; return false })
		root.Subnets(netip.PrefixFrom(clusterAddr(r, is4), 0).Masked(), func(netip.Prefix, int) bool { n++; return false })
		if n > 2 {
			t.Fatalf("seed %d: the iterators did not stop", seed)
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

		want := false
		for p := range ma {
			for q := range mb {
				want = want || p.Overlaps(q)
			}
		}
		if want {
			hits++
		}
		if got := a.Overlaps(b, is4); got != want {
			t.Fatalf("seed %d: Overlaps = %v, want %v\na: %v\nb: %v", seed, got, want, slices.Collect(maps.Keys(ma)), slices.Collect(maps.Keys(mb)))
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

		// b: the same prefixes in another order
		pfxs := slices.Collect(maps.Keys(m))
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

// aggregateModel is the brute force reference for AggregatePersist: drop
// the prefixes covered by another one, then merge sibling pairs into their
// parent until no pair is left.
func aggregateModel(m model) map[netip.Prefix]bool {
	set := map[netip.Prefix]bool{}
	for p := range m {
		covered := false
		for q := range m {
			if q != p && q.Bits() < p.Bits() && q.Contains(p.Addr()) {
				covered = true
				break
			}
		}
		if !covered {
			set[p] = true
		}
	}
	for merged := true; merged; {
		merged = false
		for p := range set {
			if p.Bits() == 0 || !set[p] {
				continue
			}
			parent, _ := p.Addr().Prefix(p.Bits() - 1)
			sib := sibling(p)
			if set[sib] {
				delete(set, p)
				delete(set, sib)
				set[parent] = true
				merged = true
			}
		}
	}
	return set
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
// left to aggregate the second time.
func TestReadAggregatePersist(t *testing.T) {
	t.Parallel()
	changed := 0
	const seeds = 400
	for seed := range uint64(seeds) {
		r := rand.New(rand.NewPCG(seed, 55))
		is4 := seed%2 == 0

		// clustered prefixes plus their siblings: many pairs to merge
		root := new(Node[int])
		m := model{}
		for i := range 1 + r.IntN(40) {
			p := randPfx(r, is4)
			root.Insert(p, i)
			m[p] = i
			if p.Bits() > 0 && r.IntN(2) == 0 {
				s := sibling(p)
				root.Insert(s, i)
				m[s] = i
			}
		}
		before, beforeContents := dump(root, is4), contents(root, is4)

		agg, size := root.AggregatePersist(is4)
		want := aggregateModel(m)

		if size != len(want) {
			t.Fatalf("seed %d: size %d, want %d", seed, size, len(want))
		}
		var got []netip.Prefix
		for p := range agg.AllSorted(is4) {
			got = append(got, p)
		}
		wantSorted := slices.SortedFunc(maps.Keys(want), cmpCIDR)
		if !slices.Equal(got, wantSorted) {
			t.Fatalf("seed %d: AggregatePersist:\n got %v\nwant %v", seed, got, wantSorted)
		}

		// canonical: the same structure as a trie built from the result
		fresh := new(Node[int])
		for _, p := range wantSorted {
			fresh.Insert(p, 0)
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
		if again, _ := agg.AggregatePersist(is4); again != agg {
			t.Fatalf("seed %d: second AggregatePersist made a copy", seed)
		}
		if agg != root {
			changed++
		}
	}
	if changed < seeds/2 {
		t.Errorf("weak test data: only %d of %d tries changed", changed, seeds)
	}

	var empty *Node[int]
	if agg, size := empty.AggregatePersist(true); agg != nil || size != 0 {
		t.Fatal("nil root: AggregatePersist not nil, 0")
	}
}
