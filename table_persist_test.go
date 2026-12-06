// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

// sortedModel returns the model as sorted list, comparable to AllSorted.
func sortedModel(m map[netip.Prefix]int) (pfxs []netip.Prefix, vals []int) {
	pfxs = slices.SortedFunc(maps.Keys(m), func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	for _, p := range pfxs {
		vals = append(vals, m[p])
	}
	return pfxs, vals
}

// checkVersion compares a table with its model via AllSorted.
func checkVersion(t *testing.T, name string, tbl *Table[int], m map[netip.Prefix]int) {
	t.Helper()
	wantP, wantV := sortedModel(m)
	i := 0
	for p, v := range tbl.AllSorted() {
		if i >= len(wantP) || p != wantP[i] || v != wantV[i] {
			t.Fatalf("%s: item %d is %v=%d, model differs", name, i, p, v)
		}
		i++
	}
	if i != len(wantP) || tbl.Size() != len(m) {
		t.Fatalf("%s: %d items, size %d, model has %d", name, i, tbl.Size(), len(m))
	}
}

// TestTablePersistVersions builds a chain of versions with random
// persistent operations and keeps snapshots of some versions. At the end
// every snapshot must still match the model it had: older versions are
// never changed by later persistent operations. Each new version must be
// canonical.
func TestTablePersistVersions(t *testing.T) {
	t.Parallel()
	seeds, steps := uint64(8), 2000
	if testing.Short() {
		seeds = 2
	}

	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 21))
		tbl := new(Table[int])
		model := map[netip.Prefix]int{}

		type snapshot struct {
			tbl   *Table[int]
			model map[netip.Prefix]int
		}
		var snaps []snapshot

		for step := range steps {
			pfx := clusterPfx(prng)
			switch prng.IntN(3) {
			case 0:
				tbl = tbl.InsertPersist(pfx, step)
				model[pfx] = step
			case 1:
				tbl = tbl.DeletePersist(pfx)
				delete(model, pfx)
			default:
				op := Op(prng.IntN(3))
				var v int
				var ok bool
				tbl, v, ok = tbl.ModifyPersist(pfx, func(int, bool) (int, Op) { return step, op })
				switch op {
				case OpStore:
					model[pfx] = step
				case OpDelete:
					delete(model, pfx)
				}
				if wantV, wantOK := model[pfx]; v != wantV || ok != wantOK {
					t.Fatalf("seed %d step %d: ModifyPersist = %d,%v, want %d,%v", seed, step, v, ok, wantV, wantOK)
				}
			}

			if step%100 == 0 {
				snaps = append(snaps, snapshot{tbl, maps.Clone(model)})

				fresh := new(Table[int])
				for p, v := range model {
					fresh.Insert(p, v)
				}
				if tbl.dumpString() != fresh.dumpString() {
					t.Fatalf("seed %d step %d: new version not canonical", seed, step)
				}
			}
		}

		for i, s := range snaps {
			checkVersion(t, fmt.Sprintf("seed %d snapshot %d", seed, i), s.tbl, s.model)
		}
	}
}

// TestTablePersistSharing: a persistent update copies only the path, the
// rest is shared, the other IP version completely.
func TestTablePersistSharing(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
	for i, pfx := range tier1.routes4()[:50_000] {
		tbl.Insert(pfx, i)
	}
	for i, pfx := range tier1.routes6()[:10_000] {
		tbl.Insert(pfx, i)
	}
	before := tbl.dumpString()

	pfx := tier1.routes4()[123]
	pt := tbl.InsertPersist(pfx, -1)

	if tbl.dumpString() != before {
		t.Fatal("InsertPersist changed the receiver")
	}
	if pt.root6 != tbl.root6 {
		t.Error("IPv6 root not shared after an IPv4 update")
	}
	if pt.root4 == tbl.root4 {
		t.Error("IPv4 root not copied")
	}

	// every root slot off the path of pfx is shared
	onPath := pfx.Addr().AsSlice()[0]
	shared, copied := 0, 0
	for octet, kid := range tbl.root4.Children.All() {
		newKid, _ := pt.root4.Children.Get(octet)
		switch {
		case octet == onPath:
			if newKid == kid {
				t.Error("slot on the path not copied")
			}
		case newKid == kid:
			shared++
		default:
			copied++
		}
	}
	if copied != 0 || shared == 0 {
		t.Errorf("root slots off the path: %d shared, %d copied", shared, copied)
	}
	if v, _ := pt.Get(pfx); v != -1 {
		t.Errorf("new version: Get = %d, want -1", v)
	}
	if v, _ := tbl.Get(pfx); v != 123 {
		t.Errorf("old version: Get = %d, want 123", v)
	}
}

