// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"cmp"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"
)

// cmpCIDR is the canonical CIDR order of AllSorted and Subnets: IPv4
// before IPv6, then by address, for equal addresses the shorter first.
func cmpCIDR(a, b netip.Prefix) int {
	if c := a.Addr().Compare(b.Addr()); c != 0 {
		return c
	}
	return cmp.Compare(a.Bits(), b.Bits())
}

// pv is a prefix with its value, for comparing iterator results.
type pv struct {
	pfx netip.Prefix
	val int
}

func collect(seq func(func(netip.Prefix, int) bool)) []pv {
	var out []pv
	for p, v := range seq {
		out = append(out, pv{p, v})
	}
	return out
}

// modelSupernets: all stored prefixes covering the query, longest first.
func modelSupernets(model map[netip.Prefix]int, pfx netip.Prefix) []pv {
	pfx = pfx.Masked()
	var out []pv
	for p, v := range model {
		if p.Bits() <= pfx.Bits() && p.Contains(pfx.Addr()) {
			out = append(out, pv{p, v})
		}
	}
	slices.SortFunc(out, func(a, b pv) int { return cmp.Compare(b.pfx.Bits(), a.pfx.Bits()) })
	return out
}

// modelSubnets: all stored prefixes covered by the query, in CIDR order.
func modelSubnets(model map[netip.Prefix]int, pfx netip.Prefix) []pv {
	pfx = pfx.Masked()
	var out []pv
	for p, v := range model {
		if p.Bits() >= pfx.Bits() && pfx.Contains(p.Addr()) {
			out = append(out, pv{p, v})
		}
	}
	slices.SortFunc(out, func(a, b pv) int { return cmpCIDR(a.pfx, b.pfx) })
	return out
}

func checkSuperSub(t *testing.T, tbl *Table2[int], model map[netip.Prefix]int, pfx netip.Prefix) {
	t.Helper()
	if got, want := collect(tbl.Supernets(pfx)), modelSupernets(model, pfx); !slices.Equal(got, want) {
		t.Fatalf("Supernets(%v):\n got %v\nwant %v", pfx, got, want)
	}
	if got, want := collect(tbl.Subnets(pfx)), modelSubnets(model, pfx); !slices.Equal(got, want) {
		t.Fatalf("Subnets(%v):\n got %v\nwant %v", pfx, got, want)
	}
}

// TestTable2SuperSubRandom: clustered prefixes with many jumps against the
// model, for random queries and every length of the stored prefixes.
func TestTable2SuperSubRandom(t *testing.T) {
	t.Parallel()
	seeds := uint64(10)
	if testing.Short() {
		seeds = 2
	}
	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 77))
		tbl := new(Table2[int])
		model := map[netip.Prefix]int{}
		var stored []netip.Prefix
		for i := range 300 {
			pfx := clusterPfx(prng)
			tbl.Insert(pfx, i)
			model[pfx] = i
			stored = append(stored, pfx)
		}
		for _, pfx := range stored[:100] {
			tbl.Delete(pfx)
			delete(model, pfx)
		}

		for range 500 {
			checkSuperSub(t, tbl, model, clusterPfx(prng))
		}
		for _, pfx := range stored[100:150] {
			for bits := range pfx.Addr().BitLen() + 1 {
				q, _ := pfx.Addr().Prefix(bits)
				checkSuperSub(t, tbl, model, q)
			}
		}
		// the whole table
		checkSuperSub(t, tbl, model, mpp("0.0.0.0/0"))
		checkSuperSub(t, tbl, model, mpp("::/0"))
	}
}

// TestTable2SuperSubAgainstTable: real routes, same results as Table.
func TestTable2SuperSubAgainstTable(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()[:100_000]...), tier1.routes6()[:50_000]...)
	routes = append(routes, mapRoutes4in6(tier1.routes4()[:10_000])...)
	if testing.Short() {
		routes = routes[:20_000]
	}

	t1, t2 := new(Table[int]), new(Table2[int])
	for i, pfx := range routes {
		t1.Insert(pfx, i)
		t2.Insert(pfx, i)
	}

	prng := rand.New(rand.NewPCG(9, 9))
	for range 20_000 {
		r := routes[prng.IntN(len(routes))]
		// shorter queries make big subnet sets, keep most of them long
		bits := r.Bits() - prng.IntN(min(r.Bits(), 8)+1)
		if prng.IntN(4) == 0 {
			bits = prng.IntN(r.Addr().BitLen() + 1)
		}
		q, _ := randomAddrIn(prng, r).Prefix(bits)

		if got, want := collect(t2.Supernets(q)), collect(t1.Supernets(q)); !slices.Equal(got, want) {
			t.Fatalf("Supernets(%v):\n got %v\nwant %v", q, got, want)
		}
		if got, want := collect(t2.Subnets(q)), collect(t1.Subnets(q)); !slices.Equal(got, want) {
			t.Fatalf("Subnets(%v): %d results, Table %d", q, len(got), len(want))
		}
	}
}

