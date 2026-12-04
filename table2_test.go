// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"testing"

	"github.com/gaissmai/bart/internal/nodes2"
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

// TestTable2Mapped cross-checks Table2 with Table on the tier1 IPv4 routes,
// all mapped into IPv6 (::ffff:a.b.c.d/96+len). netip treats IPv4-mapped
// addresses as IPv6, so both tables store them in the IPv6 trie, below
// the common path of 12 octets ::ffff:.
func TestTable2Mapped(t *testing.T) {
	t.Parallel()
	routes := mapRoutes4in6(tier1.routes4())
	if testing.Short() {
		routes = routes[:len(routes)/20]
	}

	want, got := new(Table[int]), new(Table2[int])
	for i, pfx := range routes {
		want.Insert(pfx, i)
		got.Insert(pfx, i)
	}
	if got.Size6() != want.Size6() || got.Size4() != 0 {
		t.Fatalf("size %d/%d, want 0/%d", got.Size4(), got.Size6(), want.Size6())
	}

	prng := rand.New(rand.NewPCG(3, 3))
	probes := append(mapAddrs4in6(tier1.matchIP4()), mapAddrs4in6(tier1.missIP4())...)
	for range 50_000 {
		probes = append(probes, randomAddrIn(prng, routes[prng.IntN(len(routes))]))
	}
	// unmapped IPv4 addresses must not match the mapped prefixes
	probes = append(probes, tier1.matchIP4()[:100]...)

	for _, ip := range probes {
		gv, gok := got.Lookup(ip)
		wv, wok := want.Lookup(ip)
		if gv != wv || gok != wok {
			t.Fatalf("Lookup(%v) = %d,%v, want %d,%v", ip, gv, gok, wv, wok)
		}
		if g, w := got.Contains(ip), want.Contains(ip); g != w {
			t.Fatalf("Contains(%v) = %v, want %v", ip, g, w)
		}
	}
}

// mapRoutes4in6 maps IPv4 prefixes into IPv6: a.b.c.d/n -> ::ffff:a.b.c.d/96+n.
func mapRoutes4in6(routes []netip.Prefix) []netip.Prefix {
	out := make([]netip.Prefix, len(routes))
	for i, pfx := range routes {
		out[i] = netip.PrefixFrom(netip.AddrFrom16(pfx.Addr().As16()), pfx.Bits()+96)
	}
	return out
}

// mapAddrs4in6 maps IPv4 addresses into IPv6: a.b.c.d -> ::ffff:a.b.c.d.
func mapAddrs4in6(ips []netip.Addr) []netip.Addr {
	out := make([]netip.Addr, len(ips))
	for i, ip := range ips {
		out[i] = netip.AddrFrom16(ip.As16())
	}
	return out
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

// TestTable2EdgeCases checks Lookup and Contains on the special paths:
// fringes, leaves and jumps, zones, invalid addresses, /31 and /32.
func TestTable2EdgeCases(t *testing.T) {
	t.Parallel()
	tbl := new(Table2[int])

	tbl.Insert(mpp("2001:db8::1/128"), 1)
	tbl.Insert(mpp("2001:db8::2/128"), 2) // two fringes behind a jump
	if v, ok := tbl.Lookup(mpa("2001:db8::2")); !ok || v != 2 {
		t.Errorf("host route behind jump = %d,%v, want 2,true", v, ok)
	}
	if tbl.Contains(mpa("2001:db8::3")) {
		t.Error("Contains(2001:db8::3) = true, want false")
	}
	if tbl.Contains(mpa("2001:db9::1")) {
		t.Error("Contains(2001:db9::1) = true, jump base not verified")
	}

	tbl.Insert(mpp("0.0.0.0/0"), 9)
	tbl.Insert(mpp("::/0"), 10)
	if v, _ := tbl.Lookup(mpa("2001:db8::3")); v != 10 {
		t.Error("backtracking to the IPv6 default route")
	}
	if v, _ := tbl.Lookup(mpa("2001:db9::1")); v != 10 {
		t.Error("failed jump, backtracking to the IPv6 default route")
	}
	if v, _ := tbl.Lookup(mpa("1.2.3.4")); v != 9 {
		t.Error("IPv4 default route")
	}

	// zones are ignored, on leaf, fringe and jump paths
	tbl.Insert(mpp("fe80::/10"), 11)
	if v, _ := tbl.Lookup(mpa("fe80::1%eth0")); v != 11 {
		t.Error("zone on leaf path, Lookup")
	}
	if !tbl.Contains(mpa("fe80::1%eth0")) {
		t.Error("zone on leaf path, Contains")
	}
	if v, _ := tbl.Lookup(mpa("2001:db8::2%eth0")); v != 2 {
		t.Error("zone on jump path, Lookup")
	}

	// invalid ip
	if _, ok := tbl.Lookup(netip.Addr{}); ok {
		t.Error("invalid ip, Lookup")
	}
	if tbl.Contains(netip.Addr{}) {
		t.Error("invalid ip, Contains")
	}

	// /31 and /32 on the same path
	tbl.Insert(mpp("10.0.0.0/32"), 12)
	tbl.Insert(mpp("10.0.0.0/31"), 13)
	if v, _ := tbl.Lookup(mpa("10.0.0.1")); v != 13 {
		t.Error("/31")
	}
	if v, _ := tbl.Lookup(mpa("10.0.0.0")); v != 12 {
		t.Error("/32")
	}
	if v, _ := tbl.Lookup(mpa("10.0.0.2")); v != 9 {
		t.Error("backtracking from /31 to the IPv4 default route")
	}
}

// TestTable2RandomAgainstModel checks Lookup and Contains against a naive
// model, with clustered prefixes that provoke many splits, jumps and merges.
func TestTable2RandomAgainstModel(t *testing.T) {
	t.Parallel()
	seeds, steps := uint64(40), 3000
	if testing.Short() {
		seeds = 5
	}

	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 42))
		tbl := new(Table2[int])
		model := map[netip.Prefix]int{}
		var inserted []netip.Prefix

		for step := range steps {
			if len(inserted) > 0 && prng.IntN(3) == 0 {
				i := prng.IntN(len(inserted))
				p := inserted[i]
				inserted[i] = inserted[len(inserted)-1]
				inserted = inserted[:len(inserted)-1]
				tbl.Delete(p)
				delete(model, p)
			} else {
				p := clusterPfx(prng)
				if _, ok := model[p]; !ok {
					inserted = append(inserted, p)
				}
				tbl.Insert(p, step)
				model[p] = step
			}

			if step%50 != 0 {
				continue
			}
			if tbl.Size() != len(model) {
				t.Fatalf("seed %d step %d: Size() = %d, want %d", seed, step, tbl.Size(), len(model))
			}
			for range 200 {
				ip := clusterAddr(prng, prng.IntN(2) == 0)
				wantV, wantOK := modelLookup(model, ip)
				gotV, gotOK := tbl.Lookup(ip)
				if gotOK != wantOK || gotV != wantV {
					t.Fatalf("seed %d step %d: Lookup(%v) = %d,%v, want %d,%v", seed, step, ip, gotV, gotOK, wantV, wantOK)
				}
				if got := tbl.Contains(ip); got != wantOK {
					t.Fatalf("seed %d step %d: Contains(%v) = %v, want %v", seed, step, ip, got, wantOK)
				}
			}
		}
	}
}

