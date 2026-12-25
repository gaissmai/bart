// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/nodes"
	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/oracle"
	"github.com/gaissmai/bart/internal/tests/random"
)

func TestTableZeroValue(t *testing.T) {
	t.Parallel()
	var tbl Table[int]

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

func TestTableBasics(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])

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

// TestTableTier1 checks Lookup and Contains on the full tier1 routing table
// against the oracle, before and after deleting half of the prefixes.
func TestTableTier1(t *testing.T) {
	t.Parallel()
	routes := append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)
	if testing.Short() {
		routes = routes[:len(routes)/20]
	}

	want, got := oracle.New(nil), new(Table[int])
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
		if n4, n6 := want.Size(); got.Size4() != n4 || got.Size6() != n6 {
			t.Fatalf("%s: size %d/%d, want %d/%d", phase, got.Size4(), got.Size6(), n4, n6)
		}
		for _, ip := range probes {
			gv, gok := got.Lookup(ip)
			_, wv, wok := want.Lookup(ip)
			if gv != wv || gok != wok {
				t.Fatalf("%s: Lookup(%v) = %d,%v, want %d,%v", phase, ip, gv, gok, wv, wok)
			}
			if got.Contains(ip) != wok {
				t.Fatalf("%s: Contains(%v) = %v, want %v", phase, ip, !wok, wok)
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

// TestTableMapped checks Lookup and Contains against the oracle on the
// tier1 IPv4 routes, all mapped into IPv6 (::ffff:a.b.c.d/96+len). netip
// treats IPv4-mapped addresses as IPv6, so the table stores them in the
// IPv6 trie, below the common path of 12 octets ::ffff:.
func TestTableMapped(t *testing.T) {
	t.Parallel()
	routes := mapRoutes4in6(tier1.routes4())
	if testing.Short() {
		routes = routes[:len(routes)/20]
	}

	want, got := oracle.New(nil), new(Table[int])
	for i, pfx := range routes {
		want.Insert(pfx, i)
		got.Insert(pfx, i)
	}
	if _, n6 := want.Size(); got.Size6() != n6 || got.Size4() != 0 {
		t.Fatalf("size %d/%d, want 0/%d", got.Size4(), got.Size6(), n6)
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
		_, wv, wok := want.Lookup(ip)
		if gv != wv || gok != wok {
			t.Fatalf("Lookup(%v) = %d,%v, want %d,%v", ip, gv, gok, wv, wok)
		}
		if got.Contains(ip) != wok {
			t.Fatalf("Contains(%v) = %v, want %v", ip, !wok, wok)
		}
	}
}

// TestTableWorstCase checks Lookup and Contains against the oracle on the
// motivating case: IPv6 host routes in pairs, differing only in the last
// bit.
func TestTableWorstCase(t *testing.T) {
	t.Parallel()
	prng := rand.New(rand.NewPCG(2, 2))
	want, got := oracle.New(nil), new(Table[int])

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
			_, wv, wok := want.Lookup(ip)
			if gv != wv || gok != wok || got.Contains(ip) != wok {
				t.Fatalf("mismatch at %v: got %d,%v want %d,%v", ip, gv, gok, wv, wok)
			}
		}
	}
}

// TestTableEdgeCases checks Lookup and Contains on the special paths:
// fringes, leaves and jumps, zones, invalid addresses, /31 and /32.
func TestTableEdgeCases(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])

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

// TestTableRandomAgainstModel checks Lookup and Contains against a naive
// model, with clustered prefixes that provoke many splits, jumps and merges.
func TestTableRandomAgainstModel(t *testing.T) {
	t.Parallel()
	seeds, steps := uint64(40), 3000
	if testing.Short() {
		seeds = 5
	}

	for seed := range seeds {
		prng := rand.New(rand.NewPCG(seed, 42))
		tbl := new(Table[int])
		model := golden.Table[int]{}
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
				ip := random.ClusterAddr(prng, prng.IntN(2) == 0)
				wantV, wantOK := model.Lookup(ip)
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

// TestTableStats checks the statistics on the large datasets against the
// table size and invariant 1, run with -v to see them.
func TestTableStats(t *testing.T) {
	t.Parallel()
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"tier1", append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)},
		{"tier1-4in6", mapRoutes4in6(tier1.routes4())},
		{"hostpairs-6", hostPairs6()},
	} {
		tbl := new(Table[int])
		for i, pfx := range ds.routes {
			tbl.Insert(pfx, i)
		}
		s4, s6 := tbl.stats()

		for _, x := range []struct {
			ver  string
			s    nodes.Stats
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
			if x.s.Nodes > x.size {
				t.Errorf("%s %s: %d nodes for %d prefixes, at most one node per prefix", ds.name, x.ver, x.s.Nodes, x.size)
			}
			t.Logf("%s %s:\n%s", ds.name, x.ver, x.s.String())
		}
	}
}

