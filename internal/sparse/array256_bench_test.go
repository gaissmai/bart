// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package sparse

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
)

// #####################################################
//  Benchmarks for Array256
//
//  Design notes:
//
//  - The probe sequences are long (1 MiB of uint8) and random. A short or
//    repeating sequence is memorized by the branch predictor and would hide
//    the cost of data dependent branches.
//  - The "fixed" probe repeats one index. It is the fully predictable best
//    case and only meant as a lower bound.
//  - Every benchmark runs for several fill levels, from a sparse trie node
//    to a completely full one.
//  - Inside the body of a b.Loop loop the compiler does not inline calls
//    (Go 1.24+), a call there would measure a function call instead of the
//    inlined code of the trie. Each benchmark therefore calls a batch
//    function, which runs batchSize operations; inside it the methods are
//    inlined. The time is reported per operation as ns/op, see perOp. The
//    batch functions combine and return the results, so the compiler can't
//    drop the calls.
// #####################################################

const (
	// probeCount probes are generated per benchmark, a power of two for cheap masking.
	probeCount = 1 << 20
	probeMask  = probeCount - 1
)

// fills are the numbers of occupied slots.
var fills = []int{8, 40, 128, 256}

// batchSize is the number of operations per call of a batch function. The
// call itself is amortized over them.
const batchSize = 1024

// sinks keep the results of the batch functions alive.
var (
	sinkInt  int
	sinkBool bool
)

// perOp reports the time per single operation as ns/op, it replaces the
// time per batch.
func perOp(b *testing.B) {
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/batchSize, "ns/op")
}

// perOpAllocs reports the heap allocations per single operation, counted
// since before, on the same unit as perOp: one call of the measured
// method. The built-in B/op and allocs/op of ReportAllocs or -benchmem
// count per batch of batchSize, and testing prints them as integers, an
// amortized 0.06 allocations would show as 0. So the units are B/call and
// allocs/call.
func perOpAllocs(b *testing.B, before *runtime.MemStats) {
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	ops := float64(b.N) * batchSize
	b.ReportMetric(float64(after.Mallocs-before.Mallocs)/ops, "allocs/call")
	b.ReportMetric(float64(after.TotalAlloc-before.TotalAlloc)/ops, "B/call")
}

// memStats returns the current memory statistics, the start for perOpAllocs.
func memStats() *runtime.MemStats {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return &ms
}

// #####################################################
//  helpers
// #####################################################

// pick returns n distinct indices in random order.
func pick(prng *rand.Rand, n int) []uint8 {
	perm := prng.Perm(256)

	idxs := make([]uint8, n)
	for k := range idxs {
		idxs[k] = uint8(perm[k])
	}
	return idxs
}

// absentOf returns the indices in [0..255] that are not in present.
func absentOf(present []uint8) []uint8 {
	var in [256]bool
	for _, i := range present {
		in[i] = true
	}

	var out []uint8
	for i := range 256 {
		if !in[i] {
			out = append(out, uint8(i))
		}
	}
	return out
}

// probesFrom returns probeCount random picks from idxs.
func probesFrom(prng *rand.Rand, idxs []uint8) []uint8 {
	p := make([]uint8, probeCount)
	for k := range p {
		p[k] = idxs[prng.IntN(len(idxs))]
	}
	return p
}

// fixedProbes returns probeCount times the same index.
func fixedProbes(idx uint8) []uint8 {
	p := make([]uint8, probeCount)
	for k := range p {
		p[k] = idx
	}
	return p
}

// newFilled builds an Array256 by inserting the indices in the given order.
func newFilled(idxs []uint8) *Array256[int] {
	a := new(Array256[int])
	for k, i := range idxs {
		a.InsertAt(i, k)
	}
	return a
}

type ordering struct {
	name string
	idxs []uint8
}

// orderingsOf returns the given random order plus the ascending and the
// descending order of the same indices.
func orderingsOf(random []uint8) []ordering {
	asc := slices.Clone(random)
	slices.Sort(asc)

	desc := slices.Clone(asc)
	slices.Reverse(desc)

	return []ordering{
		{"random", random},
		{"ascending", asc},
		{"descending", desc},
	}
}

// #####################################################
//  batch functions
//
//  Each runs batchSize operations and combines the results. The functions
//  with a counter k continue a sequence across the calls: after n
//  operations the array is reset, the reset is part of the measured time.
// #####################################################

func batchMustGet(a *Array256[int], probes []uint8, start int) (r int) {
	for k := start; k < start+batchSize; k++ {
		r ^= a.MustGet(probes[k&probeMask])
	}
	return r
}

func batchGet(a *Array256[int], probes []uint8, start int) (r int) {
	for k := start; k < start+batchSize; k++ {
		v, ok := a.Get(probes[k&probeMask])
		if ok {
			r ^= v
		}
	}
	return r
}

func batchTestMustGet(a *Array256[int], probes []uint8, start int) (r int) {
	for k := start; k < start+batchSize; k++ {
		idx := probes[k&probeMask]
		if a.Test(idx) {
			r ^= a.MustGet(idx)
		}
	}
	return r
}

// batchGrow inserts idxs[*k], idxs[*k+1], ... and starts over with an
// empty array after n inserts. With keepCap the backing array of items is
// reused, otherwise it is dropped and items has to grow again.
func batchGrow(a *Array256[int], idxs []uint8, n int, k *int, keepCap bool) (r bool) {
	for range batchSize {
		if *k == n {
			if keepCap {
				*a = Array256[int]{items: a.items[:0]} // clear bitset and rank cache
			} else {
				*a = Array256[int]{} // drop the backing array
			}
			*k = 0
		}
		r = r != a.InsertAt(idxs[*k], *k)
		*k++
	}
	return r
}

