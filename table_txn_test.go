// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/random"
)

// TestTxnModifyReentrant: a change of the transaction in a Modify
// callback panics, reads are allowed. Without the check, an Insert in the
// callback on an empty transaction was lost: Modify stored with the
// position it had found before. After the panic the flag is reset.
func TestTxnModifyReentrant(t *testing.T) {
	t.Parallel()
	const want = "bart: Txn updated in a Modify callback"
	pfx, other := mpp("10.0.0.0/8"), mpp("192.168.0.0/16")

	updates := map[string]func(tx *Txn[int]){
		"Insert": func(tx *Txn[int]) { tx.Insert(other, 2) },
		"Delete": func(tx *Txn[int]) { tx.Delete(other) },
		"Modify": func(tx *Txn[int]) {
			tx.Modify(other, func(int, bool) (int, Op) { return 2, OpStore })
		},
		"Union":  func(tx *Txn[int]) { tx.Union(new(Table[int])) },
		"Commit": func(tx *Txn[int]) { tx.Commit() },
	}
	for name, update := range updates {
		tx := new(Table[int]).Txn()
		mustPanicWith(t, name, want, func() {
			tx.Modify(pfx, func(int, bool) (int, Op) {
				update(tx)
				return 1, OpStore
			})
		})
		if tx.Size() != 0 {
			t.Errorf("%s: size %d after the panic, want 0", name, tx.Size())
		}
		tx.Insert(pfx, 1) // usable again
		if got := tx.Commit(); got.Size() != 1 {
			t.Errorf("%s: committed size %d, want 1", name, got.Size())
		}
	}

	// reads in the callback are allowed
	base := new(Table[int])
	base.Insert(other, 2)
	tx := base.Txn()
	tx.Modify(pfx, func(int, bool) (int, Op) {
		if v, ok := tx.Get(other); !ok || v != 2 || tx.Size() != 1 || !tx.Contains(mpa("192.168.1.1")) {
			t.Error("read in the callback failed")
		}
		return 1, OpStore
	})
	if got := tx.Commit(); got.Size() != 2 {
		t.Errorf("committed size %d, want 2", got.Size())
	}
}

// TestTxnRandom runs random transactions against a model: the base table
// stays unchanged, reads in the transaction see its state, the committed
// table matches the model and is canonical.
func TestTxnRandom(t *testing.T) {
	t.Parallel()
	seeds := uint64(10)
	if testing.Short() {
		seeds = 2
	}

	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 55))
		tbl := new(Table[int])
		model := golden.Table[int]{}

		for round := range 5 {
			baseModel := maps.Clone(model)
			baseDump := tbl.dumpString()

			tx := tbl.Txn()
			for step := range 500 {
				pfx := clusterPfx(prng)
				switch prng.IntN(3) {
				case 0:
					tx.Insert(pfx, step)
					model[pfx] = step
				case 1:
					tx.Delete(pfx)
					delete(model, pfx)
				default:
					op := Op(prng.IntN(3))
					v, ok := tx.Modify(pfx, func(int, bool) (int, Op) { return step, op })
					switch op {
					case OpStore:
						model[pfx] = step
					case OpDelete:
						delete(model, pfx)
					}
					if wv, wok := model[pfx]; v != wv || ok != wok {
						t.Fatalf("seed %d round %d step %d: Modify = %d,%v, want %d,%v", seed, round, step, v, ok, wv, wok)
					}
				}

				// reads see the state of the transaction
				if step%50 == 0 {
					if tx.Size() != len(model) {
						t.Fatalf("seed %d round %d step %d: Size %d, want %d", seed, round, step, tx.Size(), len(model))
					}
					for range 50 {
						ip := random.ClusterAddr(prng, prng.IntN(2) == 0)
						wv, wok := model.Lookup(ip)
						if gv, gok := tx.Lookup(ip); gv != wv || gok != wok {
							t.Fatalf("seed %d round %d: tx.Lookup(%v) = %d,%v, want %d,%v", seed, round, ip, gv, gok, wv, wok)
						}
						if tx.Contains(ip) != wok {
							t.Fatalf("seed %d round %d: tx.Contains(%v) wrong", seed, round, ip)
						}
						q := clusterPfx(prng)
						wp, wv, wok := model.LookupPrefixLPM(q)
						if gp, gv, gok := tx.LookupPrefixLPM(q); gp != wp || gv != wv || gok != wok {
							t.Fatalf("seed %d round %d: tx.LookupPrefixLPM(%v) = %v,%d,%v, want %v,%d,%v", seed, round, q, gp, gv, gok, wp, wv, wok)
						}
						if gv, gok := tx.LookupPrefix(q); gv != wv || gok != wok {
							t.Fatalf("seed %d round %d: tx.LookupPrefix(%v) wrong", seed, round, q)
						}
					}
					if v, ok := tx.Get(pfx); v != model[pfx] || ok != (func() bool { _, k := model[pfx]; return k })() {
						t.Fatalf("seed %d round %d: tx.Get(%v) = %d,%v", seed, round, pfx, v, ok)
					}
				}
			}

			// the base is unchanged during the transaction
			if tbl.dumpString() != baseDump {
				t.Fatalf("seed %d round %d: transaction changed the base table", seed, round)
			}
			checkVersion(t, fmt.Sprintf("seed %d round %d base", seed, round), tbl, baseModel)

			next := tx.Commit()
			checkVersion(t, fmt.Sprintf("seed %d round %d commit", seed, round), next, model)

			fresh := new(Table[int])
			for p, v := range model {
				fresh.Insert(p, v)
			}
			if next.dumpString() != fresh.dumpString() {
				t.Fatalf("seed %d round %d: committed table not canonical", seed, round)
			}

			// the base still unchanged after the commit
			checkVersion(t, fmt.Sprintf("seed %d round %d base after commit", seed, round), tbl, baseModel)
			tbl = next
		}
	}
}

