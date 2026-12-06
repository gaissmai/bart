// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bitset

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"sync"
	"testing"
)

// #####################################################
//  Benchmarks for BitSet256
//
//  Design notes:
//
//  - The operations are tiny and inlined, a single call takes about a
//    nanosecond or less. The loop overhead (index calculation, load of the
//    operands, store of the result) is part of the measured time, compare
//    the variants with each other (benchstat -col /impl), not absolute values.
//  - The operands are random sets from a large pool, so the branch predictor
//    cannot memorize the sequence. This matters for FirstSet, NextSet
//    and AndTop, whose branches depend on the data.
//  - The benchmarks run for sets with 1, 8, 16, 64, 128, 192 and 256 bits set, from a
//    sparse node to a completely full one. The word-wise operations without
//    branches do not depend on the density, they run only with 128 bits.
//  - Inside the body of a b.Loop loop the compiler does not inline calls
//    (Go 1.24+), a call there would measure a function call instead of the
//    inlined code of the trie. Each benchmark therefore calls a batch
//    function, which runs batchSize operations; inside it the methods are
//    inlined. The time is reported per operation as ns/op, see perOp. The
//    batch functions combine and return the results, so the compiler can't
//    drop the calls.
//  - impl=loop are loop based reference variants (see the test file), which
//    verify the claim in the source comments that the unrolled versions are
//    faster. impl=unrolled is the implementation in the package.
//  - OnesCount needs the POPCNT instruction. With the default GOAMD64=v1 the
//    compiler checks the CPU feature before every use, build with GOAMD64=v3
//    or higher for the numbers that matter for the library.
// #####################################################

const (
	// setCount random sets are generated per density, 128 KiB per slice.
	setCount = 1 << 12
	setMask  = setCount - 1

	// probeCount random indices, a power of two for cheap masking.
	probeCount = 1 << 16
	probeMask  = probeCount - 1
)

// benchDensities are the numbers of set bits per set.
var benchDensities = []int{1, 8, 16, 64, 128, 192, 256}

// benchInputs holds the random inputs. For every density there are two
// independent slices of sets, a and b, for the binary operations.
type benchInputs struct {
	a, b map[int][]BitSet256
	idxs []uint8
}

// benchData generates the inputs once, on first use.
var benchData = sync.OnceValue(func() *benchInputs {
	prng := rand.New(rand.NewPCG(1, 2))

	d := &benchInputs{
		a:    make(map[int][]BitSet256),
		b:    make(map[int][]BitSet256),
		idxs: make([]uint8, probeCount),
	}

	// exactly n random bits per set
	gen := func(n int) []BitSet256 {
		sets := make([]BitSet256, setCount)
		for i := range sets {
			for _, bit := range prng.Perm(256)[:n] {
				sets[i].Set(uint8(bit))
			}
		}
		return sets
	}

	for _, n := range benchDensities {
		d.a[n] = gen(n)
		d.b[n] = gen(n)
	}

	for i := range d.idxs {
		d.idxs[i] = uint8(prng.UintN(256))
	}

	return d
})

// batchSize is the number of operations per call of a batch function. The
// call itself is amortized over them.
const batchSize = 1024

// sinks keep the results of the batch functions alive.
var (
	benchSinkU8  uint8
	benchSinkInt int
	benchSinkSet BitSet256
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

// perBit reports the time per visited bit, for the iterations over sets
// with n bits.
func perBit(b *testing.B, n int) {
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/batchSize/float64(n), "ns/bit")
}

// b2u converts a bool for combining results.
func b2u(ok bool) uint8 {
	if ok {
		return 1
	}
	return 0
}

// eachDensity runs a sub-benchmark for every density.
func eachDensity(b *testing.B, run func(b *testing.B, n int, a, c []BitSet256)) {
	d := benchData()

	for _, n := range benchDensities {
		b.Run(fmt.Sprintf("bits=%d", n), func(b *testing.B) {
			run(b, n, d.a[n], d.b[n])
		})
	}
}

// #####################################################
//  batch functions
//
//  Each runs batchSize operations, on the sets and probes from start on,
//  and combines the results.
// #####################################################

func batchSet(s *BitSet256, idxs []uint8, start int) {
	for k := start; k < start+batchSize; k++ {
		s.Set(idxs[k&probeMask])
	}
}

func batchClear(s *BitSet256, idxs []uint8, start int) {
	for k := start; k < start+batchSize; k++ {
		s.Clear(idxs[k&probeMask])
	}
}

func batchTest(sets []BitSet256, idxs []uint8, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		r ^= b2u(sets[k&setMask].Test(idxs[k&probeMask]))
	}
	return r
}

