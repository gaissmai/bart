// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"strconv"
	"testing"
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