// TestTablePersistNoop: no-ops return the receiver without allocations.
func TestTablePersistNoop(t *testing.T) {
	tbl := new(Table[int])
	for i, pfx := range tier1.routes4()[:10_000] {
		tbl.Insert(pfx, i)
	}
	existing := tier1.routes4()[42]
	missing := mpp("203.0.113.0/31")
	if _, ok := tbl.Get(missing); ok {
		t.Fatal("test prefix is not missing")
	}

	keep := func(old int, _ bool) (int, Op) { return old, OpKeep }
	del := func(old int, _ bool) (int, Op) { return old, OpDelete }

	for _, tc := range []struct {
		name string
		fn   func() *Table[int]
	}{
		{"DeletePersist missing", func() *Table[int] { return tbl.DeletePersist(missing) }},
		{"DeletePersist invalid", func() *Table[int] { return tbl.DeletePersist(netip.Prefix{}) }},
		{"InsertPersist invalid", func() *Table[int] { return tbl.InsertPersist(netip.Prefix{}, 1) }},
		{"ModifyPersist keep existing", func() *Table[int] { pt, _, _ := tbl.ModifyPersist(existing, keep); return pt }},
		{"ModifyPersist keep missing", func() *Table[int] { pt, _, _ := tbl.ModifyPersist(missing, keep); return pt }},
		{"ModifyPersist delete missing", func() *Table[int] { pt, _, _ := tbl.ModifyPersist(missing, del); return pt }},
	} {
		if got := tc.fn(); got != tbl {
			t.Errorf("%s: returned a new table", tc.name)
		}
		if allocs := testing.AllocsPerRun(100, func() { tc.fn() }); allocs != 0 {
			t.Errorf("%s: %v allocations, want 0", tc.name, allocs)
		}
	}
}

func TestTablePersistEmpty(t *testing.T) {
	t.Parallel()
	var empty Table[int]

	pt := empty.InsertPersist(mpp("10.0.0.0/8"), 1)
	if pt.Size() != 1 || empty.Size() != 0 || empty.root4 != nil {
		t.Fatal("InsertPersist on empty table")
	}

	pt2, v, ok := empty.ModifyPersist(mpp("2001:db8::/32"), func(int, bool) (int, Op) { return 2, OpStore })
	if pt2.Size() != 1 || v != 2 || !ok || empty.root6 != nil {
		t.Fatal("ModifyPersist on empty table")
	}

	// deleting the last prefix releases the root, the old version keeps it
	pt3 := pt.DeletePersist(mpp("10.0.0.0/8"))
	if pt3.Size() != 0 || pt3.root4 != nil || pt.Size() != 1 {
		t.Fatal("DeletePersist of the last prefix")
	}
	pt4, _, _ := pt2.ModifyPersist(mpp("2001:db8::/32"), func(int, bool) (int, Op) { return 0, OpDelete })
	if pt4.Size() != 0 || pt4.root6 != nil || pt2.Size() != 1 {
		t.Fatal("ModifyPersist delete of the last prefix")
	}
}

// TestTableModifyPersistShared: the callback gets the stored value itself,
// not a copy, even if T has a Clone method. A change of an explicit copy
// made in the callback leaves the receiver unchanged. An invalid Op panics.
func TestTableModifyPersistShared(t *testing.T) {
	t.Parallel()
	tbl := new(Table[routeVal])
	hops := []string{"a"}
	tbl.Insert(mpp("10.0.0.0/8"), routeVal{&hops})

	// the callback gets the stored value itself, even if T has a Clone method
	tbl.ModifyPersist(mpp("10.0.0.0/8"), func(old routeVal, _ bool) (routeVal, Op) {
		if old.hops != &hops {
			t.Error("callback got a copy, want the shared value")
		}
		return old, OpKeep
	})

	// changing an explicit copy leaves the receiver unchanged
	pt, v, ok := tbl.ModifyPersist(mpp("10.0.0.0/8"), func(old routeVal, found bool) (routeVal, Op) {
		r := old.Clone()
		(*r.hops)[0] = "b"
		return r, OpStore
	})
	if hops[0] != "a" {
		t.Fatal("callback changed the value of the receiver")
	}
	if !ok || (*v.hops)[0] != "b" {
		t.Fatal("new value not stored")
	}
	if got, _ := pt.Get(mpp("10.0.0.0/8")); (*got.hops)[0] != "b" {
		t.Fatal("new version has the wrong value")
	}

	defer func() {
		if recover() == nil {
			t.Error("invalid Op did not panic")
		}
	}()
	tbl.ModifyPersist(mpp("10.0.0.0/8"), func(old routeVal, _ bool) (routeVal, Op) { return old, Op(9) })
}

// TestTablePersistConcurrent is the use case of the persistent updates:
// one writer publishes new versions with atomic.Pointer, readers look up
// concurrently without locks. Run with -race: any change to a version
// that readers may still hold is reported as a data race.
func TestTablePersistConcurrent(t *testing.T) {
	t.Parallel()
	// a fresh slice, appending to tier1.routes4()[:n] would overwrite the
	// shared test data behind it
	routes := append(append([]netip.Prefix{}, tier1.routes4()[:5_000]...), tier1.routes6()[:2_000]...)
	probes := append(append([]netip.Addr{}, tier1.matchIP4()...), tier1.matchIP6()...)

	var current atomic.Pointer[Table[int]]
	current.Store(new(Table[int]))

	var wg sync.WaitGroup
	done := make(chan struct{})

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-done:
					return
				default:
				}
				tbl := current.Load()
				tbl.Lookup(probes[i%len(probes)])
				tbl.Contains(probes[(i+7)%len(probes)])
			}
		}()
	}

	// the writer: insert all, then update and delete half of them
	for i, pfx := range routes {
		current.Store(current.Load().InsertPersist(pfx, i))
	}
	for i, pfx := range routes {
		tbl := current.Load()
		if i%2 == 0 {
			current.Store(tbl.DeletePersist(pfx))
		} else {
			next, _, _ := tbl.ModifyPersist(pfx, func(v int, _ bool) (int, Op) { return -v, OpStore })
			current.Store(next)
		}
	}
	close(done)
	wg.Wait()

	if got, want := current.Load().Size(), len(routes)/2; got != want {
		t.Fatalf("final size %d, want %d", got, want)
	}
}
