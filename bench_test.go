// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"io"
	"math/rand/v2"
	"net/netip"
	"runtime"
	"testing"

	"github.com/gaissmai/bart/internal/tests/random"
)

// #####################################################
//  Benchmarks of Table and Lite
//
//  The sub-benchmark names use the key=value form, e.g.
//
//    BenchmarkLookup/ip=v4/data=tier1/probe=match/op=Contains/impl=Lite
//
//  so that benchstat can put the implementations or any other key into
//  columns:
//
//    go test -run='^$' -bench=. -count=10 . > bench.txt
//    benchstat -col /impl bench.txt
//
//  and compare two versions of the code with benchstat old.txt new.txt.
//
//  -bench splits its pattern at each slash and matches every part against
//  one level of the name, so a filter on impl needs a slash per level, an
//  empty part matches anything:
//
//    go test -run='^$' -bench='^BenchmarkTxn$////impl=Table' -benchmem .
//
//  Design notes:
//
//  - Inside the body of a b.Loop loop the compiler does not inline calls
//    (Go 1.24+). User code inlines e.g. Lite.Contains, a small wrapper of
//    Table.Contains, a call in the loop body would add a call that users
//    don't have. The lookups therefore run as batch functions of batchSize
//    operations, inside them the methods are inlined as in user code, and
//    perOp reports the time per operation as ns/op.
//  - The heavier operations (Insert, iterators, persistent updates, Equal,
//    Overlaps) run through the small interface benchTable. Both
//    implementations pay the same for its call, a few nanoseconds against
//    operations of 100 ns and more.
//  - Frozen and LiteFrozen, from Table.Freeze and Lite.Freeze, have only
//    lookups: they appear as impl=Frozen and impl=LiteFrozen in
//    BenchmarkLookup and BenchmarkMem, frozen from the table of their impl,
//    and BenchmarkFreeze measures the freezing.
//  - The lookups use POPCNT. With the default GOAMD64=v1 the compiler checks
//    the CPU feature before every use, build with GOAMD64=v3 or higher for
//    the numbers that matter.
// #####################################################

// batchSize is the number of lookups per call of a batch function, the
// number of probes in the probe slices (n).
const batchSize = n

// The batch functions draw the next probe with an LCG, in registers: in a
// fixed order the branch predictor learns the n lookups by heart and the
// CPU runs ahead along the predicted paths, the benchmark would measure
// the predictor more than the table. A binary search over 1M ranges took
// 18 ns so, 124 ns in a random order of the same probes, 80 ns without
// branches in either order (AMD EPYC 9275F); the tries of bart gained up
// to 30%. The probes stay the same n, the same caches.
//
// lcg is the step of the generator, Numerical Recipes; r>>probeShift is an
// index below n, from the high bits, the good ones of an LCG.
func lcg(x uint32) uint32 { return x*1664525 + 1013904223 }

// probeShift is 32 - log2(n), see lcg.
const probeShift = 22

// perOp reports the time per operation of a batch benchmark as ns/op.
func perOp(b *testing.B) {
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/batchSize, "ns/op")
}

// benchSink keeps the results of the batch functions alive.
var benchSink int

// probeOps are the batch functions of one table. Each runs batchSize
// queries, from the probes at start on, and returns the number of hits.
type probeOps struct {
	contains        func(ips []netip.Addr, start int) int
	lookup          func(ips []netip.Addr, start int) int
	lookupPrefix    func(pfxs []netip.Prefix, start int) int
	lookupPrefixLPM func(pfxs []netip.Prefix, start int) int
	overlapsPrefix  func(pfxs []netip.Prefix, start int) int
}

// benchTable is the interface of the benchmarked implementations for the
// heavier operations.
type benchTable interface {
	insert(netip.Prefix)
	store(netip.Prefix, bool) // insert routeB if true, else routeA; Lite has no value
	delete(netip.Prefix)
	insertPersist(netip.Prefix) benchTable
	deletePersist(netip.Prefix) benchTable
	txnInsert([]netip.Prefix) benchTable // all in one transaction
	clone() benchTable
	all() int       // number of prefixes yielded by All
	allSorted() int // number of prefixes yielded by AllSorted
	supernets(netip.Prefix) int
	subnets(netip.Prefix) int
	fprint(io.Writer) error
	equal(benchTable) bool
	overlaps(benchTable) bool
	overlaps4(benchTable) bool
	overlaps6(benchTable) bool
	probes() probeOps
	freeze() frozenBench // Table.Freeze or Lite.Freeze
}