// modelLookup is the naive longest prefix match.
func modelLookup(model map[netip.Prefix]int, ip netip.Addr) (val int, ok bool) {
	best := -1
	for p, v := range model {
		if p.Contains(ip) && p.Bits() > best {
			best, val, ok = p.Bits(), v, true
		}
	}
	return val, ok
}

// clusterAddr draws octets from a tiny alphabet, so that paths share long
// runs and collide often. IPv6 addresses are mostly zero after 2001:.
func clusterAddr(prng *rand.Rand, is4 bool) netip.Addr {
	alpha := []byte{0, 1, 2, 0x80, 0xff}
	if is4 {
		var a [4]byte
		for i := range a {
			a[i] = alpha[prng.IntN(len(alpha))]
		}
		return netip.AddrFrom4(a)
	}
	var a [16]byte
	a[0], a[1] = 0x20, 0x01
	for i := 2; i < 16; i++ {
		if prng.IntN(4) == 0 {
			a[i] = alpha[prng.IntN(len(alpha))]
		}
	}
	return netip.AddrFrom16(a)
}

// clusterPfx returns a random masked prefix on a clustered address,
// favoring stride aligned lengths and host routes.
func clusterPfx(prng *rand.Rand) netip.Prefix {
	a := clusterAddr(prng, prng.IntN(2) == 0)
	bits := prng.IntN(a.BitLen() + 1)
	if prng.IntN(3) == 0 {
		bits = min([]int{0, 8, 16, 24, 32, 64, 120, 127, 128}[prng.IntN(9)], a.BitLen())
	}
	return netip.PrefixFrom(a, bits).Masked()
}

// TestTable2Stats checks the statistics on the large datasets against the
// table size and invariant 1, run with -v to see them.
func TestTable2Stats(t *testing.T) {
	t.Parallel()
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"tier1", append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)},
		{"tier1-4in6", mapRoutes4in6(tier1.routes4())},
		{"hostpairs-6", hostPairs6()},
	} {
		tbl := new(Table2[int])
		for i, pfx := range ds.routes {
			tbl.Insert(pfx, i)
		}
		s4, s6 := tbl.stats()

		for _, x := range []struct {
			ver  string
			s    nodes2.Stats
			size int
		}{{"IPv4", s4, tbl.Size4()}, {"IPv6", s6, tbl.Size6()}} {
			if x.size == 0 {
				continue
			}
			if x.s.Size() != x.size {
				t.Errorf("%s %s: stats size %d, table size %d", ds.name, x.ver, x.s.Size(), x.size)
			}
			if x.s.Nodes > 1 && x.s.MinEntries < 2 {
				t.Errorf("%s %s: invariant 1 violated, min entries %d", ds.name, x.ver, x.s.MinEntries)
			}
			t.Logf("%s %s:\n%s", ds.name, x.ver, x.s.String())
		}
	}
}

// TestTable2Dump checks the dump with headers for both IP versions.
func TestTable2Dump(t *testing.T) {
	t.Parallel()
	tbl := new(Table2[int])
	if got := tbl.dumpString(); got != "" {
		t.Errorf("empty table, got %q, want empty", got)
	}

	for i, s := range []string{"10.0.0.0/8", "10.1.0.0/16", "2001:db8::1/128", "2001:db8::2/128"} {
		tbl.Insert(mpp(s), i)
	}
	want := `IPv4  size 2  nodes 2  skips 0  leaves 0  fringes 1
● 0.0.0.0/0  depth 0
└─[10] node  10.0.0.0/8  depth 1
   │     10.0.0.0/8
   └─[1] fringe  10.1.0.0/16

IPv6  size 2  nodes 2  skips 1  leaves 0  fringes 2
● ::/0  depth 0
└─[0x20] skip 01:0d:b8:00:00:00:00:00:00:00:00:00:00:00 ⇒ node  2001:db8::/120  depth 15
   ├─[0x01] fringe  2001:db8::1/128
   └─[0x02] fringe  2001:db8::2/128

`
	if got := tbl.dumpString(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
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
