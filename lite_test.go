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

// TestLiteRandom runs random operations on Lite against a set model,
// covering all wrapper methods: in place, persistent and in a transaction.
func TestLiteRandom(t *testing.T) {
	t.Parallel()
	for seed := range uint64(10) {
		prng := rand.New(rand.NewPCG(seed, 131))
		lite := new(Lite)
		model := golden.Table[int]{} // value unused, for the shared helpers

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
				ip := random.ClusterAddr(prng, prng.IntN(2) == 0)
				_, want := model.Lookup(ip)
				if lite.Contains(ip) != want || lite.Lookup(ip) != want {
					t.Fatalf("seed %d %s: Contains(%v) wrong", seed, where, ip)
				}
				q := clusterPfx(prng)
				wp, _, wok := model.LookupPrefixLPM(q)
				if gp, gok := lite.LookupPrefixLPM(q); gp != wp || gok != wok || lite.LookupPrefix(q) != wok {
					t.Fatalf("seed %d %s: LookupPrefixLPM(%v) = %v,%v, want %v,%v", seed, where, q, gp, gok, wp, wok)
				}
				if _, in := model[q]; lite.Get(q) != in {
					t.Fatalf("seed %d %s: Get(%v) wrong", seed, where, q)
				}
				if lite.OverlapsPrefix(q) != model.OverlapsPrefix(q) {
					t.Fatalf("seed %d %s: OverlapsPrefix(%v) wrong", seed, where, q)
				}
				wantSup, wantSub := model.Supernets(q), model.Subnets(q)
				if got := slices.Collect(lite.Supernets(q)); !slices.Equal(got, wantSup) {
					t.Fatalf("seed %d %s: Supernets(%v) wrong", seed, where, q)
				}
				if got := slices.Collect(lite.Subnets(q)); !slices.Equal(got, wantSub) {
					t.Fatalf("seed %d %s: Subnets(%v) wrong", seed, where, q)
				}
			}
			want := slices.SortedFunc(maps.Keys(model), golden.CmpPrefix)
			if got := slices.Collect(lite.AllSorted()); !slices.Equal(got, want) {
				t.Fatalf("seed %d %s: AllSorted wrong", seed, where)
			}
			if got := slices.SortedFunc(lite.All(), golden.CmpPrefix); !slices.Equal(got, want) {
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
			ip := random.ClusterAddr(prng, prng.IntN(2) == 0)
			if _, want := txModel.Lookup(ip); tx.Contains(ip) != want {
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
		otherModel := golden.Table[int]{}
		for range 50 {
			p := clusterPfx(prng)
			other.Insert(p)
			otherModel[p] = 0
		}
		if got, want := lite.Overlaps(other), model.Overlaps(otherModel); got != want {
			t.Fatalf("seed %d: Overlaps = %v, want %v", seed, got, want)
		}
		// in place Union on an independent clone: lite shares its nodes
		// with older versions, and u shares them with lite
		u := lite.UnionPersist(other)
		c := lite.Clone()
		c.Union(other)
		check("UnionPersist leaves the receiver unchanged")
		if !u.Equal(c) {
			t.Fatalf("seed %d: Union and UnionPersist differ", seed)
		}
		lite = u
		maps.Copy(model, otherModel)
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

func TestLiteNilReceiver(t *testing.T) {
	t.Parallel()

	ip4 := mpa("127.0.0.1")
	ip6 := mpa("::1")

	pfx4 := mpp("127.0.0.0/8")
	pfx6 := mpp("::1/128")

	var tbl1 *Lite = nil

	t.Run("mustPanic", func(t *testing.T) {
		t.Parallel()

		mustPanic(t, "Size", func() { tbl1.Size() })
		mustPanic(t, "Size4", func() { tbl1.Size4() })
		mustPanic(t, "Size6", func() { tbl1.Size6() })

		mustPanic(t, "Get", func() { tbl1.Get(pfx4) })
		mustPanic(t, "Insert", func() { tbl1.Insert(pfx4) })
		mustPanic(t, "InsertPersist", func() { tbl1.InsertPersist(pfx4) })
		mustPanic(t, "Delete", func() { tbl1.Delete(pfx4) })
		mustPanic(t, "DeletePersist", func() { tbl1.DeletePersist(pfx4) })
		mustPanic(t, "Modify", func() { tbl1.Modify(pfx4, nil) })
		mustPanic(t, "ModifyPersist", func() { tbl1.ModifyPersist(pfx4, nil) })
		mustPanic(t, "Contains", func() { tbl1.Contains(ip4) })
		mustPanic(t, "Lookup", func() { tbl1.Lookup(ip6) })
		mustPanic(t, "LookupPrefix", func() { tbl1.LookupPrefix(pfx4) })
		mustPanic(t, "LookupPrefixLPM", func() { tbl1.LookupPrefixLPM(pfx4) })
		mustPanic(t, "AggregatePersist", func() { tbl1.AggregatePersist() })
		mustPanic(t, "Clone", func() { tbl1.Clone() })
		mustPanic(t, "Union", func() { tbl1.Union(nil) })
		mustPanic(t, "UnionPersist", func() { tbl1.UnionPersist(nil) })
		mustPanic(t, "Overlaps", func() { tbl1.Overlaps(nil) })
		mustPanic(t, "Overlaps4", func() { tbl1.Overlaps4(nil) })
		mustPanic(t, "Overlaps6", func() { tbl1.Overlaps6(nil) })
		mustPanic(t, "OverlapsPrefix", func() { tbl1.OverlapsPrefix(pfx4) })
		mustPanic(t, "OverlapsPrefix", func() { tbl1.OverlapsPrefix(pfx6) })
		mustPanic(t, "Equal", func() { tbl1.Equal(nil) })
		mustPanic(t, "Fprint", func() { tbl1.Fprint(nil) })

		mustPanicRangeOverFunc[any](t, "All", tbl1.All)
		mustPanicRangeOverFunc[any](t, "All4", tbl1.All4)
		mustPanicRangeOverFunc[any](t, "All6", tbl1.All6)
		mustPanicRangeOverFunc[any](t, "AllSorted", tbl1.AllSorted)
		mustPanicRangeOverFunc[any](t, "AllSorted4", tbl1.AllSorted4)
		mustPanicRangeOverFunc[any](t, "AllSorted6", tbl1.AllSorted6)
		mustPanicRangeOverFunc[any](t, "Subnets", tbl1.Subnets)
		mustPanicRangeOverFunc[any](t, "Supernets", tbl1.Supernets)
	})
}

func TestLiteInvalidPrefix(t *testing.T) {
	t.Parallel()

	tbl1 := new(Lite)
	tbl2 := new(Lite)

	var zeroIP netip.Addr
	var zeroPfx netip.Prefix

	noPanic(t, "All", func() { tbl1.All() })
	noPanic(t, "All4", func() { tbl1.All4() })
	noPanic(t, "All6", func() { tbl1.All6() })
	noPanic(t, "AllSorted", func() { tbl1.AllSorted() })
	noPanic(t, "AllSorted4", func() { tbl1.AllSorted4() })
	noPanic(t, "AllSorted6", func() { tbl1.AllSorted6() })
	noPanic(t, "Clone", func() { tbl1.Clone() })
	noPanic(t, "Contains", func() { tbl1.Contains(zeroIP) })
	noPanic(t, "Delete", func() { tbl1.Delete(zeroPfx) })
	noPanic(t, "DeletePersist", func() { tbl1.DeletePersist(zeroPfx) })
	noPanic(t, "Equal", func() { tbl1.Equal(tbl2) })
	noPanic(t, "Fprint", func() { tbl1.Fprint(nil) })
	noPanic(t, "Get", func() { tbl1.Get(zeroPfx) })
	noPanic(t, "Insert", func() { tbl1.Insert(zeroPfx) })
	noPanic(t, "InsertPersist", func() { tbl1.InsertPersist(zeroPfx) })
	noPanic(t, "Lookup", func() { tbl1.Lookup(zeroIP) })
	noPanic(t, "LookupPrefix", func() { tbl1.LookupPrefix(zeroPfx) })
	noPanic(t, "LookupPrefixLPM", func() { tbl1.LookupPrefixLPM(zeroPfx) })
	noPanic(t, "Modify", func() { tbl1.Modify(zeroPfx, nil) })
	noPanic(t, "ModifyPersist", func() { tbl1.ModifyPersist(zeroPfx, nil) })
	noPanic(t, "Overlaps", func() { tbl1.Overlaps(tbl2) })
	noPanic(t, "Overlaps4", func() { tbl1.Overlaps4(tbl2) })
	noPanic(t, "Overlaps6", func() { tbl1.Overlaps6(tbl2) })
	noPanic(t, "OverlapsPrefix", func() { tbl1.OverlapsPrefix(zeroPfx) })
	noPanic(t, "Size", func() { tbl1.Size() })
	noPanic(t, "Size4", func() { tbl1.Size4() })
	noPanic(t, "Size6", func() { tbl1.Size6() })
	noPanic(t, "Subnets", func() { tbl1.Subnets(zeroPfx) })
	noPanic(t, "Supernets", func() { tbl1.Supernets(zeroPfx) })
	noPanic(t, "Union", func() { tbl1.Union(tbl2) })
	noPanic(t, "UnionPersist", func() { tbl1.UnionPersist(tbl2) })
}

func TestLiteIteratorsEarlyExit(t *testing.T) {
	t.Parallel()

	tbl := new(Lite)
	tbl.Insert(mpp("10.0.0.0/8"))
	tbl.Insert(mpp("10.20.0.0/16"))
	tbl.Insert(mpp("2001:db8::/32"))

	// Test All early exit
	count := 0
	for range tbl.All() {
		count++
		break // early exit
	}
	if count != 1 {
		t.Errorf("expected 1, got %d", count)
	}

	// Test AllSorted early exit
	count = 0
	for range tbl.AllSorted() {
		count++
		break // early exit
	}
	if count != 1 {
		t.Errorf("expected 1, got %d", count)
	}

	// Test Subnets early exit
	count = 0
	for range tbl.Subnets(mpp("10.0.0.0/8")) {
		count++
		break
	}
	if count != 1 {
		t.Errorf("expected 1, got %d", count)
	}

	// Test Supernets early exit
	count = 0
	for range tbl.Supernets(mpp("10.20.0.0/16")) {
		count++
		break
	}
	if count != 1 {
		t.Errorf("expected 1, got %d", count)
	}
}

// The following tests cover the wrapper methods of Lite that adapt the
// signatures of Table[struct{}]: the callback of Modify and ModifyPersist,
// and the early return of UnionPersist.

func TestLiteWrapperModify(t *testing.T) {
	t.Parallel()

	pfx := mpp("10.0.0.0/8")

	tests := []struct {
		name     string
		inTable  bool // the prefix is in the table before
		del      bool // the return value of the callback
		wantIn   bool // the prefix is in the table afterwards
		wantSize int
	}{
		{"no-op: not in the table, callback returns true", false, true, false, 0},
		{"insert: not in the table, callback returns false", false, false, true, 1},
		{"update: in the table, callback returns false", true, false, true, 1},
		{"delete: in the table, callback returns true", true, true, false, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			newTable := func() *Lite {
				l := new(Lite)
				if tt.inTable {
					l.Insert(pfx)
				}

				return l
			}

			// the callback is called once, with the information if the prefix is in the table
			var calls []bool

			cb := func(exists bool) (del bool) {
				calls = append(calls, exists)
				return tt.del
			}

			wantCalls := []bool{tt.inTable}

			// Modify
			l := newTable()
			l.Modify(pfx, cb)

			if !slices.Equal(calls, wantCalls) {
				t.Errorf("Modify: callback calls = %v, want %v", calls, wantCalls)
			}

			if got := l.Get(pfx); got != tt.wantIn {
				t.Errorf("Modify: Get(%s) = %v, want %v", pfx, got, tt.wantIn)
			}

			if got := l.Size(); got != tt.wantSize {
				t.Errorf("Modify: Size() = %d, want %d", got, tt.wantSize)
			}

			// ModifyPersist, the result is the same and the receiver is unchanged
			calls = nil
			orig := newTable()
			res := orig.ModifyPersist(pfx, cb)

			if !slices.Equal(calls, wantCalls) {
				t.Errorf("ModifyPersist: callback calls = %v, want %v", calls, wantCalls)
			}

			if got := res.Get(pfx); got != tt.wantIn {
				t.Errorf("ModifyPersist: Get(%s) = %v, want %v", pfx, got, tt.wantIn)
			}

			if got := res.Size(); got != tt.wantSize {
				t.Errorf("ModifyPersist: Size() = %d, want %d", got, tt.wantSize)
			}

			wantOrigSize := 0
			if tt.inTable {
				wantOrigSize = 1
			}

			if got := orig.Get(pfx); got != tt.inTable || orig.Size() != wantOrigSize {
				t.Errorf("ModifyPersist modified the receiver: Get(%s) = %v, Size() = %d", pfx, got, orig.Size())
			}
		})
	}
}

func TestLiteWrapperModifyInvalidPrefix(t *testing.T) {
	t.Parallel()

	cb := func(bool) bool {
		t.Error("the callback must not be called for an invalid prefix")
		return false
	}

	l := new(Lite)
	l.Insert(mpp("10.0.0.0/8"))

	l.Modify(netip.Prefix{}, cb)

	if l.Size() != 1 {
		t.Errorf("Modify with an invalid prefix changed the table, Size() = %d", l.Size())
	}

	if res := l.ModifyPersist(netip.Prefix{}, cb); res.Size() != 1 {
		t.Errorf("ModifyPersist with an invalid prefix changed the table, Size() = %d", res.Size())
	}
}

// TestLiteWrapperModifyCanonicalizes tests that the prefix is masked before
// the operation, 10.1.2.3/8 is the prefix 10.0.0.0/8.
func TestLiteWrapperModifyCanonicalizes(t *testing.T) {
	t.Parallel()

	unmasked := netip.MustParsePrefix("10.1.2.3/8")
	insert := func(bool) bool { return false }

	l := new(Lite)
	l.Modify(unmasked, insert)

	if !l.Get(mpp("10.0.0.0/8")) {
		t.Error("Modify did not insert the canonical prefix 10.0.0.0/8")
	}

	if res := new(Lite).ModifyPersist(unmasked, insert); !res.Get(mpp("10.0.0.0/8")) {
		t.Error("ModifyPersist did not insert the canonical prefix 10.0.0.0/8")
	}
}

// TestLiteWrapperUnionPersist tests UnionPersist with an empty table, with the
// table itself and with a table with prefixes. The receiver stays unchanged.
func TestLiteWrapperUnionPersist(t *testing.T) {
	t.Parallel()

	recv := []netip.Prefix{mpp("10.0.0.0/8"), mpp("2001:db8::/32")}

	tests := []struct {
		name  string
		other func(a *Lite) *Lite
		want  []netip.Prefix
	}{
		{"empty other table", func(*Lite) *Lite { return new(Lite) }, recv},
		{"the receiver itself", func(a *Lite) *Lite { return a }, recv},
		{
			"other table with prefixes",
			func(*Lite) *Lite {
				o := new(Lite)
				o.Insert(mpp("192.168.0.0/16"))

				return o
			},
			[]netip.Prefix{mpp("10.0.0.0/8"), mpp("192.168.0.0/16"), mpp("2001:db8::/32")},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := new(Lite)
			for _, pfx := range recv {
				a.Insert(pfx)
			}

			res := a.UnionPersist(tt.other(a))

			if got := slices.Collect(res.AllSorted()); !slices.Equal(got, tt.want) {
				t.Errorf("UnionPersist: prefixes = %v, want %v", got, tt.want)
			}

			if got := slices.Collect(a.AllSorted()); !slices.Equal(got, recv) {
				t.Errorf("UnionPersist modified the receiver: prefixes = %v, want %v", got, recv)
			}
		})
	}
}