// frozenBench is a frozen table: only lookups. The batch functions it has
// not are nil, LiteFrozen has no Lookup.
type frozenBench interface {
	probes() probeOps
}

// benchImpls are the benchmarked implementations.
var benchImpls = []struct {
	name   string
	frozen string // impl name of the frozen copy
	mk     func() benchTable
}{
	{"Table", "Frozen", func() benchTable { return tableBench{new(Table[*benchRoute])} }},
	{"Lite", "LiteFrozen", func() benchTable { return liteBench{new(Lite)} }},
}

// load inserts the routes into t and returns it.
func load(t benchTable, routes []netip.Prefix) benchTable {
	for _, pfx := range routes {
		t.insert(pfx)
	}
	return t
}

// benchRoute is the payload of the benchmarked Table: a pointer to a
// route shared by many prefixes is the usual case, Table[*T].
type benchRoute struct {
	nextHop netip.Addr
	metric  int
}

// routeA is the value of every prefix after load, routeB the value of
// updates of existing prefixes, so that the value really changes.
var (
	routeA = &benchRoute{nextHop: netip.MustParseAddr("192.0.2.1"), metric: 1}
	routeB = &benchRoute{nextHop: netip.MustParseAddr("192.0.2.2"), metric: 2}
)

// tableBench is benchTable for Table[*benchRoute].
type tableBench struct{ t *Table[*benchRoute] }

func (x tableBench) insert(p netip.Prefix) { x.t.Insert(p, routeA) }
func (x tableBench) store(p netip.Prefix, b bool) {
	if b {
		x.t.Insert(p, routeB)
	} else {
		x.t.Insert(p, routeA)
	}
}
func (x tableBench) delete(p netip.Prefix) { x.t.Delete(p) }
func (x tableBench) insertPersist(p netip.Prefix) benchTable {
	return tableBench{x.t.InsertPersist(p, routeB)}
}
func (x tableBench) deletePersist(p netip.Prefix) benchTable { return tableBench{x.t.DeletePersist(p)} }
func (x tableBench) clone() benchTable                       { return tableBench{x.t.Clone()} }
func (x tableBench) fprint(w io.Writer) error                { return x.t.Fprint(w) }
func (x tableBench) equal(o benchTable) bool                 { return x.t.Equal(o.(tableBench).t) }
func (x tableBench) overlaps(o benchTable) bool              { return x.t.Overlaps(o.(tableBench).t) }
func (x tableBench) overlaps4(o benchTable) bool             { return x.t.Overlaps4(o.(tableBench).t) }
func (x tableBench) overlaps6(o benchTable) bool             { return x.t.Overlaps6(o.(tableBench).t) }

func (x tableBench) txnInsert(pfxs []netip.Prefix) benchTable {
	tx := x.t.Txn()
	for _, p := range pfxs {
		tx.Insert(p, routeB)
	}
	return tableBench{tx.Commit()}
}

func (x tableBench) all() (k int) {
	for range x.t.All() {
		k++
	}
	return k
}

func (x tableBench) allSorted() (k int) {
	for range x.t.AllSorted() {
		k++
	}
	return k
}

func (x tableBench) supernets(p netip.Prefix) (k int) {
	for range x.t.Supernets(p) {
		k++
	}
	return k
}

func (x tableBench) subnets(p netip.Prefix) (k int) {
	for range x.t.Subnets(p) {
		k++
	}
	return k
}