func TestTable2SuperSubEdgeCases(t *testing.T) {
	t.Parallel()

	var empty Table2[int]
	for range empty.Supernets(mpp("10.0.0.0/8")) {
		t.Fatal("empty table: Supernets yields")
	}
	for range empty.Subnets(mpp("::/0")) {
		t.Fatal("empty table: Subnets yields")
	}

	tbl := new(Table2[int])
	model := map[netip.Prefix]int{}
	for i, s := range []string{
		"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/23", "10.1.2.128/25",
		"10.1.3.0/24", "10.2.0.0/16", "192.168.1.1/32", "172.16.0.0/12",
		// a jump from depth 4 to depth 9, see the dump in the LookupPrefix test
		"2001:db8::/32", "2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80", "2001:db8:1:2:3:4:5:6/128",
	} {
		pfx := mpp(s)
		tbl.Insert(pfx, i)
		model[pfx] = i
	}

	for _, s := range []string{
		"0.0.0.0/0", "10.0.0.0/8", "10.0.0.0/7", "10.1.0.0/16", "10.1.2.0/24",
		"10.1.2.0/23", "10.1.2.0/22", "10.1.2.200/32", "10.1.3.0/24", "10.1.0.0/15",
		"192.168.1.1/32", "192.168.1.0/24", "172.16.1.0/24", "172.0.0.0/8",
		"::/0", "2001:db8::/32", "2001:db8::/31",
		"2001:db8:1::/48",   // the jump goes past it, its target is inside
		"2001:db8:2::/48",   // the jump goes past it, its target is outside
		"2001:db8:1:2::/64", // at the jump source
		"2001:db8:1:2::/72", // the target itself
		"2001:db8:1:2:3::/80", "2001:db8:1:2:3::/96",
		"2001:db8:1:2:3:4:5:6/128", "2001:db8:1:2:5::/80",
	} {
		checkSuperSub(t, tbl, model, netip.MustParsePrefix(s))
	}

	// invalid prefix
	for range tbl.Supernets(netip.Prefix{}) {
		t.Fatal("invalid prefix: Supernets yields")
	}
	for range tbl.Subnets(netip.Prefix{}) {
		t.Fatal("invalid prefix: Subnets yields")
	}

	// early break
	n := 0
	for range tbl.Supernets(mpp("10.1.2.128/25")) {
		n++
		break
	}
	for range tbl.Subnets(mpp("0.0.0.0/0")) {
		n++
		break
	}
	if n != 2 {
		t.Fatalf("early break: %d yields, want 2", n)
	}
}

func TestTable2SuperSubAllocs(t *testing.T) {
	tbl := new(Table2[int])
	for i, pfx := range tier1.routes4()[:10_000] {
		tbl.Insert(pfx, i)
	}
	q := mpp("10.0.0.0/8")
	if a := testing.AllocsPerRun(20, func() {
		for range tbl.Supernets(q) {
		}
		for range tbl.Subnets(q) {
		}
	}); a != 0 {
		t.Errorf("Supernets/Subnets: %v allocations, want 0", a)
	}
}

// modelOverlapsPrefix: any stored prefix shares an address with pfx.
func modelOverlapsPrefix(model map[netip.Prefix]int, pfx netip.Prefix) bool {
	for p := range model {
		if p.Overlaps(pfx) {
			return true
		}
	}
	return false
}

func TestTable2OverlapsPrefixRandom(t *testing.T) {
	t.Parallel()
	seeds := uint64(20)
	if testing.Short() {
		seeds = 4
	}
	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 88))
		tbl := new(Table2[int])
		model := map[netip.Prefix]int{}
		var stored []netip.Prefix
		// few prefixes, so that the answer is often false
		for i := range 40 {
			pfx := clusterPfx(prng)
			tbl.Insert(pfx, i)
			model[pfx] = i
			stored = append(stored, pfx)
		}
		for _, pfx := range stored[:10] {
			tbl.Delete(pfx)
			delete(model, pfx)
		}

		check := func(q netip.Prefix) {
			t.Helper()
			if got, want := tbl.OverlapsPrefix(q), modelOverlapsPrefix(model, q); got != want {
				t.Fatalf("seed %d: OverlapsPrefix(%v) = %v, want %v", seed, q, got, want)
			}
			// the definition: LookupPrefix finds or Subnets yields
			_, lp := tbl.LookupPrefix(q)
			sub := false
			for range tbl.Subnets(q) {
				sub = true
				break
			}
			if tbl.OverlapsPrefix(q) != (lp || sub) {
				t.Fatalf("seed %d: OverlapsPrefix(%v) != LookupPrefix || Subnets", seed, q)
			}
		}
		for range 2000 {
			check(clusterPfx(prng))
		}
		for _, pfx := range stored {
			for bits := range pfx.Addr().BitLen() + 1 {
				q, _ := pfx.Addr().Prefix(bits)
				check(q)
			}
		}
	}
}