func batchOverwrite(a *Array256[int], probes []uint8, start int) (r bool) {
	for k := start; k < start+batchSize; k++ {
		r = r != a.InsertAt(probes[k&probeMask], k)
	}
	return r
}

// batchShrink deletes idxs[*k], idxs[*k+1], ... and restores the full array
// after n deletes, reusing the backing array of items.
func batchShrink(a, full *Array256[int], idxs []uint8, n int, k *int) (r int) {
	for range batchSize {
		if *k == n {
			a.BitSet256 = full.BitSet256
			a.cum = full.cum
			a.items = a.items[:n]
			copy(a.items, full.items)
			*k = 0
		}
		v, _ := a.DeleteAt(idxs[*k])
		r ^= v
		*k++
	}
	return r
}

func batchDeleteAbsent(a *Array256[int], probes []uint8, start int) (r bool) {
	for k := start; k < start+batchSize; k++ {
		_, ok := a.DeleteAt(probes[k&probeMask])
		r = r != ok
	}
	return r
}

// #####################################################
//  reads
// #####################################################

// BenchmarkArray256Read measures the lookup of a slot, with MustGet, with
// Get and with the Test+MustGet pair used by the trie traversal.
func BenchmarkArray256Read(b *testing.B) {
	for _, n := range fills {
		prng := rand.New(rand.NewPCG(uint64(n), 1))

		present := pick(prng, n)
		a := newFilled(present)

		probeSets := []struct {
			name   string
			probes []uint8
		}{
			{"hit", probesFrom(prng, present)},
			{"fixed", fixedProbes(present[0])},
		}

		for _, ps := range probeSets {
			probes := ps.probes
			prefix := fmt.Sprintf("n=%d/probe=%s", n, ps.name)

			b.Run(prefix+"/form=MustGet", func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					sinkInt = batchMustGet(a, probes, i)
				}
				perOp(b)
			})

			b.Run(prefix+"/form=Get", func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					sinkInt = batchGet(a, probes, i)
				}
				perOp(b)
			})

			b.Run(prefix+"/form=Test+MustGet", func(b *testing.B) {
				for i := 0; b.Loop(); i += batchSize {
					sinkInt = batchTestMustGet(a, probes, i)
				}
				perOp(b)
			})
		}
	}
}

// #####################################################
//  writes
// #####################################################

// BenchmarkArray256InsertAt measures inserting new slots and overwriting
// existing ones.
//
//   - op=grow-alloc: from empty to n items, the items slice has to grow
//     (allocations included, see allocs/op, per batch).
//   - op=grow: the same, but the capacity of items is reused, so only the
//     shifting of the items and the update of the rank cache is measured.
//     The orders differ in the amount of shifting: ascending appends at
//     the end, descending always inserts at the front.
//   - op=overwrite: all slots exist, no shifting and no rank cache update.
//
// The measured time is per InsertAt, the reset after n inserts is included
// and amortized over n operations.
func BenchmarkArray256InsertAt(b *testing.B) {
	for _, n := range fills {
		prng := rand.New(rand.NewPCG(uint64(n), 3))

		order := pick(prng, n)
		orders := orderingsOf(order)

		b.Run(fmt.Sprintf("n=%d/op=grow-alloc/order=random", n), func(b *testing.B) {
			var a Array256[int]
			k := 0
			ms := memStats()
			for b.Loop() {
				sinkBool = batchGrow(&a, order, n, &k, false)
			}
			perOp(b)
			perOpAllocs(b, ms)
		})

		for _, o := range orders {
			idxs := o.idxs

			b.Run(fmt.Sprintf("n=%d/op=grow/order=%s", n, o.name), func(b *testing.B) {
				a := Array256[int]{items: make([]int, 0, n)}
				k := 0
				for b.Loop() {
					sinkBool = batchGrow(&a, idxs, n, &k, true)
				}
				perOp(b)
			})
		}

		b.Run(fmt.Sprintf("n=%d/op=overwrite", n), func(b *testing.B) {
			a := newFilled(order)
			probes := probesFrom(prng, order)
			for i := 0; b.Loop(); i += batchSize {
				sinkBool = batchOverwrite(a, probes, i)
			}
			perOp(b)
		})
	}
}

// BenchmarkArray256DeleteAt measures removing existing slots and deleting
// indices that are not present.
//
//   - op=shrink: from n items to empty. The orders differ in the amount of
//     shifting: descending removes the last item, ascending always the first.
//   - op=absent: the index is not set, only the bit test is executed.
//     Not available for n=256.
//
// The measured time is per DeleteAt, the restore of the full array after n
// deletes (a copy of n items) is included and amortized over n operations.
func BenchmarkArray256DeleteAt(b *testing.B) {
	for _, n := range fills {
		prng := rand.New(rand.NewPCG(uint64(n), 4))

		present := pick(prng, n)
		full := newFilled(present)

		for _, o := range orderingsOf(present) {
			idxs := o.idxs

			b.Run(fmt.Sprintf("n=%d/op=shrink/order=%s", n, o.name), func(b *testing.B) {
				a := full.Clone(nil)
				k := 0
				for b.Loop() {
					sinkInt = batchShrink(a, full, idxs, n, &k)
				}
				perOp(b)
			})
		}

		if absent := absentOf(present); len(absent) > 0 {
			probes := probesFrom(prng, absent)

			b.Run(fmt.Sprintf("n=%d/op=absent", n), func(b *testing.B) {
				a := full.Clone(nil)
				for i := 0; b.Loop(); i += batchSize {
					sinkBool = batchDeleteAbsent(a, probes, i)
				}
				perOp(b)
			})
		}
	}
}