func (x tableBench) probes() probeOps {
	t := x.t
	return probeOps{
		contains: func(ips []netip.Addr, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if t.Contains(ips[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
		lookup: func(ips []netip.Addr, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if _, ok := t.Lookup(ips[r>>probeShift]); ok {
					hits++
				}
			}
			return hits
		},
		lookupPrefix: func(pfxs []netip.Prefix, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if _, ok := t.LookupPrefix(pfxs[r>>probeShift]); ok {
					hits++
				}
			}
			return hits
		},
		lookupPrefixLPM: func(pfxs []netip.Prefix, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if _, _, ok := t.LookupPrefixLPM(pfxs[r>>probeShift]); ok {
					hits++
				}
			}
			return hits
		},
		overlapsPrefix: func(pfxs []netip.Prefix, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if t.OverlapsPrefix(pfxs[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
	}
}

// liteBench is benchTable for Lite.
type liteBench struct{ l *Lite }

func (x liteBench) insert(p netip.Prefix)                   { x.l.Insert(p) }
func (x liteBench) store(p netip.Prefix, _ bool)            { x.l.Insert(p) }
func (x liteBench) delete(p netip.Prefix)                   { x.l.Delete(p) }
func (x liteBench) insertPersist(p netip.Prefix) benchTable { return liteBench{x.l.InsertPersist(p)} }
func (x liteBench) deletePersist(p netip.Prefix) benchTable { return liteBench{x.l.DeletePersist(p)} }
func (x liteBench) clone() benchTable                       { return liteBench{x.l.Clone()} }
func (x liteBench) fprint(w io.Writer) error                { return x.l.Fprint(w) }
func (x liteBench) equal(o benchTable) bool                 { return x.l.Equal(o.(liteBench).l) }
func (x liteBench) overlaps(o benchTable) bool              { return x.l.Overlaps(o.(liteBench).l) }
func (x liteBench) overlaps4(o benchTable) bool             { return x.l.Overlaps4(o.(liteBench).l) }
func (x liteBench) overlaps6(o benchTable) bool             { return x.l.Overlaps6(o.(liteBench).l) }

func (x liteBench) txnInsert(pfxs []netip.Prefix) benchTable {
	tx := x.l.Txn()
	for _, p := range pfxs {
		tx.Insert(p)
	}
	return liteBench{tx.Commit()}
}

func (x liteBench) all() (k int) {
	for range x.l.All() {
		k++
	}
	return k
}

func (x liteBench) allSorted() (k int) {
	for range x.l.AllSorted() {
		k++
	}
	return k
}

func (x liteBench) supernets(p netip.Prefix) (k int) {
	for range x.l.Supernets(p) {
		k++
	}
	return k
}

func (x liteBench) subnets(p netip.Prefix) (k int) {
	for range x.l.Subnets(p) {
		k++
	}
	return k
}

func (x liteBench) probes() probeOps {
	l := x.l
	return probeOps{
		contains: func(ips []netip.Addr, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if l.Contains(ips[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
		lookup: func(ips []netip.Addr, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if l.Lookup(ips[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
		lookupPrefix: func(pfxs []netip.Prefix, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if l.LookupPrefix(pfxs[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
		lookupPrefixLPM: func(pfxs []netip.Prefix, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if _, ok := l.LookupPrefixLPM(pfxs[r>>probeShift]); ok {
					hits++
				}
			}
			return hits
		},
		overlapsPrefix: func(pfxs []netip.Prefix, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if l.OverlapsPrefix(pfxs[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
	}
}

// #####################################################
//  data sets
// #####################################################

// tier1All returns all tier1 routes, IPv4 and IPv6.
func tier1All() []netip.Prefix {
	return append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)
}

// hostPairs6 returns 100_000 random IPv6 host routes, in pairs that differ
// only in the last bit: long paths that split only at the last octet, the
// worst case for a trie without path compression.
func hostPairs6() []netip.Prefix {
	const pairs = 50_000
	prng := rand.New(rand.NewPCG(1, 2))
	out := make([]netip.Prefix, 0, 2*pairs)
	for len(out) < 2*pairs {
		var a [16]byte
		for i := range a {
			a[i] = byte(prng.Uint32())
		}
		out = append(out, netip.PrefixFrom(netip.AddrFrom16(a), 128))
		a[15] ^= 1
		out = append(out, netip.PrefixFrom(netip.AddrFrom16(a), 128))
	}
	return out
}

// chain returns the worst case for a lookup, the probe is ff..ff and at
// every stride, the octets 8k-8..8k-1, there are two prefixes:
//
//   - ff..fe/8k, the sibling of the path: it ends in the node on the path
//   - ff..ff:00/8k+1, on the path, but the next bit is 0, not 1: a prefix in
//     the next node on the path, that does not cover the probe
//
// For IPv4: 254.0.0.0/8, 255.0.0.0/9, 255.254.0.0/16, 255.255.0.0/17, ...,
// 255.255.255.254/32, and 0.0.0.0/1 at the root. A lookup passes a node
// with a prefix that doesn't match at every level. With match the probe
// itself is stored, its host route is the hit at the end, without it the
// lookup has to backtrack to the root and finds nothing.
func chain(is4, match bool) (routes []netip.Prefix, probe netip.Addr) {
	size := 16
	if is4 {
		size = 4
	}
	ones := make([]byte, size)
	for i := range ones {
		ones[i] = 0xff
	}
	probe, _ = netip.AddrFromSlice(ones)
	bits := probe.BitLen()

	zero, _ := netip.AddrFromSlice(make([]byte, size))
	routes = append(routes, netip.PrefixFrom(zero, 1))

	for l := 8; l <= bits; l += 8 {
		// ff..fe/l
		a := probe.AsSlice()
		a[l/8-1] = 0xfe
		sib, _ := netip.AddrFromSlice(a)
		routes = append(routes, netip.PrefixFrom(sib, l).Masked())

		// ff..ff:00/l+1
		if l < bits {
			a = probe.AsSlice()
			a[l/8] = 0
			off, _ := netip.AddrFromSlice(a)
			routes = append(routes, netip.PrefixFrom(off, l+1).Masked())
		}
	}
	if match {
		routes = append(routes, netip.PrefixFrom(probe, bits))
	}
	return routes, probe
}

// repeat returns a probe slice of n times the same address.
func repeat(ip netip.Addr) []netip.Addr {
	ips := make([]netip.Addr, n)
	for i := range ips {
		ips[i] = ip
	}
	return ips
}

// lookupSets are the data sets of the address lookups.
func lookupSets() []struct {
	name   string
	routes []netip.Prefix
	ips    []netip.Addr
} {
	hp := hostPairs6()
	prng := rand.New(rand.NewPCG(3, 3))
	hpIPs := make([]netip.Addr, n)
	for i := range hpIPs {
		// near the host routes: same /120, so the full path is walked
		hpIPs[i] = randomAddrIn(prng, netip.PrefixFrom(hp[prng.IntN(len(hp))].Addr(), 120).Masked())
	}

	chain4m, probe4 := chain(true, true)
	chain4x, _ := chain(true, false)
	chain6m, probe6 := chain(false, true)
	chain6x, _ := chain(false, false)

	return []struct {
		name   string
		routes []netip.Prefix
		ips    []netip.Addr
	}{
		{"ip=v4/data=tier1/probe=match", tier1.routes4(), tier1.matchIP4()},
		{"ip=v4/data=tier1/probe=miss", tier1.routes4(), tier1.missIP4()},
		{"ip=v6/data=tier1/probe=match", tier1.routes6(), tier1.matchIP6()},
		{"ip=v6/data=tier1/probe=miss", tier1.routes6(), tier1.missIP6()},
		// the IPv4 routes mapped into IPv6: every query passes the common
		// path ::ffff: of 12 octets, in the trie a single jump
		{"ip=v4in6/data=tier1/probe=match", mapRoutes4in6(tier1.routes4()), mapAddrs4in6(tier1.matchIP4())},
		{"ip=v4in6/data=tier1/probe=miss", mapRoutes4in6(tier1.routes4()), mapAddrs4in6(tier1.missIP4())},
		{"ip=v6/data=hostpairs/probe=near", hp, hpIPs},
		{"ip=v4/data=chain/probe=match", chain4m, repeat(probe4)},
		{"ip=v4/data=chain/probe=miss", chain4x, repeat(probe4)},
		{"ip=v6/data=chain/probe=match", chain6m, repeat(probe6)},
		{"ip=v6/data=chain/probe=miss", chain6x, repeat(probe6)},
	}
}

// #####################################################
//  lookups
// #####################################################

// BenchmarkLookup: Contains and Lookup of addresses. The README shows
//
//	go test -run='^$' -bench='^BenchmarkLookup$/^ip=v[46]$/^data=tier1$//op=Lookup/^impl=(Table|Frozen)$' .
//	go test -run='^$' -bench='^BenchmarkLookup$/^ip=v[46]$/^data=tier1$//op=Contains/^impl=(Lite|LiteFrozen)$' .
//	benchstat -row /op,/ip,/probe -col /impl
func BenchmarkLookup(b *testing.B) {
	for _, ds := range lookupSets() {
		// run benchmarks the batch functions of one implementation; a
		// frozen Lite has no Lookup
		run := func(name string, ops probeOps) {
			b.Run(ds.name+"/op=Contains/impl="+name, func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					benchSink = ops.contains(ds.ips, i)
				}
				perOp(b)
			})
			if ops.lookup == nil {
				return
			}
			b.Run(ds.name+"/op=Lookup/impl="+name, func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					benchSink = ops.lookup(ds.ips, i)
				}
				perOp(b)
			})
		}
		for _, impl := range benchImpls {
			tbl := load(impl.mk(), ds.routes)
			run(impl.name, tbl.probes())
			run(impl.frozen, tbl.freeze().probes())
		}
	}
}

// BenchmarkLookupPrefix: the queries are the routes themselves with a
// random length, i.e. sub- and supernets of stored routes. With the IPv6
// host pairs the queries are the routes, they hit the long paths.
func BenchmarkLookupPrefix(b *testing.B) {
	for _, ds := range []struct {
		name      string
		routes    []netip.Prefix
		randomLen bool
	}{
		{"ip=v4/data=tier1", tier1.routes4(), true},
		{"ip=v6/data=tier1", tier1.routes6(), true},
		{"ip=v6/data=hostpairs", hostPairs6(), false},
	} {
		prng := rand.New(rand.NewPCG(8, 8))
		queries := make([]netip.Prefix, n)
		for i := range queries {
			r := ds.routes[prng.IntN(len(ds.routes))]
			bits := r.Bits()
			if ds.randomLen {
				bits = prng.IntN(r.Addr().BitLen() + 1)
			}
			queries[i], _ = randomAddrIn(prng, r).Prefix(bits)
		}

		for _, impl := range benchImpls {
			ops := load(impl.mk(), ds.routes).probes()
			b.Run(ds.name+"/op=LookupPrefix/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					benchSink = ops.lookupPrefix(queries, i)
				}
				perOp(b)
			})
			b.Run(ds.name+"/op=LookupPrefixLPM/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					benchSink = ops.lookupPrefixLPM(queries, i)
				}
				perOp(b)
			})
		}
	}
}

// BenchmarkOverlapsPrefix: the queries are addresses inside the routes
// with a random length, so mostly hits, found at different depths.
func BenchmarkOverlapsPrefix(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=v4/data=tier1", tier1.routes4()},
		{"ip=v6/data=tier1", tier1.routes6()},
		{"ip=v6/data=hostpairs", hostPairs6()},
	} {
		prng := rand.New(rand.NewPCG(12, 12))
		queries := make([]netip.Prefix, n)
		for i := range queries {
			r := ds.routes[prng.IntN(len(ds.routes))]
			queries[i], _ = randomAddrIn(prng, r).Prefix(prng.IntN(r.Addr().BitLen() + 1))
		}
		for _, impl := range benchImpls {
			ops := load(impl.mk(), ds.routes).probes()
			b.Run(ds.name+"/op=OverlapsPrefix/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					benchSink = ops.overlapsPrefix(queries, i)
				}
				perOp(b)
			})
		}
	}
}

// #####################################################
//  building and updating
// #####################################################

// insertSets are the data sets for building tables.
func insertSets() []struct {
	name   string
	routes []netip.Prefix
} {
	return []struct {
		name   string
		routes []netip.Prefix
	}{
		{"data=tier1-4", tier1.routes4()},
		{"data=tier1-6", tier1.routes6()},
		{"data=hostpairs-6", hostPairs6()},
		{"data=tier1-4in6", mapRoutes4in6(tier1.routes4())},
	}
}

// BenchmarkInsert builds a table from scratch.
func BenchmarkInsert(b *testing.B) {
	for _, ds := range insertSets() {
		for _, impl := range benchImpls {
			b.Run(ds.name+"/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					load(impl.mk(), ds.routes)
				}
			})
		}
	}
}

