// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"maps"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"
)

// tableFromModel builds a table from the model, the prefixes inserted in
// a random order.
func tableFromModel(prng *rand.Rand, model map[netip.Prefix]int) *Table2[int] {
	pfxs := slices.Collect(maps.Keys(model))
	prng.Shuffle(len(pfxs), func(i, j int) { pfxs[i], pfxs[j] = pfxs[j], pfxs[i] })
	tbl := new(Table2[int])
	for _, p := range pfxs {
		tbl.Insert(p, model[p])
	}
	return tbl
}

// randomModel returns n clustered prefixes with values.
func randomModel(prng *rand.Rand, n int) map[netip.Prefix]int {
	model := map[netip.Prefix]int{}
	for i := range n {
		model[clusterPfx(prng)] = i
	}
	return model
}

// TestTable2Equal: tables with the same content are equal, whatever the
// history; any difference in prefixes or values makes them unequal.
func TestTable2Equal(t *testing.T) {
	t.Parallel()
	for seed := range uint64(20) {
		prng := rand.New(rand.NewPCG(seed, 99))
		model := randomModel(prng, 200)

		a := tableFromModel(prng, model)

		// b: other order, with extra prefixes inserted and deleted again
		b := new(Table2[int])
		extra := randomModel(prng, 100)
		for p, v := range extra {
			b.Insert(p, v)
		}
		for p, v := range model {
			b.Insert(p, v)
		}
		for p := range extra {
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

		// a changed value
		p := slices.Collect(maps.Keys(model))[0]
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

	var empty1, empty2 Table2[int]
	if !empty1.Equal(&empty2) {
		t.Fatal("empty tables not equal")
	}
	one := new(Table2[int])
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

func TestTable2EqualMethod(t *testing.T) {
	t.Parallel()
	a, b := new(Table2[eqVal]), new(Table2[eqVal])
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

// modelOverlaps: any pair of prefixes from both models overlaps.
func modelOverlaps(a, b map[netip.Prefix]int) bool {
	for p := range a {
		for q := range b {
			if p.Overlaps(q) {
				return true
			}
		}
	}
	return false
}

// longClusterModel is like randomModel, but with prefixes of at least half
// the address length: same tiny octet alphabet, so long common paths and
// many jumps, but fewer short prefixes that overlap everything.
func longClusterModel(prng *rand.Rand, n int) map[netip.Prefix]int {
	model := map[netip.Prefix]int{}
	for i := range n {
		a := clusterAddr(prng, prng.IntN(2) == 0)
		bits := a.BitLen()/2 + prng.IntN(a.BitLen()/2+1)
		pfx, _ := a.Prefix(bits)
		model[pfx] = i
	}
	return model
}

// TestTable2OverlapsRandom: small clustered tables, so that both answers
// are frequent and jumps meet nodes and other jumps.
func TestTable2OverlapsRandom(t *testing.T) {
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

		want := modelOverlaps(ma, mb)
		if want {
			hits++
		}
		if got := a.Overlaps(b); got != want {
			t.Fatalf("seed %d: Overlaps = %v, want %v\na: %v\nb: %v", seed, got, want, slices.Collect(maps.Keys(ma)), slices.Collect(maps.Keys(mb)))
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

// TestTable2OverlapsAgainstTable: real routes split into two tables.
func TestTable2OverlapsAgainstTable(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()[:200_000]...), tier1.routes6()[:50_000]...)
	routes = append(routes, hostPairs6()[:20_000]...)
	prng := rand.New(rand.NewPCG(13, 13))

	for round := range 50 {
		// two small random selections, so that the answer varies
		size := 1 + prng.IntN(200)
		a1, b1 := new(Table[int]), new(Table[int])
		a2, b2 := new(Table2[int]), new(Table2[int])
		for i := range size {
			p, q := routes[prng.IntN(len(routes))], routes[prng.IntN(len(routes))]
			a1.Insert(p, i)
			a2.Insert(p, i)
			b1.Insert(q, i)
			b2.Insert(q, i)
		}
		for _, f := range []struct {
			name string
			t1   bool
			t2   bool
		}{
			{"Overlaps", a1.Overlaps(b1), a2.Overlaps(b2)},
			{"Overlaps4", a1.Overlaps4(b1), a2.Overlaps4(b2)},
			{"Overlaps6", a1.Overlaps6(b1), a2.Overlaps6(b2)},
		} {
			if f.t1 != f.t2 {
				t.Fatalf("round %d: %s = %v, Table %v", round, f.name, f.t2, f.t1)
			}
		}
	}

	// the big tables against each other and against parts of themselves
	t1, t2 := new(Table[int]), new(Table2[int])
	for i, p := range routes {
		t1.Insert(p, i)
		t2.Insert(p, i)
	}
	small := new(Table2[int])
	small.Insert(mpp("2001:db8::/32"), 1) // documentation prefix, not routed
	if t2.Overlaps(small) {
		t.Fatal("tier1 overlaps 2001:db8::/32")
	}
	if !t2.Overlaps(t2.Clone()) {
		t.Fatal("table does not overlap its clone")
	}
}

func TestTable2OverlapsEdgeCases(t *testing.T) {
	t.Parallel()
	mk := func(ss ...string) *Table2[int] {
		tbl := new(Table2[int])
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

// TestTable2Union: in place, persistent and in a transaction, against the
// model; values of o win.
func TestTable2Union(t *testing.T) {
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
	a := new(Table2[int])
	a.Insert(mpp("10.0.0.0/8"), 1)
	var empty Table2[int]
	if a.UnionPersist(&empty) != a || a.UnionPersist(a) != a {
		t.Fatal("UnionPersist with an empty table or itself must return the receiver")
	}
	a.Union(a)
	a.Union(&empty)
	if a.Size() != 1 {
		t.Fatal("Union with itself or an empty table changed the table")
	}
}
