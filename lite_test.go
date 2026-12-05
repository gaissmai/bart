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

// TestLiteRandom runs random operations on Lite against a set model,
// covering all wrapper methods: in place, persistent and in a transaction.
func TestLiteRandom(t *testing.T) {
	t.Parallel()
	for seed := range uint64(10) {
		prng := rand.New(rand.NewPCG(seed, 131))
		lite := new(Lite)
		model := map[netip.Prefix]int{} // value unused, for the shared helpers

		check := func(where string) {
			t.Helper()
			if lite.Size() != len(model) {
				t.Fatalf("seed %d %s: Size %d, want %d", seed, where, lite.Size(), len(model))
			}
			n4 := 0
			for p := range model {
				if p.Addr().Is4() {
					n4++
				}
			}
			if lite.Size4() != n4 || lite.Size6() != len(model)-n4 {
				t.Fatalf("seed %d %s: Size4/Size6 wrong", seed, where)
			}
			for range 100 {
				ip := clusterAddr(prng, prng.IntN(2) == 0)
				_, want := modelLookup(model, ip)
				if lite.Contains(ip) != want || lite.Lookup(ip) != want {
					t.Fatalf("seed %d %s: Contains(%v) wrong", seed, where, ip)
				}
				q := clusterPfx(prng)
				wp, _, wok := modelLookupPrefix(model, q)
				if gp, gok := lite.LookupPrefixLPM(q); gp != wp || gok != wok || lite.LookupPrefix(q) != wok {
					t.Fatalf("seed %d %s: LookupPrefixLPM(%v) = %v,%v, want %v,%v", seed, where, q, gp, gok, wp, wok)
				}
				if _, in := model[q]; lite.Get(q) != in {
					t.Fatalf("seed %d %s: Get(%v) wrong", seed, where, q)
				}
				if lite.OverlapsPrefix(q) != modelOverlapsPrefix(model, q) {
					t.Fatalf("seed %d %s: OverlapsPrefix(%v) wrong", seed, where, q)
				}
				var wantSup, wantSub []netip.Prefix
				for _, e := range modelSupernets(model, q) {
					wantSup = append(wantSup, e.pfx)
				}
				for _, e := range modelSubnets(model, q) {
					wantSub = append(wantSub, e.pfx)
				}
				if got := slices.Collect(lite.Supernets(q)); !slices.Equal(got, wantSup) {
					t.Fatalf("seed %d %s: Supernets(%v) wrong", seed, where, q)
				}
				if got := slices.Collect(lite.Subnets(q)); !slices.Equal(got, wantSub) {
					t.Fatalf("seed %d %s: Subnets(%v) wrong", seed, where, q)
				}
			}
			want := slices.SortedFunc(maps.Keys(model), cmpCIDR)
			if got := slices.Collect(lite.AllSorted()); !slices.Equal(got, want) {
				t.Fatalf("seed %d %s: AllSorted wrong", seed, where)
			}
			if got := slices.SortedFunc(lite.All(), cmpCIDR); !slices.Equal(got, want) {
				t.Fatalf("seed %d %s: All wrong", seed, where)
			}
		}

		// in place
		for i := range 300 {
			p := clusterPfx(prng)
			switch prng.IntN(3) {
			case 0:
				lite.Insert(p)
				model[p] = 0
			case 1:
				lite.Delete(p)
				delete(model, p)
			default:
				del := prng.IntN(2) == 0
				lite.Modify(p, func(bool) bool { return del })
				if del {
					delete(model, p)
				} else {
					model[p] = i
				}
			}
		}
		check("in place")

		// persistent: the receiver stays unchanged
		before := lite.Clone()
		next := lite
		nextModel := maps.Clone(model)
		for range 100 {
			p := clusterPfx(prng)
			switch prng.IntN(3) {
			case 0:
				next = next.InsertPersist(p)
				nextModel[p] = 0
			case 1:
				next = next.DeletePersist(p)
				delete(nextModel, p)
			default:
				del := prng.IntN(2) == 0
				next = next.ModifyPersist(p, func(bool) bool { return del })
				if del {
					delete(nextModel, p)
				} else {
					nextModel[p] = 0
				}
			}
		}
		if !lite.Equal(before) {
			t.Fatalf("seed %d: persistent updates changed the receiver", seed)
		}
		lite, model = next, nextModel
		check("persistent")

		// transaction
		tx := lite.Txn()
		txModel := maps.Clone(model)
		for range 200 {
			p := clusterPfx(prng)
			if prng.IntN(2) == 0 {
				tx.Insert(p)
				txModel[p] = 0
			} else {
				tx.Delete(p)
				delete(txModel, p)
			}
			if _, in := txModel[p]; tx.Get(p) != in {
				t.Fatalf("seed %d: tx.Get(%v) wrong", seed, p)
			}
			ip := clusterAddr(prng, prng.IntN(2) == 0)
			if _, want := modelLookup(txModel, ip); tx.Contains(ip) != want {
				t.Fatalf("seed %d: tx.Contains(%v) wrong", seed, ip)
			}
		}
		if tx.Size() != len(txModel) {
			t.Fatalf("seed %d: tx.Size wrong", seed)
		}
		committed := tx.Commit()
		check("before commit is unchanged")
		lite, model = committed, txModel
		check("transaction")

		// union, overlaps, equal
		other := new(Lite)
		otherModel := map[netip.Prefix]int{}
		for range 50 {
			p := clusterPfx(prng)
			other.Insert(p)
			otherModel[p] = 0
		}
		if got, want := lite.Overlaps(other), modelOverlaps(model, otherModel); got != want {
			t.Fatalf("seed %d: Overlaps = %v, want %v", seed, got, want)
		}
		u := lite.UnionPersist(other)
		lite.Union(other)
		maps.Copy(model, otherModel)
		if !u.Equal(lite) {
			t.Fatalf("seed %d: Union and UnionPersist differ", seed)
		}
		check("union")
	}
}

// TestLiteModifyPersistNoop: ModifyPersist returns the receiver if nothing
// changes, without copying.
func TestLiteModifyPersistNoop(t *testing.T) {
	t.Parallel()
	lite := new(Lite)
	lite.Insert(mpp("10.0.0.0/8"))
	if lite.ModifyPersist(mpp("10.0.0.0/8"), func(bool) bool { return false }) != lite {
		t.Error("existing prefix kept: a copy was made")
	}
	if lite.ModifyPersist(mpp("11.0.0.0/8"), func(bool) bool { return true }) != lite {
		t.Error("missing prefix deleted: a copy was made")
	}
	if lite.InsertPersist(netip.Prefix{}) != lite || lite.DeletePersist(mpp("11.0.0.0/8")) != lite {
		t.Error("no-op persistent update made a copy")
	}
}

// TestLiteAggregateShared: Aggregate builds a new trie, a table sharing
// nodes with the receiver stays unchanged.
func TestLiteAggregateShared(t *testing.T) {
	t.Parallel()
	lite := new(Lite)
	for _, s := range []string{"10.0.0.0/8", "10.1.0.0/16", "192.168.0.0/25", "192.168.0.128/25"} {
		lite.Insert(mpp(s))
	}
	shared := lite.InsertPersist(mpp("172.16.0.0/12"))
	lite.Aggregate()

	if got := slices.Collect(lite.AllSorted()); !slices.Equal(got, []netip.Prefix{mpp("10.0.0.0/8"), mpp("192.168.0.0/24")}) {
		t.Fatalf("Aggregate: %v", got)
	}
	if shared.Size() != 5 {
		t.Fatalf("Aggregate changed a table sharing nodes: size %d", shared.Size())
	}
}
