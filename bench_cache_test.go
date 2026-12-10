// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"runtime"
	"strconv"
	"testing"

	"github.com/gaissmai/bart/internal/tests/random"
)

// cacheSweepSink keeps the results alive.
var cacheSweepSink int

// BenchmarkCacheSweep looks up the full tier1 IPv4 table with probe sets of
// growing size. The table stays the same, only the part of it that the
// probes touch grows: with few probes the touched nodes fit into L1/L2,
// with more into L3, and once the probes cover the whole table its full
// size counts. Plotted as ns/op over probes, the steps show the caches.
//
//	op=lookup: independent lookups, the CPU overlaps them (throughput)
//	op=chase:  the next probe index depends on the looked up value, so
//	           every lookup waits for the previous one (latency). The
//	           values are 0, the compiler can't know.
//
// Both use Lookup, so the two columns differ only in the dependency, not
// in the work per lookup. Contains would stop at the first covering
// prefix, Lookup always descends to the longest match.
//
//	impl=Table:  Table[int].Lookup
//	impl=Frozen: the same table frozen, Frozen[int].Lookup: half the
//	             memory and direct pointing, fewer levels to wait for
//
//	go test -run='^$' -bench='^BenchmarkCacheSweep$' -cpu=1 -count=6 .
//	benchstat -row /probes -col /impl,/op
func BenchmarkCacheSweep(b *testing.B) {
	routes := tier1.routes4()

	tbl := new(Table[int])
	for _, pfx := range routes {
		tbl.Insert(pfx, 0)
	}
	frz := tbl.Freeze()

	// probes: random addresses in random stored prefixes, all hits
	prng := rand.New(rand.NewPCG(7, 7))
	const maxProbes = 1 << 22
	all := make([]netip.Addr, maxProbes)
	for i := range all {
		all[i] = randomAddrIn(prng, routes[prng.IntN(len(routes))])
	}

	for p := 1 << 8; p <= maxProbes; p <<= 2 {
		ips := all[:p]
		mask := p - 1
		name := "probes=" + strconv.Itoa(p)

		b.Run(name+"/impl=Table/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookup(tbl, ips, i, mask)
			}
			perOp(b)
		})

		b.Run(name+"/impl=Table/op=chase", func(b *testing.B) {
			k := 0
			for b.Loop() {
				k = sweepChase(tbl, ips, k, mask)
			}
			cacheSweepSink = k
			perOp(b)
		})

		b.Run(name+"/impl=Frozen/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookupFrozen(frz, ips, i, mask)
			}
			perOp(b)
		})

		b.Run(name+"/impl=Frozen/op=chase", func(b *testing.B) {
			k := 0
			for b.Loop() {
				k = sweepChaseFrozen(frz, ips, k, mask)
			}
			cacheSweepSink = k
			perOp(b)
		})
	}
}