// TestTxnCopyPanics: a Txn copied by value panics on first use, original
// and copy would share writable nodes but count separately. The copy is
// made with reflect, go vet's copylocks check would report a plain one.
func TestTxnCopyPanics(t *testing.T) {
	t.Parallel()
	tx := new(Table[int]).Txn()
	tx.Insert(mpp("10.0.0.0/8"), 1)

	cp := new(Txn[int])
	reflect.ValueOf(cp).Elem().Set(reflect.ValueOf(tx).Elem())

	defer func() {
		if recover() == nil {
			t.Error("use of a copied Txn did not panic")
		}
	}()
	cp.Insert(mpp("10.1.0.0/16"), 2)
}

// TestTxnZeroValuePanics: a Txn or LiteTxn not created by Txn() panics
// with a message that says so, not with a nil pointer dereference.
func TestTxnZeroValuePanics(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fn   func()
		want string
	}{
		"Txn":     {func() { new(Txn[int]).Insert(mpp("10.0.0.0/8"), 1) }, "bart: Txn not created by Table.Txn, or copied by value"},
		"LiteTxn": {func() { new(LiteTxn).Insert(mpp("10.0.0.0/8")) }, "bart: LiteTxn not created by Lite.Txn"},
	} {
		func() {
			defer func() {
				if got := recover(); got != tc.want {
					t.Errorf("%s zero value: panic %v, want %q", name, got, tc.want)
				}
			}()
			tc.fn()
		}()
	}
}

