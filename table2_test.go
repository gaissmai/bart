// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"testing"
)

func TestTable2ZeroValue(t *testing.T) {
	t.Parallel()
	var tbl Table2[int]

	if tbl.Size() != 0 || tbl.Size4() != 0 || tbl.Size6() != 0 {
		t.Fatal("zero value: size not 0")
	}
	for _, ip := range []netip.Addr{mpa("1.2.3.4"), mpa("2001:db8::1"), {}} {
		if tbl.Contains(ip) {
			t.Errorf("zero value: Contains(%v) = true", ip)
		}
		if _, ok := tbl.Lookup(ip); ok {
			t.Errorf("zero value: Lookup(%v) ok = true", ip)
		}
	}

	noPanic(t, "Delete on empty table", func() { tbl.Delete(mpp("10.0.0.0/8")) })
	noPanic(t, "Delete invalid prefix", func() { tbl.Delete(netip.Prefix{}) })
	noPanic(t, "Insert invalid prefix", func() { tbl.Insert(netip.Prefix{}, 1) })

	if tbl.Size() != 0 {
		t.Fatal("invalid prefixes must be ignored")
	}
}

func TestTable2Basics(t *testing.T) {
	t.Parallel()
	tbl := new(Table2[int])

	tbl.Insert(mpp("10.0.0.0/8"), 1)
	tbl.Insert(netip.MustParsePrefix("10.1.2.3/8"), 2) // canonicalized to 10.0.0.0/8, update
	tbl.Insert(mpp("2001:db8::1/128"), 3)
	tbl.Insert(mpp("2001:db8::2/128"), 4)

	if tbl.Size() != 3 || tbl.Size4() != 1 || tbl.Size6() != 2 {
		t.Fatalf("size: got %d/%d/%d, want 3/1/2", tbl.Size(), tbl.Size4(), tbl.Size6())
	}
	if v, ok := tbl.Lookup(mpa("10.9.9.9")); !ok || v != 2 {
		t.Errorf("Lookup(10.9.9.9) = %d,%v, want 2,true", v, ok)
	}
	if v, ok := tbl.Lookup(mpa("2001:db8::2%eth0")); !ok || v != 4 {
		t.Errorf("Lookup with zone = %d,%v, want 4,true", v, ok)
	}
	if tbl.Contains(mpa("2001:db8::3")) {
		t.Error("Contains(2001:db8::3) = true")
	}

	tbl.Delete(mpp("2001:db8::2/128"))
	tbl.Delete(mpp("2001:db8::2/128")) // twice, no-op
	if tbl.Size6() != 1 {
		t.Fatalf("Size6 after delete = %d, want 1", tbl.Size6())
	}

	// deleting everything releases the roots
	tbl.Delete(mpp("10.0.0.0/8"))
	tbl.Delete(mpp("2001:db8::1/128"))
	if tbl.Size() != 0 || tbl.root4 != nil || tbl.root6 != nil {
		t.Fatal("roots not released after deleting all prefixes")
	}

	// and the table is usable again
	tbl.Insert(mpp("0.0.0.0/0"), 5)
	if v, ok := tbl.Lookup(mpa("192.0.2.1")); !ok || v != 5 {
		t.Errorf("Lookup after reuse = %d,%v, want 5,true", v, ok)
	}
}

// TestTable2AgainstTable cross-checks Table2 with Table on the full tier1
// routing table, before and after deleting half of the prefixes.
func TestTable2AgainstTable(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)
	if testing.Short() {
		routes = routes[:len(routes)/20]
	}

	want, got := new(Table[int]), new(Table2[int])
	for i, pfx := range routes {
		want.Insert(pfx, i)
		got.Insert(pfx, i)
	}

	prng := rand.New(rand.NewPCG(1, 1))
	probes := append(append(append(append([]netip.Addr{},
		tier1.matchIP4()...), tier1.matchIP6()...), tier1.missIP4()...), tier1.missIP6()...)
	for range 50_000 {
		probes = append(probes, randomAddrIn(prng, routes[prng.IntN(len(routes))]))
	}

	compare := func(phase string) {
		t.Helper()
		if got.Size4() != want.Size4() || got.Size6() != want.Size6() {
			t.Fatalf("%s: size %d/%d, want %d/%d", phase, got.Size4(), got.Size6(), want.Size4(), want.Size6())
		}
		for _, ip := range probes {
			gv, gok := got.Lookup(ip)
			wv, wok := want.Lookup(ip)
			if gv != wv || gok != wok {
				t.Fatalf("%s: Lookup(%v) = %d,%v, want %d,%v", phase, ip, gv, gok, wv, wok)
			}
			if g, w := got.Contains(ip), want.Contains(ip); g != w {
				t.Fatalf("%s: Contains(%v) = %v, want %v", phase, ip, g, w)
			}
		}
	}

	compare("full table")

	for i, pfx := range routes {
		if i%2 == 0 {
			want.Delete(pfx)
			got.Delete(pfx)
		}
	}
	compare("half deleted")
}

// TestTable2WorstCase cross-checks Table2 with Table on the motivating
// case: IPv6 host routes in pairs, differing only in the last bit.
func TestTable2WorstCase(t *testing.T) {
	t.Parallel()
	prng := rand.New(rand.NewPCG(2, 2))
	want, got := new(Table[int]), new(Table2[int])

	var routes []netip.Prefix
	for i := range 10_000 {
		var a [16]byte
		for j := range a {
			a[j] = byte(prng.Uint32())
		}
		p1 := netip.PrefixFrom(netip.AddrFrom16(a), 128)
		a[15] ^= 1
		p2 := netip.PrefixFrom(netip.AddrFrom16(a), 128)
		routes = append(routes, p1, p2)

		want.Insert(p1, i)
		want.Insert(p2, -i)
		got.Insert(p1, i)
		got.Insert(p2, -i)
	}

	for _, pfx := range routes {
		for _, ip := range []netip.Addr{pfx.Addr(), randomAddrIn(prng, netip.PrefixFrom(pfx.Addr(), 120))} {
			gv, gok := got.Lookup(ip)
			wv, wok := want.Lookup(ip)
			if gv != wv || gok != wok || got.Contains(ip) != want.Contains(ip) {
				t.Fatalf("mismatch at %v: got %d,%v want %d,%v", ip, gv, gok, wv, wok)
			}
		}
	}
}

// randomAddrIn returns a random address in pfx.
func randomAddrIn(prng *rand.Rand, pfx netip.Prefix) netip.Addr {
	a := pfx.Addr().As16()
	offset := 0
	if pfx.Addr().Is4() {
		offset = 96
	}
	for bit := offset + pfx.Bits(); bit < 128; bit++ {
		if prng.IntN(2) == 1 {
			a[bit/8] |= 0x80 >> (bit % 8)
		}
	}
	addr := netip.AddrFrom16(a)
	if pfx.Addr().Is4() {
		return addr.Unmap()
	}
	return addr
}
