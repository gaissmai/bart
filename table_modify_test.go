// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/random"
)

func TestTableGet(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
	if _, ok := tbl.Get(mpp("10.0.0.0/8")); ok {
		t.Fatal("Get on empty table")
	}
	if _, ok := tbl.Get(netip.Prefix{}); ok {
		t.Fatal("Get with invalid prefix")
	}

	tbl.Insert(mpp("10.0.0.0/8"), 1)
	tbl.Insert(mpp("2001:db8::/32"), 2)
	if v, ok := tbl.Get(netip.MustParsePrefix("10.1.2.3/8")); !ok || v != 1 {
		t.Errorf("Get(10.1.2.3/8) = %d,%v, want 1,true (canonicalized)", v, ok)
	}
	if v, ok := tbl.Get(mpp("2001:db8::/32")); !ok || v != 2 {
		t.Errorf("Get(2001:db8::/32) = %d,%v, want 2,true", v, ok)
	}
	if _, ok := tbl.Get(mpp("10.0.0.0/9")); ok {
		t.Error("Get(10.0.0.0/9) found, but only /8 exists")
	}
}

// TestTableModifyNoEmptyRoot: on a table without a root, Modify installs a
// root only for a store, and only after the callback has returned. The
// callback sees the table unchanged; a callback that panics, keeps or
// deletes leaves no empty root behind.
func TestTableModifyNoEmptyRoot(t *testing.T) {
	t.Parallel()
	pfx := mpp("10.0.0.0/8")

	for _, op := range []Op{OpKeep, OpDelete, OpStore} {
		tbl := new(Table[int])
		tbl.Modify(pfx, func(int, bool) (int, Op) {
			if tbl.root4 != nil {
				t.Errorf("%v: root installed before the callback returned", op)
			}
			return 1, op
		})
		if gotRoot := tbl.root4 != nil; gotRoot != (op == OpStore) {
			t.Errorf("%v: root installed %v, want %v", op, gotRoot, op == OpStore)
		}
	}

	tbl := new(Table[int])
	func() {
		defer func() { _ = recover() }()
		tbl.Modify(pfx, func(int, bool) (int, Op) { panic("cb") })
	}()
	if tbl.root4 != nil {
		t.Error("panicking callback: empty root left behind")
	}
}

// mustPanicWith fails if fn doesn't panic with the message want.
func mustPanicWith(t *testing.T, name, want string, fn func()) {
	t.Helper()
	defer func() {
		if got := recover(); got != want {
			t.Errorf("%s: panic %v, want %q", name, got, want)
		}
	}()
	fn()
}

// TestTableModifyReentrant: an in place update of the table in a Modify
// callback panics, reads are allowed. After the panic the table is usable
// again: the flag is reset.
func TestTableModifyReentrant(t *testing.T) {
	t.Parallel()
	const want = "bart: Table updated in a Modify callback"
	pfx, other := mpp("10.0.0.0/8"), mpp("192.168.0.0/16")

	updates := map[string]func(tbl *Table[int]){
		"Insert": func(tbl *Table[int]) { tbl.Insert(other, 2) },
		"Delete": func(tbl *Table[int]) { tbl.Delete(other) },
		"Modify": func(tbl *Table[int]) {
			tbl.Modify(other, func(int, bool) (int, Op) { return 2, OpStore })
		},
		"Union": func(tbl *Table[int]) { tbl.Union(new(Table[int])) },
	}
	for name, update := range updates {
		// an empty table, the case where Modify has no root yet
		tbl := new(Table[int])
		mustPanicWith(t, name, want, func() {
			tbl.Modify(pfx, func(int, bool) (int, Op) {
				update(tbl)
				return 1, OpStore
			})
		})
		if tbl.Size() != 0 {
			t.Errorf("%s: size %d after the panic, want 0", name, tbl.Size())
		}
		tbl.Insert(pfx, 1) // usable again
		if v, ok := tbl.Get(pfx); !ok || v != 1 {
			t.Errorf("%s: Get after the panic = %d, %v, want 1, true", name, v, ok)
		}
	}

	// reads in the callback are allowed
	tbl := new(Table[int])
	tbl.Insert(other, 2)
	tbl.Modify(pfx, func(int, bool) (int, Op) {
		if v, ok := tbl.Get(other); !ok || v != 2 || tbl.Size() != 1 || !tbl.Contains(mpa("192.168.1.1")) {
			t.Error("read in the callback failed")
		}
		return 1, OpStore
	})
	if tbl.Size() != 2 {
		t.Errorf("size %d, want 2", tbl.Size())
	}
}