// BenchmarkMem reports the heap bytes per prefix as unit bytes/pfx. Its
// time per op would be the build time plus two GCs, so ns/op is suppressed;
// use the Insert benchmark for the build time.
func BenchmarkMem(b *testing.B) {
	for _, ds := range insertSets() {
		for _, impl := range benchImpls {
			b.Run(ds.name+"/impl="+impl.name, func(b *testing.B) {
				var startMem, endMem runtime.MemStats
				for b.Loop() {
					// the table lives in this iteration only: the table of
					// the previous one is garbage at the baseline, the new
					// one is kept alive through the second measurement
					runtime.GC()
					runtime.ReadMemStats(&startMem)
					tbl := load(impl.mk(), ds.routes)
					runtime.GC()
					runtime.ReadMemStats(&endMem)
					runtime.KeepAlive(tbl)
				}
				b.ReportMetric(float64(endMem.HeapAlloc-startMem.HeapAlloc)/float64(len(ds.routes)), "bytes/pfx")
				b.ReportMetric(0, "ns/op") // suppressed, see above
			})

			// the frozen copy alone, per prefix of the source table
			src := load(impl.mk(), ds.routes)
			b.Run(ds.name+"/impl="+impl.frozen, func(b *testing.B) {
				var startMem, endMem runtime.MemStats
				for b.Loop() {
					runtime.GC()
					runtime.ReadMemStats(&startMem)
					frozen := src.freeze()
					runtime.GC()
					runtime.ReadMemStats(&endMem)
					runtime.KeepAlive(frozen)
				}
				b.ReportMetric(float64(endMem.HeapAlloc-startMem.HeapAlloc)/float64(len(ds.routes)), "bytes/pfx")
				b.ReportMetric(0, "ns/op") // suppressed, see above
			})
			runtime.KeepAlive(src)
		}
	}
}

