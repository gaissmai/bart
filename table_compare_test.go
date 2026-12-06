// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"maps"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/random"
)

// tableFromModel builds a table from the model, the prefixes inserted in
// a random order. They are sorted first, the map order is random, so that
// the seed of prng reproduces the insert order.
func tableFromModel(prng *rand.Rand, model map[netip.Prefix]int) *Table[int] {
	pfxs := slices.SortedFunc(maps.Keys(model), golden.CmpPrefix)
	prng.Shuffle(len(pfxs), func(i, j int) { pfxs[i], pfxs[j] = pfxs[j], pfxs[i] })
	tbl := new(Table[int])
	for _, p := range pfxs {
		tbl.Insert(p, model[p])
	}
	return tbl
}

// randomModel returns n clustered prefixes with values.
func randomModel(prng *rand.Rand, n int) map[netip.Prefix]int {
	model := golden.Table[int]{}
	for i := range n {
		model[clusterPfx(prng)] = i
	}
	return model
}

// TestTableEqual: tables with the same content are equal, whatever the
// history; any difference in prefixes or values makes them unequal.
func TestTableEqual(t *testing.T) {
	t.Parallel()
	for seed := range uint64(20) {
		prng := rand.New(rand.NewPCG(seed, 99))
		model := randomModel(prng, 200)

		a := tableFromModel(prng, model)

		// b: other order, with extra prefixes inserted and deleted again;
		// the keys sorted, the map order is random, so that the seed
		// reproduces the history of b
		b := new(Table[int])
		extra := randomModel(prng, 100)
		extraKeys := slices.SortedFunc(maps.Keys(extra), golden.CmpPrefix)
		modelKeys := slices.SortedFunc(maps.Keys(model), golden.CmpPrefix)
		for _, p := range extraKeys {
			b.Insert(p, extra[p])
		}
		for _, p := range modelKeys {
			b.Insert(p, model[p])
		}
		for _, p := range extraKeys {
			if _, keep := model[p]; !keep {
				b.Delete(p)
			}
		}

		if !a.Equal(b) || !b.Equal(a) {
			t.Fatalf("seed %d: equal content, Equal false", seed)
		}
		self := a // a.Equal(a) on purpose, without a linter warning
		if !a.Equal(self) || !a.Equal(a.Clone()) {
			t.Fatalf("seed %d: not equal to itself or its clone", seed)
		}

		// a changed value, the first prefix in sorted order: reproducible
		p := modelKeys[0]
		c := b.InsertPersist(p, -1)
		if a.Equal(c) || c.Equal(a) {
			t.Fatalf("seed %d: changed value, Equal true", seed)
		}

		// a missing prefix and an added one: same size, other content
		q := clusterPfx(prng)
		for {
			if _, ok := model[q]; !ok {
				break
			}
			q = clusterPfx(prng)
		}
		d := b.DeletePersist(p).InsertPersist(q, model[p])
		if d.Size() != a.Size() {
			t.Fatalf("seed %d: test setup, sizes differ", seed)
		}
		if a.Equal(d) || d.Equal(a) {
			t.Fatalf("seed %d: other prefix, Equal true", seed)
		}

		// versions sharing nodes
		e := b.InsertPersist(p, -1).InsertPersist(p, model[p])
		if !b.Equal(e) {
			t.Fatalf("seed %d: version with the same content not equal", seed)
		}
	}

	var empty1, empty2 Table[int]
	if !empty1.Equal(&empty2) {
		t.Fatal("empty tables not equal")
	}
	one := new(Table[int])
	one.Insert(mpp("10.0.0.0/8"), 1)
	if one.Equal(&empty1) || empty1.Equal(one) {
		t.Fatal("empty equals non-empty")
	}
}

// eqVal has an Equal method that ignores the note.
type eqVal struct {
	id   int
	note string
}

func (v eqVal) Equal(o eqVal) bool { return v.id == o.id }

func TestTableEqualMethod(t *testing.T) {
	t.Parallel()
	a, b := new(Table[eqVal]), new(Table[eqVal])
	a.Insert(mpp("10.0.0.0/8"), eqVal{1, "a"})
	b.Insert(mpp("10.0.0.0/8"), eqVal{1, "b"})
	if !a.Equal(b) {
		t.Fatal("the Equal method of the value type was not used")
	}
	b.Insert(mpp("10.0.0.0/8"), eqVal{2, "a"})
	if a.Equal(b) {
		t.Fatal("different ids are equal")
	}
}

