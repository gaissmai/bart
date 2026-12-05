// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"iter"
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

// aggregateReference is the reference for Lite.Aggregate: the aggregated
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
// canonical CIDR order, see Lite.Aggregate. size is the number of prefixes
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
		shared := lite.InsertPersist(mpp("0.0.0.0/32")) // shares nodes with lite
		sharedDump := shared.tbl.dumpString()

		lite.Aggregate()

		if !lite.Equal(want) {
			t.Fatalf("seed %d: Aggregate differs from the reference:\n got %v\nwant %v",
				seed, slices.Collect(lite.AllSorted()), slices.Collect(want.AllSorted()))
		}
		if lite.tbl.dumpString() != want.tbl.dumpString() {
			t.Fatalf("seed %d: Aggregate: structure not canonical", seed)
		}
		if lite.Size() != want.Size() || lite.Size4() != want.Size4() {
			t.Fatalf("seed %d: Aggregate: size %d, want %d", seed, lite.Size(), want.Size())
		}
		if shared.tbl.dumpString() != sharedDump {
			t.Fatalf("seed %d: Aggregate changed a table sharing nodes", seed)
		}

		// idempotent, and nothing to do means no copy
		root4, root6 := lite.tbl.root4, lite.tbl.root6
		lite.Aggregate()
		if lite.tbl.root4 != root4 || lite.tbl.root6 != root6 {
			t.Fatalf("seed %d: second Aggregate changed the trie", seed)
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
	lite.Aggregate()
	if !lite.Equal(want) || lite.Size() != want.Size() {
		t.Fatalf("Aggregate on tier1: %d prefixes, reference %d", lite.Size(), want.Size())
	}
}