// BenchmarkFreeze: Table.Freeze and Lite.Freeze of a full table.
func BenchmarkFreeze(b *testing.B) {
	for _, ds := range insertSets() {
		for _, impl := range benchImpls {
			src := load(impl.mk(), ds.routes)
			b.Run(ds.name+"/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					src.freeze()
				}
			})
		}
	}
}

// BenchmarkFlap inserts and deletes a neighbor of an existing IPv6 host
// route, e.g. a flapping route.
func BenchmarkFlap(b *testing.B) {
	p1 := mpp("2001:db8::1/128")
	p2 := mpp("2001:db8::2/128")
	for _, impl := range benchImpls {
		b.Run("impl="+impl.name, func(b *testing.B) {
			tbl := impl.mk()
			tbl.insert(p1)
			b.ReportAllocs()
			for b.Loop() {
				tbl.insert(p2)
				tbl.delete(p2)
			}
		})
	}
}

// BenchmarkPersist updates and deletes random existing prefixes of the
// full tier1 tables persistently. The receiver stays the same, so each
// operation copies a fresh path.
func BenchmarkPersist(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=v4", tier1.routes4()},
		{"ip=v6", tier1.routes6()},
	} {
		prng := rand.New(rand.NewPCG(4, 4))
		pfxs := make([]netip.Prefix, n)
		for i := range pfxs {
			pfxs[i] = ds.routes[prng.IntN(len(ds.routes))]
		}

		for _, impl := range benchImpls {
			tbl := load(impl.mk(), ds.routes)
			b.Run(ds.name+"/op=InsertPersist/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					_ = tbl.insertPersist(pfxs[i&mask])
				}
			})
			b.Run(ds.name+"/op=DeletePersist/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					_ = tbl.deletePersist(pfxs[i&mask])
				}
			})
		}
	}
}

