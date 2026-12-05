// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"testing"
)

// modelLookupPrefix is the reference for LookupPrefixLPM: the longest
// prefix in the model that covers the whole prefix pfx.
func modelLookupPrefix(model map[netip.Prefix]int, pfx netip.Prefix) (lpm netip.Prefix, val int, ok bool) {
	pfx = pfx.Masked()
	best := -1
	for p, v := range model {
		if p.Bits() <= pfx.Bits() && p.Contains(pfx.Addr()) && p.Bits() > best {
			best, lpm, val, ok = p.Bits(), p, v, true
		}
	}
	return lpm, val, ok
}

// checkLookupPrefix compares LookupPrefix and LookupPrefixLPM with the
// model for pfx.
func checkLookupPrefix(t *testing.T, tbl *Table[int], model map[netip.Prefix]int, pfx netip.Prefix) {
	t.Helper()
	wp, wv, wok := modelLookupPrefix(model, pfx)
	if gp, gv, gok := tbl.LookupPrefixLPM(pfx); gp != wp || gv != wv || gok != wok {
		t.Fatalf("LookupPrefixLPM(%v) = %v,%d,%v, want %v,%d,%v", pfx, gp, gv, gok, wp, wv, wok)
	}
	if gv, gok := tbl.LookupPrefix(pfx); gv != wv || gok != wok {
		t.Fatalf("LookupPrefix(%v) = %d,%v, want %d,%v", pfx, gv, gok, wv, wok)
	}
}

// TestTableLookupPrefixRandom: clustered prefixes create many jumps, the
// queries are random prefixes, the stored ones, and sub- and supernets of
// stored ones, all against the model.
func TestTableLookupPrefixRandom(t *testing.T) {
	t.Parallel()
	seeds := uint64(20)
	if testing.Short() {
		seeds = 4
	}
	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 66))
		tbl := new(Table[int])
		model := map[netip.Prefix]int{}
		var stored []netip.Prefix

		for i := range 300 {
			pfx := clusterPfx(prng)
			tbl.Insert(pfx, i)
			model[pfx] = i
			stored = append(stored, pfx)
		}
		// some deletes, so that merges and released skips are covered too
		for _, pfx := range stored[:100] {
			tbl.Delete(pfx)
			delete(model, pfx)
		}

		for range 2000 {
			checkLookupPrefix(t, tbl, model, clusterPfx(prng))
		}
		for _, pfx := range stored {
			checkLookupPrefix(t, tbl, model, pfx)

			// every shorter and longer length of the stored prefix
			for bits := range pfx.Addr().BitLen() + 1 {
				q, _ := pfx.Addr().Prefix(bits)
				checkLookupPrefix(t, tbl, model, q)
			}
		}
	}
}

// TestTableLookupPrefixAgainstLegacy: real routes, Table must give the same
// answers as legacyTable.
func TestTableLookupPrefixAgainstLegacy(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)
	if testing.Short() {
		routes = append(append([]netip.Prefix{}, tier1.routes4()[:50_000]...), tier1.routes6()[:20_000]...)
	}

	t1, t2 := new(legacyTable[int]), new(Table[int])
	for i, pfx := range routes {
		t1.Insert(pfx, i)
		t2.Insert(pfx, i)
	}

	prng := rand.New(rand.NewPCG(6, 6))
	for range 100_000 {
		// a stored route with a random length: longer gives subnets,
		// shorter supernets of the route
		r := routes[prng.IntN(len(routes))]
		q, _ := randomAddrIn(prng, r).Prefix(prng.IntN(r.Addr().BitLen() + 1))

		wp, wv, wok := t1.LookupPrefixLPM(q)
		if gp, gv, gok := t2.LookupPrefixLPM(q); gp != wp || gv != wv || gok != wok {
			t.Fatalf("LookupPrefixLPM(%v) = %v,%d,%v, legacy: %v,%d,%v", q, gp, gv, gok, wp, wv, wok)
		}
		if gv, gok := t2.LookupPrefix(q); gv != wv || gok != wok {
			t.Fatalf("LookupPrefix(%v) = %d,%v, legacy: %d,%v", q, gv, gok, wv, wok)
		}
	}
}