func TestTxnUseAfterCommit(t *testing.T) {
	t.Parallel()
	tx := new(Table[int]).Txn()
	tx.Insert(mpp("10.0.0.0/8"), 1)
	tbl := tx.Commit()
	if tbl.Size() != 1 {
		t.Fatal("commit lost the insert")
	}

	for name, fn := range map[string]func(){
		"Insert":          func() { tx.Insert(mpp("10.1.0.0/16"), 2) },
		"Delete":          func() { tx.Delete(mpp("10.0.0.0/8")) },
		"Modify":          func() { tx.Modify(mpp("10.0.0.0/8"), func(v int, _ bool) (int, Op) { return v, OpKeep }) },
		"Get":             func() { tx.Get(mpp("10.0.0.0/8")) },
		"Lookup":          func() { tx.Lookup(mpa("10.0.0.1")) },
		"Contains":        func() { tx.Contains(mpa("10.0.0.1")) },
		"LookupPrefix":    func() { tx.LookupPrefix(mpp("10.0.0.0/8")) },
		"LookupPrefixLPM": func() { tx.LookupPrefixLPM(mpp("10.0.0.0/8")) },
		"Size":            func() { tx.Size() },
		"Commit":          func() { tx.Commit() },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s after Commit did not panic", name)
				}
			}()
			fn()
		}()
	}
	if tbl.Size() != 1 {
		t.Fatal("use after commit changed the committed table")
	}
}

// TestTxnBatchAllocs: a batch of updates in one transaction allocates far
// less than the same updates as single persistent operations.
func TestTxnBatchAllocs(t *testing.T) {
	tbl := new(Table[int])
	routes := tier1.routes4()
	for i, pfx := range routes {
		tbl.Insert(pfx, i)
	}
	batch := routes[1000:3000] // 2000 updates of existing prefixes

	persist := testing.AllocsPerRun(3, func() {
		pt := tbl
		for i, pfx := range batch {
			pt = pt.InsertPersist(pfx, -i)
		}
	})
	txn := testing.AllocsPerRun(3, func() {
		tx := tbl.Txn()
		for i, pfx := range batch {
			tx.Insert(pfx, -i)
		}
		tx.Commit()
	})
	t.Logf("2000 updates: %v allocations persistent, %v in one transaction", persist, txn)
	if txn*2 > persist {
		t.Errorf("transaction allocates %v, persistent %v: expected far less", txn, persist)
	}

	// reads in a transaction don't allocate
	tx := tbl.Txn()
	ip := tier1.matchIP4()[0]
	if a := testing.AllocsPerRun(100, func() { tx.Lookup(ip); tx.Contains(ip) }); a != 0 {
		t.Errorf("tx.Lookup/Contains: %v allocations, want 0", a)
	}
}

// TestTxnModifyShared: the Modify callback gets the value shared with the
// base table; changing an explicit copy leaves the base unchanged.
func TestTxnModifyShared(t *testing.T) {
	t.Parallel()
	tbl := new(Table[routeVal])
	hops := []string{"a"}
	tbl.Insert(mpp("10.0.0.0/8"), routeVal{&hops})

	tx := tbl.Txn()
	tx.Modify(mpp("10.0.0.0/8"), func(old routeVal, _ bool) (routeVal, Op) {
		if old.hops != &hops {
			t.Error("callback got a copy, want the shared value")
		}
		r := old.Clone()
		(*r.hops)[0] = "b"
		return r, OpStore
	})
	if hops[0] != "a" {
		t.Fatal("transaction changed a value of the base table")
	}
	next := tx.Commit()
	if v, _ := next.Get(mpp("10.0.0.0/8")); (*v.hops)[0] != "b" {
		t.Fatal("committed table has the wrong value")
	}
}

// TestTxnConcurrentReaders: readers use the published table while a
// transaction builds the next one. Run with -race.
func TestTxnConcurrentReaders(t *testing.T) {
	t.Parallel()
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
				tbl.Contains(probes[(i+3)%len(probes)])
			}
		}()
	}

	// batches of 500 updates, each published after its commit
	for start := 0; start < len(routes); start += 500 {
		tx := current.Load().Txn()
		for i, pfx := range routes[start:min(start+500, len(routes))] {
			tx.Insert(pfx, i)
		}
		current.Store(tx.Commit())
	}
	for start := 0; start < len(routes); start += 500 {
		tx := current.Load().Txn()
		for _, pfx := range routes[start:min(start+500, len(routes))] {
			tx.Delete(pfx)
		}
		current.Store(tx.Commit())
	}
	close(done)
	wg.Wait()

	if current.Load().Size() != 0 {
		t.Fatalf("final size %d, want 0", current.Load().Size())
	}
}
