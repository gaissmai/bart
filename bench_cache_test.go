// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/bits"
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
// Up to 64Ki probes, for the chase up to 4Ki, they are drawn in a random
// order, so that the branch predictor can't learn the lookups by heart,
// see lcg, probeShiftOf and chaseShiftOf.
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
		shift, chaseShift := probeShiftOf(p), chaseShiftOf(p)
		name := "probes=" + strconv.Itoa(p)

		b.Run(name+"/impl=Table/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookup(tbl, ips, i, shift)
			}
			perOp(b)
		})

		b.Run(name+"/impl=Table/op=chase", func(b *testing.B) {
			var k uint32
			for b.Loop() {
				k = sweepChase(tbl, ips, k, chaseShift)
			}
			cacheSweepSink = int(k)
			perOp(b)
		})

		b.Run(name+"/impl=Frozen/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookupFrozen(frz, ips, i, shift)
			}
			perOp(b)
		})

		b.Run(name+"/impl=Frozen/op=chase", func(b *testing.B) {
			var k uint32
			for b.Loop() {
				k = sweepChaseFrozen(frz, ips, k, chaseShift)
			}
			cacheSweepSink = int(k)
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
		shift := probeShiftOf(numProbes)
		name := "prefixes=" + strconv.Itoa(n)

		b.Run(name+"/impl=Table/op=lookup", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				cacheSweepSink = sweepLookup(tbl, ips, i, shift)
			}
			perOp(b)
			b.ReportMetric(tableBytes, "B")
		})

		b.Run(name+"/impl=Table/op=chase", func(b *testing.B) {
			var k uint32
			for b.Loop() {
				k = sweepChase(tbl, ips, k, shift)
			}
			cacheSweepSink = int(k)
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
				cacheSweepSink = sweepLookupFrozen(frz, ips, i, shift)
			}
			perOp(b)
			b.ReportMetric(frozenBytes, "B")
		})

		b.Run(name+"/impl=Frozen/op=chase", func(b *testing.B) {
			var k uint32
			for b.Loop() {
				k = sweepChaseFrozen(frz, ips, k, shift)
			}
			cacheSweepSink = int(k)
			perOp(b)
			b.ReportMetric(frozenBytes, "B")
		})
		runtime.KeepAlive(frz)
	}
}

// probeShiftOf is the shift of lcg for p probes, a power of two:
// r>>probeShiftOf(p) is an index below p. Up to 64Ki probes the sweeps
// draw them in a random order, see lcg; the probe slice is then at most
// 1.5 MiB and stays in L2. More probes are read in order, 0 is returned:
// the slice streams through the prefetcher, a random read of it would be a
// cache miss of its own, and so many lookups are too many to learn.
func probeShiftOf(p int) uint {
	if p > 1<<16 {
		return 0
	}
	return uint(33 - bits.Len(uint(p)))
}

// chaseShiftOf is probeShiftOf for the chase, but only up to 4Ki probes.
// A chase waits for every lookup, and for the load of the next probe too:
// a random read of a larger probe slice, up to 1.5 MiB, would often come
// from L3, 10 to 15 ns on the latency of every lookup. 4Ki probes are at
// most 96 KiB and stay in L1/L2; more are read in order, the prefetcher
// delivers them ahead.
func chaseShiftOf(p int) uint {
	if p > 1<<12 {
		return 0
	}
	return probeShiftOf(p)
}

// sweepLookup runs batchSize independent lookups with Table.Lookup, in a
// random order if shift > 0, else in order.
func sweepLookup(t *Table[int], ips []netip.Addr, start int, shift uint) (hits int) {
	if shift == 0 {
		mask := len(ips) - 1
		for k := start; k < start+batchSize; k++ {
			if _, ok := t.Lookup(ips[k&mask]); ok {
				hits++
			}
		}
		return hits
	}
	for r, j := uint32(start), 0; j < batchSize; j++ {
		r = lcg(r)
		if _, ok := t.Lookup(ips[r>>shift]); ok {
			hits++
		}
	}
	return hits
}

// sweepChase runs batchSize dependent lookups: the stored value (0) goes
// into the next index, so each lookup waits for the previous one. If
// shift > 0, s is the full 32-bit state of lcg and the value goes into it:
// the state of the index alone, a few bits, would run into a short cycle
// of a few probes. Else s is the index of the next probe in order.
func sweepChase(t *Table[int], ips []netip.Addr, s uint32, shift uint) uint32 {
	if shift == 0 {
		mask := uint32(len(ips) - 1)
		for range batchSize {
			v, _ := t.Lookup(ips[s])
			s = (s + 1 + uint32(v)) & mask
		}
		return s
	}
	for range batchSize {
		v, _ := t.Lookup(ips[s>>shift])
		s = lcg(s + uint32(v))
	}
	return s
}

// sweepLookupFrozen and sweepChaseFrozen are sweepLookup and sweepChase
// for a frozen table. A copy, not a generic function or an interface: a
// generic method call on a pointer type and an interface call are both
// indirect, the comparison of Table and Frozen would include that cost.
func sweepLookupFrozen(f *Frozen[int], ips []netip.Addr, start int, shift uint) (hits int) {
	if shift == 0 {
		mask := len(ips) - 1
		for k := start; k < start+batchSize; k++ {
			if _, ok := f.Lookup(ips[k&mask]); ok {
				hits++
			}
		}
		return hits
	}
	for r, j := uint32(start), 0; j < batchSize; j++ {
		r = lcg(r)
		if _, ok := f.Lookup(ips[r>>shift]); ok {
			hits++
		}
	}
	return hits
}

func sweepChaseFrozen(f *Frozen[int], ips []netip.Addr, s uint32, shift uint) uint32 {
	if shift == 0 {
		mask := uint32(len(ips) - 1)
		for range batchSize {
			v, _ := f.Lookup(ips[s])
			s = (s + 1 + uint32(v)) & mask
		}
		return s
	}
	for range batchSize {
		v, _ := f.Lookup(ips[s>>shift])
		s = lcg(s + uint32(v))
	}
	return s
}

// TestProbeShift checks the shifts of lcg: every index below the number of
// probes, every probe drawn.
func TestProbeShift(t *testing.T) {
	t.Parallel()
	if 1<<(32-probeShift) != n {
		t.Fatalf("probeShift %d does not fit n %d", probeShift, n)
	}
	for _, p := range []int{1 << 8, 1 << 10, 1 << 16} {
		shift := probeShiftOf(p)
		seen := make([]bool, p)
		r := uint32(0)
		for range 16 * p {
			r = lcg(r)
			i := r >> shift
			if int(i) >= p {
				t.Fatalf("p=%d: index %d out of range", p, i)
			}
			seen[i] = true
		}
		for i, ok := range seen {
			if !ok {
				t.Fatalf("p=%d: probe %d never drawn", p, i)
			}
		}
	}
	if probeShiftOf(1<<18) != 0 {
		t.Fatal("more than 64Ki probes must be read in order")
	}
	if chaseShiftOf(1<<12) != probeShiftOf(1<<12) || chaseShiftOf(1<<14) != 0 {
		t.Fatal("the chase draws at random up to 4Ki probes, more in order")
	}
}