// BenchmarkTxn: a batch of 1000 updates of existing prefixes, as a chain of
// persistent inserts, as one transaction and in place for reference. In
// place destroys nothing, the values only change.
func BenchmarkTxn(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=v4", tier1.routes4()},
		{"ip=v6", tier1.routes6()},
	} {
		prng := rand.New(rand.NewPCG(5, 5))
		randomBatch := make([]netip.Prefix, 1000)
		for i := range randomBatch {
			randomBatch[i] = ds.routes[prng.IntN(len(ds.routes))]
		}
		// neighbors: the first 1000 routes in sorted order, like the routes
		// of one peer. They share their paths; the order itself hardly
		// matters, the same routes shuffled allocate exactly the same.
		neighborBatch := make([]netip.Prefix, 0, 1000)
		for pfx := range load(benchImpls[0].mk(), ds.routes).(tableBench).t.AllSorted() {
			neighborBatch = append(neighborBatch, pfx)
			if len(neighborBatch) == 1000 {
				break
			}
		}

		for _, impl := range benchImpls {
			base := load(impl.mk(), ds.routes)
			for _, batch := range []struct {
				name string
				pfxs []netip.Prefix
			}{
				{"batch=random", randomBatch},
				{"batch=neighbors", neighborBatch},
			} {
				b.Run(ds.name+"/"+batch.name+"/mode=persist/impl="+impl.name, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						pt := base
						for _, pfx := range batch.pfxs {
							pt = pt.insertPersist(pfx)
						}
					}
				})
				b.Run(ds.name+"/"+batch.name+"/mode=txn/impl="+impl.name, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						_ = base.txnInsert(batch.pfxs)
					}
				})
				b.Run(ds.name+"/"+batch.name+"/mode=inplace/impl="+impl.name, func(b *testing.B) {
					// the value alternates per batch, so that each update
					// really changes it, as in the other two modes, where
					// routeB replaces the routeA of base
					tbl := base.clone()
					val := false
					b.ReportAllocs()
					for b.Loop() {
						val = !val
						for _, pfx := range batch.pfxs {
							tbl.store(pfx, val)
						}
					}
				})
			}
		}
	}
}