func TestTable2OverlapsPrefixAgainstTable(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()[:100_000]...), tier1.routes6()[:50_000]...)
	routes = append(routes, mapRoutes4in6(tier1.routes4()[:10_000])...)
	t1, t2 := new(Table[int]), new(Table2[int])
	for i, pfx := range routes {
		t1.Insert(pfx, i)
		t2.Insert(pfx, i)
	}
	prng := rand.New(rand.NewPCG(11, 11))
	for range 100_000 {
		// random addresses and lengths, about as many misses as hits
		is4 := prng.IntN(2) == 0
		var q netip.Prefix
		if is4 {
			q, _ = netip.AddrFrom4([4]byte{byte(prng.Uint32()), byte(prng.Uint32()), byte(prng.Uint32()), byte(prng.Uint32())}).Prefix(prng.IntN(33))
		} else {
			r := routes[prng.IntN(len(routes))]
			q, _ = randomAddrIn(prng, r).Prefix(prng.IntN(129))
		}
		if got, want := t2.OverlapsPrefix(q), t1.OverlapsPrefix(q); got != want {
			t.Fatalf("OverlapsPrefix(%v) = %v, Table %v", q, got, want)
		}
	}
}

func TestTable2OverlapsPrefixEdgeCases(t *testing.T) {
	t.Parallel()
	var empty Table2[int]
	if empty.OverlapsPrefix(mpp("0.0.0.0/0")) {
		t.Fatal("empty table overlaps")
	}

	tbl := new(Table2[int])
	model := map[netip.Prefix]int{}
	for i, s := range []string{
		"10.1.0.0/16", "10.1.2.128/25", "192.168.1.1/32", "172.16.0.0/12",
		// the jump from depth 4 to depth 9
		"2001:db8::/32", "2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80",
		// a jump without any prefix above it: from the root to depth 9
		"2a00:1:2:3:4::/80", "2a00:1:2:3:5::/80",
	} {
		tbl.Insert(mpp(s), i)
		model[mpp(s)] = i
	}
	for _, s := range []string{
		"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/24", "10.1.2.0/25",
		"10.1.2.128/26", "10.2.0.0/16", "11.0.0.0/8", "192.168.1.0/24", "192.168.1.2/32",
		"172.16.1.0/24", "172.0.0.0/11", "172.32.0.0/11",
		"::/0", "2001:db8:1::/48", "2001:db8:2::/48", "2001:db8:1:2::/72",
		"2a00::/16",         // the jump target is inside
		"2a01::/16",         // disjoint
		"2a00:1:2:3::/64",   // past the stride of pfx, the target is inside
		"2a00:1:2:4::/64",   // the skipped octets differ
		"2a00:1:2:3:4::/96", // below a stored prefix
		"2a00:1:2:3:6::/80", // at the target, disjoint
	} {
		q := netip.MustParsePrefix(s)
		if got, want := tbl.OverlapsPrefix(q), modelOverlapsPrefix(model, q); got != want {
			t.Errorf("OverlapsPrefix(%v) = %v, want %v", q, got, want)
		}
	}
	if tbl.OverlapsPrefix(netip.Prefix{}) {
		t.Error("invalid prefix overlaps")
	}
}

func TestTable2All(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()[:50_000]...), tier1.routes6()[:20_000]...)
	tbl := new(Table2[int])
	model := map[netip.Prefix]int{}
	for i, pfx := range routes {
		tbl.Insert(pfx, i)
		model[pfx] = i
	}

	for name, seq := range map[string]func(func(netip.Prefix, int) bool){
		"All": tbl.All(), "All4": tbl.All4(), "All6": tbl.All6(),
	} {
		got := map[netip.Prefix]int{}
		for p, v := range seq {
			if _, dup := got[p]; dup {
				t.Fatalf("%s: %v twice", name, p)
			}
			got[p] = v
		}
		want := 0
		for p, v := range model {
			if name == "All4" && !p.Addr().Is4() || name == "All6" && p.Addr().Is4() {
				continue
			}
			want++
			if got[p] != v {
				t.Fatalf("%s: %v = %d, want %d", name, p, got[p], v)
			}
		}
		if len(got) != want {
			t.Fatalf("%s: %d prefixes, want %d", name, len(got), want)
		}
	}

	// All yields IPv4 first
	seen6 := false
	for p := range tbl.All() {
		if p.Addr().Is6() {
			seen6 = true
		} else if seen6 {
			t.Fatal("All: IPv4 after IPv6")
		}
	}

	// empty, early break, allocations
	var empty Table2[int]
	for range empty.All() {
		t.Fatal("empty table: All yields")
	}
	n := 0
	for range tbl.All() {
		n++
		if n == 3 {
			break
		}
	}
	if n != 3 {
		t.Fatalf("early break: %d", n)
	}
}

// TestTable2AllAllocs is not parallel: AllocsPerRun counts the allocations
// of the whole process, also those of tests running at the same time.
func TestTable2AllAllocs(t *testing.T) {
	tbl := new(Table2[int])
	for i, pfx := range tier1.routes4()[:10_000] {
		tbl.Insert(pfx, i)
	}
	if a := testing.AllocsPerRun(5, func() {
		for range tbl.All() {
		}
		tbl.OverlapsPrefix(mpp("10.0.0.0/8"))
	}); a != 0 {
		t.Errorf("All/OverlapsPrefix: %v allocations, want 0", a)
	}
}