// TestTableModifyOps checks the four outcomes and the return values.
func TestTableModifyOps(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
	pfx := mpp("10.0.0.0/8")

	calls := 0
	modify := func(op Op, newVal int) (int, bool, int, bool) {
		var gotOld int
		var gotFound bool
		calls = 0
		v, ok := tbl.Modify(pfx, func(old int, found bool) (int, Op) {
			calls++
			gotOld, gotFound = old, found
			return newVal, op
		})
		if calls != 1 {
			t.Fatalf("callback called %d times, want 1", calls)
		}
		return gotOld, gotFound, v, ok
	}

	// missing + keep: no-op
	if old, found, v, ok := modify(OpKeep, 1); old != 0 || found || v != 0 || ok || tbl.Size() != 0 {
		t.Errorf("keep missing: cb(%d,%v), result %d,%v, size %d", old, found, v, ok, tbl.Size())
	}
	// missing + delete: no-op
	if _, _, v, ok := modify(OpDelete, 1); v != 0 || ok || tbl.Size() != 0 {
		t.Errorf("delete missing: result %d,%v, size %d", v, ok, tbl.Size())
	}
	// missing + store: insert
	if old, found, v, ok := modify(OpStore, 5); old != 0 || found || v != 5 || !ok || tbl.Size() != 1 {
		t.Errorf("insert: cb(%d,%v), result %d,%v, size %d", old, found, v, ok, tbl.Size())
	}
	// existing + keep: unchanged
	if old, found, v, ok := modify(OpKeep, 99); old != 5 || !found || v != 5 || !ok {
		t.Errorf("keep existing: cb(%d,%v), result %d,%v", old, found, v, ok)
	}
	if got, _ := tbl.Get(pfx); got != 5 {
		t.Errorf("keep existing changed the value to %d", got)
	}
	// existing + store: update
	if old, found, v, ok := modify(OpStore, 6); old != 5 || !found || v != 6 || !ok || tbl.Size() != 1 {
		t.Errorf("update: cb(%d,%v), result %d,%v, size %d", old, found, v, ok, tbl.Size())
	}
	// existing + delete
	if old, found, v, ok := modify(OpDelete, 0); old != 6 || !found || v != 0 || ok || tbl.Size() != 0 {
		t.Errorf("delete: cb(%d,%v), result %d,%v, size %d", old, found, v, ok, tbl.Size())
	}
	if tbl.root4 != nil {
		t.Error("empty root not released after delete")
	}

	// invalid prefix: callback not called
	called := false
	tbl.Modify(netip.Prefix{}, func(int, bool) (int, Op) { called = true; return 0, OpStore })
	if called {
		t.Error("callback called for an invalid prefix")
	}

	// invalid Op panics
	defer func() {
		if recover() == nil {
			t.Error("invalid Op did not panic")
		}
	}()
	tbl.Modify(pfx, func(int, bool) (int, Op) { return 0, Op(7) })
}

func TestOpString(t *testing.T) {
	t.Parallel()
	for op, want := range map[Op]string{OpKeep: "OpKeep", OpStore: "OpStore", OpDelete: "OpDelete", Op(7): "Op(7)"} {
		if got := op.String(); got != want {
			t.Errorf("Op(%d).String() = %q, want %q", int(op), got, want)
		}
	}
}

