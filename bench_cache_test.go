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
//	op=contains: Lite.Contains, independent lookups, the CPU overlaps them
//	             (throughput, as in BenchmarkLookup).
//	op=chase:    Table[int].Lookup, the next probe index depends on the
//	             looked up value, so every lookup waits for the previous
//	             one (latency). The values are 0, the compiler can't know.
//
//	go test -run='^$' -bench='^BenchmarkCacheSweep$' -cpu=1 -count=6 .
//	benchstat -row /probes -col /op
func BenchmarkCacheSweep(b *testing.B) {
	routes := tier1.routes4()

	lite := new(Lite)
	tbl := new(Table[int])
	for _, pfx := range routes {
		lite.Insert(pfx)
		tbl.Insert(pfx, 0)
	}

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

		b.Run(name+"/op=contains", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepContains(lite, ips, i, mask)
			}
			perOp(b)
		})

		b.Run(name+"/op=chase", func(b *testing.B) {
			k := 0
			for b.Loop() {
				k = sweepChase(tbl, ips, k, mask)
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
// benchstat scales it to KiB and MiB.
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
//	benchstat -row /prefixes -col /op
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

		b.Run(name+"/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookup(tbl, ips, i, mask)
			}
			perOp(b)
			b.ReportMetric(tableBytes, "B")
		})

		b.Run(name+"/op=chase", func(b *testing.B) {
			k := 0
			for b.Loop() {
				k = sweepChase(tbl, ips, k, mask)
			}
			cacheSweepSink = k
			perOp(b)
			b.ReportMetric(tableBytes, "B")
		})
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

// sweepContains runs batchSize independent lookups.
func sweepContains(l *Lite, ips []netip.Addr, start, mask int) (hits int) {
	for k := start; k < start+batchSize; k++ {
		if l.Contains(ips[k&mask]) {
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