// #####################################################
//  iterators and output
// #####################################################

// BenchmarkAll iterates the full tier1 table, in trie order and sorted.
func BenchmarkAll(b *testing.B) {
	routes := tier1All()
	for _, impl := range benchImpls {
		tbl := load(impl.mk(), routes)
		b.Run("op=All/impl="+impl.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchSink = tbl.all()
			}
		})
		b.Run("op=AllSorted/impl="+impl.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchSink = tbl.allSorted()
			}
		})
	}
}

// BenchmarkSuperSub: Supernets for the routes themselves (a few supernets
// each), Subnets for the routes shortened by up to 8 bits (a few subnets
// each), and the worst case with IPv6 host pairs.
func BenchmarkSuperSub(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=v4/data=tier1", tier1.routes4()},
		{"ip=v6/data=tier1", tier1.routes6()},
		{"ip=v6/data=hostpairs", hostPairs6()},
	} {
		prng := rand.New(rand.NewPCG(10, 10))
		supers := make([]netip.Prefix, n)
		subs := make([]netip.Prefix, n)
		for i := range n {
			r := ds.routes[prng.IntN(len(ds.routes))]
			supers[i] = r
			subs[i], _ = r.Addr().Prefix(r.Bits() - prng.IntN(min(r.Bits(), 8)+1))
		}

		for _, impl := range benchImpls {
			tbl := load(impl.mk(), ds.routes)
			b.Run(ds.name+"/op=Supernets/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					benchSink = tbl.supernets(supers[i&mask])
				}
			})
			b.Run(ds.name+"/op=Subnets/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					benchSink = tbl.subnets(subs[i&mask])
				}
			})
		}
	}
}

// BenchmarkFprint writes the full tier1 table as hierarchical tree.
func BenchmarkFprint(b *testing.B) {
	routes := tier1All()
	for _, impl := range benchImpls {
		tbl := load(impl.mk(), routes)
		b.Run("impl="+impl.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = tbl.fprint(io.Discard)
			}
		})
	}
}

// #####################################################
//  comparing two tables
// #####################################################

// BenchmarkEqual: two independently built equal tables, and two versions
// of one table that share all nodes except the paths of two updates. The
// second version replaces one route by an unrouted prefix of the same IP
// version, so that the sizes stay equal: with a different size Equal
// would return at once, without comparing a node.
func BenchmarkEqual(b *testing.B) {
	routes := tier1All()
	for _, impl := range benchImpls {
		x, y := load(impl.mk(), routes), load(impl.mk(), routes)
		b.Run("op=Equal/impl="+impl.name, func(b *testing.B) {
			for b.Loop() {
				_ = x.equal(y)
			}
		})

		gone := routes[1000]
		unrouted := mpp("192.0.2.0/24")
		if gone.Addr().Is6() {
			unrouted = mpp("2001:db8::/32")
		}
		v := x.deletePersist(gone).insertPersist(unrouted)
		if v.all() != x.all() || v.equal(x) {
			b.Fatal("EqualVersions: the versions must differ with equal sizes")
		}
		b.Run("op=EqualVersions/impl="+impl.name, func(b *testing.B) {
			for b.Loop() {
				_ = x.equal(v)
			}
		})
	}
}