// TestTableModifyRandom drives Modify with random prefixes and random
// operations against a model, with clustered prefixes that provoke splits,
// jumps and merges, and checks lookups and the structure.
func TestTableModifyRandom(t *testing.T) {
	t.Parallel()
	seeds, steps := uint64(20), 3000
	if testing.Short() {
		seeds = 3
	}

	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 11))
		tbl := new(Table[int])
		model := golden.Table[int]{}

		for step := range steps {
			pfx := clusterPfx(prng)
			op := Op(prng.IntN(3))

			wantOld, wantFound := model[pfx]
			v, ok := tbl.Modify(pfx, func(old int, found bool) (int, Op) {
				if found != wantFound || old != wantOld {
					t.Fatalf("seed %d step %d: cb(%d,%v), want (%d,%v)", seed, step, old, found, wantOld, wantFound)
				}
				return step, op
			})

			switch op {
			case OpStore:
				model[pfx] = step
			case OpDelete:
				delete(model, pfx)
			}
			wantV, wantOK := model[pfx]
			if v != wantV || ok != wantOK {
				t.Fatalf("seed %d step %d: Modify(%v, %v) = %d,%v, want %d,%v", seed, step, pfx, op, v, ok, wantV, wantOK)
			}

			if step%100 != 0 {
				continue
			}
			if tbl.Size() != len(model) {
				t.Fatalf("seed %d step %d: Size() = %d, want %d", seed, step, tbl.Size(), len(model))
			}
			for range 100 {
				ip := random.ClusterAddr(prng, prng.IntN(2) == 0)
				wv, wok := model.Lookup(ip)
				if gv, gok := tbl.Lookup(ip); gv != wv || gok != wok {
					t.Fatalf("seed %d step %d: Lookup(%v) = %d,%v, want %d,%v", seed, step, ip, gv, gok, wv, wok)
				}
			}

			// canonical form: same dump as a table built from scratch
			fresh := new(Table[int])
			for p, val := range model {
				fresh.Insert(p, val)
			}
			if got, want := tbl.dumpString(), fresh.dumpString(); got != want {
				t.Fatalf("seed %d step %d: not canonical\ngot:\n%s\nwant:\n%s", seed, step, got, want)
			}
		}
	}
}

// routeVal is a value type with a pointer and a Clone method.
type routeVal struct{ hops *[]string }

func (r routeVal) Clone() routeVal {
	if r.hops == nil {
		return r
	}
	c := append([]string(nil), *r.hops...)
	return routeVal{&c}
}

func TestTableClone(t *testing.T) {
	t.Parallel()

	tbl := new(Table[int])
	if c := tbl.Clone(); c.Size() != 0 || c.root4 != nil || c.root6 != nil {
		t.Fatal("clone of empty table not empty")
	}

	routes := append(append([]netip.Prefix{}, tier1.routes4()[:20_000]...), tier1.routes6()[:5_000]...)
	for i, pfx := range routes {
		tbl.Insert(pfx, i)
	}
	before := tbl.dumpString()

	c := tbl.Clone()
	if c.Size() != tbl.Size() || c.dumpString() != before {
		t.Fatal("clone differs from the original")
	}

	// change the clone, the original stays as it was
	for i, pfx := range routes {
		switch i % 3 {
		case 0:
			c.Delete(pfx)
		case 1:
			c.Insert(pfx, -1)
		}
	}
	if tbl.dumpString() != before {
		t.Fatal("changes to the clone changed the original")
	}

	// values with a Clone method are cloned
	rt := new(Table[routeVal])
	hops := []string{"a"}
	rt.Insert(mpp("10.0.0.0/8"), routeVal{&hops})
	rc := rt.Clone()
	v, _ := rc.Get(mpp("10.0.0.0/8"))
	(*v.hops)[0] = "changed"
	if hops[0] != "a" {
		t.Fatal("cloned value shares memory with the original")
	}
}