// TestTableLookupPrefixMapped: IPv4-mapped IPv6 routes, with long common
// paths below ::ffff:0:0/96.
func TestTableLookupPrefixMapped(t *testing.T) {
	t.Parallel()
	routes := mapRoutes4in6(tier1.routes4()[:20_000])
	tbl := new(Table[int])
	model := map[netip.Prefix]int{}
	for i, pfx := range routes {
		tbl.Insert(pfx, i)
		model[pfx] = i
	}
	t1 := new(legacyTable[int])
	for p, v := range model {
		t1.Insert(p, v)
	}

	prng := rand.New(rand.NewPCG(7, 7))
	for range 20_000 {
		r := routes[prng.IntN(len(routes))]
		q, _ := randomAddrIn(prng, r).Prefix(prng.IntN(129))
		wp, wv, wok := t1.LookupPrefixLPM(q)
		if gp, gv, gok := tbl.LookupPrefixLPM(q); gp != wp || gv != wv || gok != wok {
			t.Fatalf("LookupPrefixLPM(%v) = %v,%d,%v, want %v,%d,%v", q, gp, gv, gok, wp, wv, wok)
		}
	}
}

func TestTableLookupPrefixEdgeCases(t *testing.T) {
	t.Parallel()

	// empty and zero value
	var empty Table[int]
	if _, _, ok := empty.LookupPrefixLPM(mpp("10.0.0.0/8")); ok {
		t.Fatal("empty table: found something")
	}
	if _, ok := empty.LookupPrefix(mpp("::/0")); ok {
		t.Fatal("empty table: found something")
	}

	tbl := new(Table[int])
	model := map[netip.Prefix]int{}
	for i, s := range []string{
		"0.0.0.0/0",
		"10.0.0.0/8",     // fringe
		"10.1.0.0/16",    // fringe
		"10.1.2.0/23",    // table prefix
		"10.1.2.128/25",  // table prefix
		"192.168.1.1/32", // leaf, full length
		"172.16.0.0/12",  // leaf
		"2001:db8::/32",
		// two prefixes deep below 2001:db8:1:2::/64, they form a jump
		// from depth 4 down to their common node
		"2001:db8:1:2:3::/80",
		"2001:db8:1:2:4::/80",
		"2001:db8:1:2:3:4:5:6/128",
	} {
		pfx := mpp(s)
		tbl.Insert(pfx, i)
		model[pfx] = i
	}

	for _, s := range []string{
		"0.0.0.0/0",         // the default route itself
		"10.0.0.0/8",        // fringe, exact
		"10.0.0.0/7",        // shorter than any but the default route
		"10.1.0.0/16",       // fringe, exact
		"10.1.2.0/24",       // inside the /23
		"10.1.2.0/23",       // table prefix, exact
		"10.1.2.0/22",       // only the /16 covers it
		"10.1.2.200/32",     // below the /25
		"10.1.2.128/25",     // table prefix, exact
		"10.1.2.128/24",     // unmasked input, = 10.1.2.0/24
		"192.168.1.1/32",    // leaf, exact
		"192.168.1.0/24",    // shorter than the leaf
		"172.16.1.0/24",     // below the leaf
		"172.0.0.0/8",       // shorter than the leaf
		"11.0.0.0/8",        // only the default route
		"2001:db8::/32",     // exact
		"2001:db8:1::/48",   // above the jump target: not taken
		"2001:db8:1:2::/64", // at the jump source
		"2001:db8:1:2::/72", // between source and target
		"2001:db8:1:2:3::/80",
		"2001:db8:1:2:3::/96",
		"2001:db8:1:2:3:4:5:6/128",
		"2001:db8:1:2:3:4:5:7/128",
		"2001:db8:1:2:5::/80", // jump does not cover it
		"2001:db9::/32",       // nothing
		"::/0",                // nothing, no IPv6 default route
	} {
		checkLookupPrefix(t, tbl, model, netip.MustParsePrefix(s))
	}

	// invalid prefix
	if _, _, ok := tbl.LookupPrefixLPM(netip.Prefix{}); ok {
		t.Fatal("invalid prefix: found something")
	}
}

func TestTableLookupPrefixAllocs(t *testing.T) {
	tbl := new(Table[int])
	for i, pfx := range tier1.routes4()[:10_000] {
		tbl.Insert(pfx, i)
	}
	q := mpp("10.1.2.0/24")
	if a := testing.AllocsPerRun(100, func() {
		tbl.LookupPrefix(q)
		tbl.LookupPrefixLPM(q)
	}); a != 0 {
		t.Errorf("LookupPrefix/LookupPrefixLPM: %v allocations, want 0", a)
	}
}