// BenchmarkOverlaps: the full table against small tables of random routes,
// mostly overlapping, and of unrouted prefixes, not overlapping; and per
// IP version against random tables of growing size.
func BenchmarkOverlaps(b *testing.B) {
	routes := tier1All()
	prng := rand.New(rand.NewPCG(14, 14))
	hits := make([]netip.Prefix, 20)
	for i := range hits {
		hits[i] = routes[prng.IntN(len(routes))]
	}
	var misses []netip.Prefix
	for _, s := range []string{"2001:db8::/32", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "fd00::/8"} {
		misses = append(misses, mpp(s))
	}

	for _, impl := range benchImpls {
		big := load(impl.mk(), routes)
		hit, miss := load(impl.mk(), hits), load(impl.mk(), misses)
		b.Run("op=OverlapsHit/impl="+impl.name, func(b *testing.B) {
			for b.Loop() {
				_ = big.overlaps(hit)
			}
		})
		b.Run("op=OverlapsMiss/impl="+impl.name, func(b *testing.B) {
			for b.Loop() {
				_ = big.overlaps(miss)
			}
		})
	}

	// the size series: an overlap is found early or late, depending on
	// the random tables
	for _, ip := range []struct {
		name     string
		routes   []netip.Prefix
		random   func(*rand.Rand, int) []netip.Prefix
		overlaps func(a, b benchTable) bool
	}{
		{"ip=v4", tier1.routes4(), random.RealWorldPrefixes4, func(a, b benchTable) bool { return a.overlaps4(b) }},
		{"ip=v6", tier1.routes6(), random.RealWorldPrefixes6, func(a, b benchTable) bool { return a.overlaps6(b) }},
	} {
		for _, impl := range benchImpls {
			big := load(impl.mk(), ip.routes)
			for size := 1; size <= 1<<16; size *= 16 {
				other := load(impl.mk(), ip.random(rand.New(rand.NewPCG(42, 42)), size))
				b.Run(fmt.Sprintf("%s/op=OverlapsWith/size=%d/impl=%s", ip.name, size, impl.name), func(b *testing.B) {
					for b.Loop() {
						_ = ip.overlaps(big, other)
					}
				})
			}
		}
	}
}

// #####################################################
//  aggregation
// #####################################################

// BenchmarkAggregatePersist aggregates the full tier1 table.
func BenchmarkAggregatePersist(b *testing.B) {
	lite := load(liteBench{new(Lite)}, tier1All()).(liteBench).l
	b.Run("impl=Lite", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = lite.AggregatePersist()
		}
	})

	// with values: 13 next hops by the first octet, so that neighbors
	// often share one, as in a real routing table
	routes := make([]*benchRoute, 13)
	for i := range routes {
		routes[i] = &benchRoute{metric: i}
	}
	tbl := new(Table[*benchRoute])
	for _, pfx := range tier1All() {
		tbl.Insert(pfx, routes[int(pfx.Addr().AsSlice()[0])%13])
	}
	b.Run("impl=Table", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = tbl.AggregatePersist()
		}
	})
}

// #####################################################
//  frozen tables
// #####################################################

func (x tableBench) freeze() frozenBench { return frozenTableBench{x.t.Freeze()} }
func (x liteBench) freeze() frozenBench  { return frozenLiteBench{x.l.Freeze()} }

// frozenTableBench is frozenBench for Frozen[*benchRoute].
type frozenTableBench struct{ f *Frozen[*benchRoute] }

func (x frozenTableBench) probes() probeOps {
	f := x.f
	return probeOps{
		contains: func(ips []netip.Addr, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if f.Contains(ips[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
		lookup: func(ips []netip.Addr, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if _, ok := f.Lookup(ips[r>>probeShift]); ok {
					hits++
				}
			}
			return hits
		},
	}
}

// frozenLiteBench is frozenBench for LiteFrozen: only Contains.
type frozenLiteBench struct{ lf *LiteFrozen }

func (x frozenLiteBench) probes() probeOps {
	lf := x.lf
	return probeOps{
		contains: func(ips []netip.Addr, start int) (hits int) {
			for r, j := uint32(start), 0; j < batchSize; j++ {
				r = lcg(r)
				if lf.Contains(ips[r>>probeShift]) {
					hits++
				}
			}
			return hits
		},
	}
}