func batchFirstSet(sets []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		i, ok := sets[k&setMask].FirstSet()
		r ^= i ^ b2u(ok)
	}
	return r
}

func batchFirstSetLoop(sets []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		i, ok := refFirstSetLoop(&sets[k&setMask])
		r ^= i ^ b2u(ok)
	}
	return r
}

func batchNextSet(sets []BitSet256, idxs []uint8, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		i, ok := sets[k&setMask].NextSet(idxs[k&probeMask])
		r ^= i ^ b2u(ok)
	}
	return r
}

func batchNextSetAfter(sets []BitSet256, idxs []uint8, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		i, ok := sets[k&setMask].NextSetAfter(idxs[k&probeMask])
		r ^= i ^ b2u(ok)
	}
	return r
}

func batchAndTop(a, c []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		i, ok := a[k&setMask].AndTop(&c[k&setMask])
		r ^= i ^ b2u(ok)
	}
	return r
}

func batchAndTopLoop(a, c []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		i, ok := refAndTopLoop(&a[k&setMask], &c[k&setMask])
		r ^= i ^ b2u(ok)
	}
	return r
}

func batchIterAll(sets []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		for idx := range sets[k&setMask].All() {
			r += idx
		}
	}
	return r
}

func batchIterAllEnumerate(sets []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		for pos, idx := range sets[k&setMask].AllEnumerate() {
			r += pos ^ idx
		}
	}
	return r
}

func batchIterAppendBits(sets []BitSet256, start int) (r uint8) {
	var buf [256]uint8
	for k := start; k < start+batchSize; k++ {
		for _, idx := range sets[k&setMask].AppendBits(buf[:0]) {
			r += idx
		}
	}
	return r
}

func batchIterBits(sets []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		for _, idx := range sets[k&setMask].Bits() {
			r += idx
		}
	}
	return r
}

// batchIterNextSetAfter is the loop form used in the trie code.
func batchIterNextSetAfter(sets []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		s := &sets[k&setMask]
		for i, ok := s.FirstSet(); ok; i, ok = s.NextSetAfter(i) {
			r += i
		}
	}
	return r
}

func batchAppendBits(sets []BitSet256, start int) (r int) {
	var buf [256]uint8
	for k := start; k < start+batchSize; k++ {
		r += len(sets[k&setMask].AppendBits(buf[:0]))
	}
	return r
}

func batchAnd(a, c []BitSet256, start int) (r BitSet256) {
	for k := start; k < start+batchSize; k++ {
		x := a[k&setMask].And(&c[k&setMask])
		r = r.Xor(&x)
	}
	return r
}

func batchOr(a, c []BitSet256, start int) (r BitSet256) {
	for k := start; k < start+batchSize; k++ {
		x := a[k&setMask].Or(&c[k&setMask])
		r = r.Xor(&x)
	}
	return r
}

func batchXor(a, c []BitSet256, start int) (r BitSet256) {
	for k := start; k < start+batchSize; k++ {
		x := a[k&setMask].Xor(&c[k&setMask])
		r = r.Xor(&x)
	}
	return r
}

func batchAlignedPairs(a []BitSet256, start int) (r BitSet256) {
	for k := start; k < start+batchSize; k++ {
		x := a[k&setMask].AlignedPairs()
		r = r.Xor(&x)
	}
	return r
}

func batchOverlaps(a, c []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		r ^= b2u(a[k&setMask].Overlaps(&c[k&setMask]))
	}
	return r
}

func batchIsEmpty(a []BitSet256, start int) (r uint8) {
	for k := start; k < start+batchSize; k++ {
		r ^= b2u(a[k&setMask].IsEmpty())
	}
	return r
}

func batchOnesCount(a []BitSet256, start int) (r int) {
	for k := start; k < start+batchSize; k++ {
		r += a[k&setMask].OnesCount()
	}
	return r
}

// #####################################################
//  Set, Clear, Test
// #####################################################

func BenchmarkBitSet256SetClearTest(b *testing.B) {
	d := benchData()

	// Set and Clear have no branches, the cost does not depend on the content.
	b.Run("Set", func(b *testing.B) {
		var s BitSet256
		for i := 0; b.Loop(); i += batchSize {
			batchSet(&s, d.idxs, i)
		}
		benchSinkSet = s
		perOp(b)
	})

	b.Run("Clear", func(b *testing.B) {
		var s BitSet256
		for i := range s {
			s[i] = ^uint64(0)
		}
		for i := 0; b.Loop(); i += batchSize {
			batchClear(&s, d.idxs, i)
		}
		benchSinkSet = s
		perOp(b)
	})

	b.Run("Test", func(b *testing.B) {
		sets := d.a[128]
		for i := 0; b.Loop(); i += batchSize {
			benchSinkU8 = batchTest(sets, d.idxs, i)
		}
		perOp(b)
	})
}