// TestTableDump checks the dump with headers for both IP versions.
func TestTableDump(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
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

// TestFastAlias verifies that the deprecated Fast is identical to Table.
func TestFastAlias(t *testing.T) {
	t.Parallel()

	// The deprecated alias on purpose, govet's inline check would replace it.
	fast := new(Fast[int]) //nolint:govet // the alias is the subject of this test

	// Compiles only if Fast[int] and Table[int] are identical types, the
	// explicit type is the check.
	var tbl *Table[int] = fast //nolint:staticcheck // ST1023, see above

	pfx := mpp("10.0.0.0/8")
	fast.Insert(pfx, 42)

	if got, ok := tbl.Get(pfx); !ok || got != 42 {
		t.Errorf("Get(%s) = (%d, %v), want (42, true)", pfx, got, ok)
	}
}

// reflectCopy returns a copy of *src by value, made with reflect: go vet's
// copylocks check would report a plain copy.
func reflectCopy[S any](src *S) *S {
	dst := new(S)
	reflect.ValueOf(dst).Elem().Set(reflect.ValueOf(src).Elem())
	return dst
}

// mustPanicCopied fails if fn doesn't panic with the message of a copied
// Table.
func mustPanicCopied(t *testing.T, name string, fn func()) {
	t.Helper()
	const want = "bart: Table copied by value"
	defer func() {
		if got := recover(); got != want {
			t.Errorf("%s: panic %v, want %q", name, got, want)
		}
	}()
	fn()
}

// TestTableCopyCheck: after the first in place update, the in place
// updates of a copy by value panic; the original, reading the copy and
// its persistent methods stay usable. See Copies in Table.
func TestTableCopyCheck(t *testing.T) {
	t.Parallel()

	tbl := new(Table[int]) // the zero value is ready to use
	tbl.Insert(mpp("10.0.0.0/8"), 1)
	cp := reflectCopy(tbl)

	mustPanicCopied(t, "Insert", func() { cp.Insert(mpp("10.1.0.0/16"), 2) })
	mustPanicCopied(t, "Delete", func() { cp.Delete(mpp("10.0.0.0/8")) })
	mustPanicCopied(t, "Modify", func() {
		cp.Modify(mpp("10.0.0.0/8"), func(v int, _ bool) (int, Op) { return v, OpKeep })
	})
	mustPanicCopied(t, "Union", func() { cp.Union(new(Table[int])) })

	// reading the copy and its persistent methods don't change it
	if v, ok := cp.Lookup(mpa("10.1.2.3")); !ok || v != 1 {
		t.Errorf("Lookup on the copy = %d, %v, want 1, true", v, ok)
	}
	if pt := cp.InsertPersist(mpp("10.1.0.0/16"), 2); pt.Size() != 2 {
		t.Errorf("InsertPersist on the copy: size %d, want 2", pt.Size())
	}

	// the original stays usable
	tbl.Insert(mpp("10.1.0.0/16"), 2)
	if tbl.Size() != 2 {
		t.Errorf("original: size %d, want 2", tbl.Size())
	}

	// a clone is a new table, not a copy
	cl := tbl.Clone()
	cl.Insert(mpp("10.2.0.0/16"), 3)
	if cl.Size() != 3 || tbl.Size() != 2 {
		t.Errorf("clone: sizes %d and %d, want 3 and 2", cl.Size(), tbl.Size())
	}

	// a Lite contains its Table by value, a copied Lite is caught too
	lite := new(Lite)
	lite.Insert(mpp("10.0.0.0/8"))
	mustPanicCopied(t, "Lite.Insert", func() { reflectCopy(lite).Insert(mpp("10.1.0.0/16")) })

	// Documented limit: a copy made before the first in place update is
	// not caught, both store their own address then.
	fresh := new(Table[int])
	early := reflectCopy(fresh)
	fresh.Insert(mpp("10.0.0.0/8"), 1)
	early.Insert(mpp("10.0.0.0/8"), 1) // no panic
}

// TestLookupAllocs is not parallel: AllocsPerRun counts the allocations of
// the whole process. One run does all lookups, so a single allocation in one
// of them is not lost in the rounded average.
func TestLookupAllocs(t *testing.T) {
	tbl, lite := new(Table[int]), new(Lite)
	for i, pfx := range append(tier1.routes4()[:10_000:10_000], tier1.routes6()[:10_000]...) {
		tbl.Insert(pfx, i)
		lite.Insert(pfx)
	}
	frozen, liteFrozen := tbl.Freeze(), lite.Freeze()

	ips := slices.Concat(tier1.matchIP4(), tier1.missIP4(), tier1.matchIP6(), tier1.missIP6())
	if a := testing.AllocsPerRun(1, func() {
		for _, ip := range ips {
			tbl.Lookup(ip)
			tbl.Contains(ip)
			frozen.Lookup(ip)
			frozen.Contains(ip)
			lite.Contains(ip)
			liteFrozen.Contains(ip)
		}
	}); a != 0 {
		t.Errorf("Lookup/Contains: %v allocations, want 0", a)
	}
}