// longClusterModel is like randomModel, but with prefixes of at least half
// the address length: same tiny octet alphabet, so long common paths and
// many jumps, but fewer short prefixes that overlap everything.
func longClusterModel(prng *rand.Rand, n int) map[netip.Prefix]int {
	model := golden.Table[int]{}
	for i := range n {
		a := random.ClusterAddr(prng, prng.IntN(2) == 0)
		bits := a.BitLen()/2 + prng.IntN(a.BitLen()/2+1)
		pfx, _ := a.Prefix(bits)
		model[pfx] = i
	}
	return model
}

// TestTableOverlapsRandom: small clustered tables, so that both answers
// are frequent and jumps meet nodes and other jumps.
func TestTableOverlapsRandom(t *testing.T) {
	t.Parallel()
	seeds := 3000
	if testing.Short() {
		seeds = 500
	}
	var hits int
	for seed := range seeds {
		prng := rand.New(rand.NewPCG(uint64(seed), 111))
		ma := longClusterModel(prng, 1+prng.IntN(12))
		mb := longClusterModel(prng, 1+prng.IntN(12))
		a, b := tableFromModel(prng, ma), tableFromModel(prng, mb)

		want := golden.Table[int](ma).Overlaps(mb)
		if want {
			hits++
		}
		if got := a.Overlaps(b); got != want {
			t.Fatalf("seed %d: Overlaps = %v, want %v\na: %v\nb: %v", seed, got, want, slices.SortedFunc(maps.Keys(ma), golden.CmpPrefix), slices.SortedFunc(maps.Keys(mb), golden.CmpPrefix))
		}
		if got := b.Overlaps(a); got != want {
			t.Fatalf("seed %d: Overlaps not symmetric", seed)
		}
	}
	// make sure both answers were tested often enough
	if hits < seeds/5 || hits > seeds*4/5 {
		t.Errorf("unbalanced test data: %d of %d overlap", hits, seeds)
	}
}

// TestTableOverlapsTier1: two small tables of random real routes against
// the golden model, which compares every pair of prefixes.
func TestTableOverlapsTier1(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()[:200_000]...), tier1.routes6()[:50_000]...)
	routes = append(routes, hostPairs6()[:20_000]...)
	prng := rand.New(rand.NewPCG(13, 13))

	for round := range 50 {
		// two small random selections, so that the answer varies
		size := 1 + prng.IntN(200)
		a, b := new(Table[int]), new(Table[int])
		// the golden model per IP version, for Overlaps4 and Overlaps6
		var a4, a6, b4, b6 golden.Table[int]
		add := func(tbl *Table[int], g4, g6 *golden.Table[int], pfx netip.Prefix, val int) {
			tbl.Insert(pfx, val)
			if pfx.Addr().Is4() {
				g4.Insert(pfx, val)
			} else {
				g6.Insert(pfx, val)
			}
		}
		for i := range size {
			add(a, &a4, &a6, routes[prng.IntN(len(routes))], i)
			add(b, &b4, &b6, routes[prng.IntN(len(routes))], i)
		}
		want4, want6 := a4.Overlaps(b4), a6.Overlaps(b6)
		for _, f := range []struct {
			name      string
			got, want bool
		}{
			{"Overlaps", a.Overlaps(b), want4 || want6},
			{"Overlaps4", a.Overlaps4(b), want4},
			{"Overlaps6", a.Overlaps6(b), want6},
		} {
			if f.got != f.want {
				t.Fatalf("round %d: %s = %v, want %v", round, f.name, f.got, f.want)
			}
		}
	}

	// the big table against an unrouted prefix and against its clone
	t2 := new(Table[int])
	for i, p := range routes {
		t2.Insert(p, i)
	}
	small := new(Table[int])
	small.Insert(mpp("2001:db8::/32"), 1) // documentation prefix, not routed
	if t2.Overlaps(small) {
		t.Fatal("tier1 overlaps 2001:db8::/32")
	}
	if !t2.Overlaps(t2.Clone()) {
		t.Fatal("table does not overlap its clone")
	}
}