// #####################################################
//  FirstSet, NextSet, NextSetAfter, AndTop
// #####################################################

func BenchmarkBitSet256FirstSet(b *testing.B) {
	eachDensity(b, func(b *testing.B, _ int, a, _ []BitSet256) {
		b.Run("impl=unrolled", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchFirstSet(a, i)
			}
			perOp(b)
		})

		b.Run("impl=loop", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchFirstSetLoop(a, i)
			}
			perOp(b)
		})
	})
}

func BenchmarkBitSet256NextSet(b *testing.B) {
	idxs := benchData().idxs

	eachDensity(b, func(b *testing.B, _ int, a, _ []BitSet256) {
		b.Run("op=NextSet", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchNextSet(a, idxs, i)
			}
			perOp(b)
		})

		b.Run("op=NextSetAfter", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchNextSetAfter(a, idxs, i)
			}
			perOp(b)
		})
	})
}

func BenchmarkBitSet256AndTop(b *testing.B) {
	eachDensity(b, func(b *testing.B, _ int, a, c []BitSet256) {
		b.Run("impl=unrolled", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchAndTop(a, c, i)
			}
			perOp(b)
		})

		b.Run("impl=loop", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchAndTopLoop(a, c, i)
			}
			perOp(b)
		})
	})
}

// #####################################################
//  Iteration
// #####################################################

// BenchmarkBitSet256Iterate visits all set bits of a set in five ways: the
// two iterators, AppendBits into a buffer on the stack, Bits with an
// allocation, and the loop with FirstSet and NextSetAfter used in the trie
// code. ns/op is the time per set, ns/bit the time per visited bit.
func BenchmarkBitSet256Iterate(b *testing.B) {
	eachDensity(b, func(b *testing.B, n int, a, _ []BitSet256) {
		b.Run("impl=All", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchIterAll(a, i)
			}
			perOp(b)
			perBit(b, n)
		})

		b.Run("impl=AllEnumerate", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchIterAllEnumerate(a, i)
			}
			perOp(b)
			perBit(b, n)
		})

		b.Run("impl=AppendBits", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchIterAppendBits(a, i)
			}
			perOp(b)
			perBit(b, n)
		})

		b.Run("impl=Bits", func(b *testing.B) {
			ms := memStats()
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchIterBits(a, i)
			}
			perOp(b)
			perOpAllocs(b, ms)
			perBit(b, n)
		})

		b.Run("impl=NextSetAfter", func(b *testing.B) {
			for i := 0; b.Loop(); i += batchSize {
				benchSinkU8 = batchIterNextSetAfter(a, i)
			}
			perOp(b)
			perBit(b, n)
		})
	})
}

// BenchmarkBitSet256AppendBits measures the conversion alone, without
// visiting the result, into a buffer on the stack.
func BenchmarkBitSet256AppendBits(b *testing.B) {
	eachDensity(b, func(b *testing.B, n int, a, _ []BitSet256) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkInt = batchAppendBits(a, i)
		}
		perOp(b)
		perBit(b, n)
	})
}

// #####################################################
//  Word-wise operations
// #####################################################

// BenchmarkBitSet256WordOps measures the operations that work on the four
// words without branches. The cost does not depend on the density.
func BenchmarkBitSet256WordOps(b *testing.B) {
	d := benchData()
	a, c := d.a[128], d.b[128]

	b.Run("And", func(b *testing.B) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkSet = batchAnd(a, c, i)
		}
		perOp(b)
	})

	b.Run("Or", func(b *testing.B) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkSet = batchOr(a, c, i)
		}
		perOp(b)
	})

	b.Run("Xor", func(b *testing.B) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkSet = batchXor(a, c, i)
		}
		perOp(b)
	})

	b.Run("AlignedPairs", func(b *testing.B) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkSet = batchAlignedPairs(a, i)
		}
		perOp(b)
	})

	b.Run("Overlaps", func(b *testing.B) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkU8 = batchOverlaps(a, c, i)
		}
		perOp(b)
	})

	b.Run("IsEmpty", func(b *testing.B) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkU8 = batchIsEmpty(a, i)
		}
		perOp(b)
	})

	b.Run("OnesCount", func(b *testing.B) {
		for i := 0; b.Loop(); i += batchSize {
			benchSinkInt = batchOnesCount(a, i)
		}
		perOp(b)
	})
}