// BenchmarkCacheSweepSize does it the other way round: the probe set stays
// large, 1M addresses, and the table grows, from 8k to 4M synthetic IPv6
// prefixes (random lengths /16 to /56 in 2000::/3), from about 0.8 MiB to
// more than 300 MiB. The largest tables exceed every L3, so the DRAM step
// shows up as well. The metric B is the heap of the table in bytes,
// benchstat scales it to KiB and MiB. impl=Frozen freezes the table of
// each size, B is then the heap of the frozen copy: the DRAM step moves to
// larger tables.
//
// Both variants use Lookup, which always descends to the longest match.
// Contains would stop at the first covering prefix, and in a synthetic
// table full of short prefixes that is almost always near the root: the
// larger the table, the faster Contains, which says nothing about caches.
//
//	op=lookup: independent lookups (throughput)
//	op=chase:  dependent lookups (latency), see BenchmarkCacheSweep
//
// The table is built once and grows from size to size, a run takes a few
// minutes, most of it for the inserts.
//
//	go test -run='^$' -bench='^BenchmarkCacheSweepSize$' -cpu=1 -count=6 -timeout=60m .
//	benchstat -row /prefixes -col /impl,/op
func BenchmarkCacheSweepSize(b *testing.B) {
	const (
		minPrefixes = 1 << 13
		maxPrefixes = 1 << 22
		numProbes   = 1 << 20
	)
	prng := rand.New(rand.NewPCG(9, 9))
	pfxs := random.RealWorldPrefixes6(prng, maxPrefixes)

	ips := make([]netip.Addr, numProbes)

	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	heapBefore := ms.HeapAlloc

	tbl := new(Table[int])
	inserted := 0

	for n := minPrefixes; n <= maxPrefixes; n <<= 1 {
		for ; inserted < n; inserted++ {
			tbl.Insert(pfxs[inserted], 0)
		}
		runtime.GC()
		runtime.ReadMemStats(&ms)
		tableBytes := float64(ms.HeapAlloc - heapBefore)

		// random addresses in random prefixes of this table, all hits
		for i := range ips {
			ips[i] = randomAddrIn(prng, pfxs[prng.IntN(n)])
		}
		mask := numProbes - 1
		name := "prefixes=" + strconv.Itoa(n)

		b.Run(name+"/impl=Table/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookup(tbl, ips, i, mask)
			}
			perOp(b)
			b.ReportMetric(tableBytes, "B")
		})

		b.Run(name+"/impl=Table/op=chase", func(b *testing.B) {
			k := 0
			for b.Loop() {
				k = sweepChase(tbl, ips, k, mask)
			}
			cacheSweepSink = k
			perOp(b)
			b.ReportMetric(tableBytes, "B")
		})

		// the frozen copy of this size, its heap measured on its own; it
		// is dropped before the table grows, so that the next tableBytes
		// does not count it
		runtime.GC()
		runtime.ReadMemStats(&ms)
		beforeFreeze := ms.HeapAlloc
		frz := tbl.Freeze()
		runtime.GC()
		runtime.ReadMemStats(&ms)
		frozenBytes := float64(ms.HeapAlloc - beforeFreeze)

		b.Run(name+"/impl=Frozen/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookupFrozen(frz, ips, i, mask)
			}
			perOp(b)
			b.ReportMetric(frozenBytes, "B")
		})

		b.Run(name+"/impl=Frozen/op=chase", func(b *testing.B) {
			k := 0
			for b.Loop() {
				k = sweepChaseFrozen(frz, ips, k, mask)
			}
			cacheSweepSink = k
			perOp(b)
			b.ReportMetric(frozenBytes, "B")
		})
		runtime.KeepAlive(frz)
	}
}

// sweepLookup runs batchSize independent lookups with Table.Lookup.
func sweepLookup(t *Table[int], ips []netip.Addr, start, mask int) (hits int) {
	for k := start; k < start+batchSize; k++ {
		if _, ok := t.Lookup(ips[k&mask]); ok {
			hits++
		}
	}
	return hits
}

// sweepChase runs batchSize dependent lookups. The probes are read in
// order, so the probe slice itself streams through the prefetcher and
// only the trie is a cache question; the stored value (0) makes each
// index depend on the previous lookup.
func sweepChase(t *Table[int], ips []netip.Addr, k, mask int) int {
	for range batchSize {
		v, _ := t.Lookup(ips[k])
		k = (k + 1 + v) & mask
	}
	return k
}

// sweepLookupFrozen and sweepChaseFrozen are sweepLookup and sweepChase
// for a frozen table. A copy, not a generic function or an interface: a
// generic method call on a pointer type and an interface call are both
// indirect, the comparison of Table and Frozen would include that cost.
func sweepLookupFrozen(f *Frozen[int], ips []netip.Addr, start, mask int) (hits int) {
	for k := start; k < start+batchSize; k++ {
		if _, ok := f.Lookup(ips[k&mask]); ok {
			hits++
		}
	}
	return hits
}

func sweepChaseFrozen(f *Frozen[int], ips []netip.Addr, k, mask int) int {
	for range batchSize {
		v, _ := f.Lookup(ips[k])
		k = (k + 1 + v) & mask
	}
	return k
}