func TestTableOverlapsEdgeCases(t *testing.T) {
	t.Parallel()
	mk := func(ss ...string) *Table[int] {
		tbl := new(Table[int])
		for i, s := range ss {
			tbl.Insert(mpp(s), i)
		}
		return tbl
	}
	for _, tc := range []struct {
		a, b []string
		want bool
	}{
		{nil, nil, false},
		{[]string{"10.0.0.0/8"}, nil, false},
		{[]string{"10.0.0.0/8"}, []string{"10.0.0.0/8"}, true},
		{[]string{"10.0.0.0/8"}, []string{"10.1.2.3/32"}, true},
		{[]string{"10.0.0.0/8"}, []string{"11.0.0.0/8"}, false},
		{[]string{"10.0.0.0/8"}, []string{"::/0"}, false}, // different IP versions
		// a jump against a node on its path: 2001:db8:1:2:3::/80 and
		// 2001:db8:1:2:4::/80 form a jump from the root to depth 9
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1::/48", "2001:db8:2::/48"}, true},
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1:3::/64", "2001:db8:1:4::/64"}, false},
		// two jumps to different depths, on the same path
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1:2:3:4:5:6/128", "2001:db8:1:2:3:4:5:7/128"}, true},
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1:2:5:4:5:6/128", "2001:db8:1:2:5:4:5:7/128"}, false},
		// two jumps in the same slot to different depths that part before
		// the shallower depth: 10.1/16 is no supernet of 10.2.3.x
		{[]string{"10.1.0.0/16", "10.1.2.0/24"}, []string{"10.2.3.4/32", "10.2.3.5/32"}, false},
		{[]string{"10.1.0.0/16", "10.1.2.0/24"}, []string{"10.1.3.4/32", "10.1.3.5/32"}, true},
		// two jumps to the same depth, different bases
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1:9:3::/80", "2001:db8:1:9:4::/80"}, false},
		// a leaf against a jump
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1:2:3:4::/96"}, true},
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1:2:5:4::/96"}, false},
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8:1::/56"}, true},
		// a fringe against a jump
		{[]string{"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80"}, []string{"2001:db8::/32", "2001:db9::/32"}, true},
	} {
		a, b := mk(tc.a...), mk(tc.b...)
		if got := a.Overlaps(b); got != tc.want {
			t.Errorf("%v Overlaps %v = %v, want %v", tc.a, tc.b, got, tc.want)
		}
		if got := b.Overlaps(a); got != tc.want {
			t.Errorf("%v Overlaps %v = %v, want %v", tc.b, tc.a, got, tc.want)
		}
	}
}

// TestTableUnion: in place, persistent and in a transaction, against the
// model; values of o win.
func TestTableUnion(t *testing.T) {
	t.Parallel()
	for seed := range uint64(20) {
		prng := rand.New(rand.NewPCG(seed, 121))
		ma, mb := randomModel(prng, 200), randomModel(prng, 200)
		for p, v := range mb {
			mb[p] = v + 1000 // other values than in ma
		}
		union := maps.Clone(ma)
		maps.Copy(union, mb)
		want := tableFromModel(prng, union)

		a, b := tableFromModel(prng, ma), tableFromModel(prng, mb)
		aBefore := a.Clone()

		p := a.UnionPersist(b)
		if !p.Equal(want) || p.Size() != len(union) {
			t.Fatalf("seed %d: UnionPersist wrong", seed)
		}
		if !a.Equal(aBefore) {
			t.Fatalf("seed %d: UnionPersist changed the receiver", seed)
		}

		tx := a.Txn()
		tx.Union(b)
		if c := tx.Commit(); !c.Equal(want) {
			t.Fatalf("seed %d: Txn.Union wrong", seed)
		}

		a.Union(b)
		if !a.Equal(want) {
			t.Fatalf("seed %d: Union wrong", seed)
		}
		checkVersion(t, "union", a, union)
	}

	// trivial cases
	a := new(Table[int])
	a.Insert(mpp("10.0.0.0/8"), 1)
	var empty Table[int]
	if a.UnionPersist(&empty) != a || a.UnionPersist(a) != a {
		t.Fatal("UnionPersist with an empty table or itself must return the receiver")
	}
	a.Union(a)
	a.Union(&empty)
	if a.Size() != 1 {
		t.Fatal("Union with itself or an empty table changed the table")
	}
}
