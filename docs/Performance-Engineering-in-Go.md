# 12. Performance Engineering in Go

> **In short:** a lookup in a full Internet table takes 8 to 37 ns. That
> leaves no room for a single unnecessary function call or heap
> allocation. In Go this mostly means one thing: **inlining**. This chapter
> shows how the Go compiler decides what to inline, why generics and
> imports matter, how to check the machine code, what a branch without a
> pattern costs, how to write benchmarks that measure what users run, and
> which ideas were measured and thrown away.

## The budget

On the EPYC, `Contains` takes 15.3 ns for IPv4 and 27.5 ns for IPv6,
`Lookup` 17.7 and 37.6 ns, for addresses that match, in the caches (see
[Home](index.md)). That is less than two hundred clock cycles for the whole
walk: descend up to 4 or 16 levels, test a bitset, compute a rank,
follow a pointer.

In that budget two things are expensive:

- **A function call.** The call itself is cheap, but it ends the
  optimization at the call boundary: arguments go to registers, values
  that are live across the call are saved and reloaded, and nothing is
  combined across the boundary. In a loop that runs 4 or 16 times per
  lookup, this adds up.
- **A heap allocation.** It costs time, and it costs the garbage collector
  later. A lookup in BART allocates nothing.

Both are decided by the compiler, not by the source code. So the source has
to be written in a way that lets the compiler do the right thing, and a test
has to check that it really does.

## Inlining is decided at the call site

The Go compiler *inlines* a function: it copies the function body into
the caller instead of calling it. Whether it does that depends on the
**inline cost** of the function, roughly the number of nodes in its
syntax tree.

The decision is made **at each call site**, in
[`inlineCostOK`](https://github.com/golang/go/blob/go1.24.7/src/cmd/compile/internal/inline/inl.go#L901) of the compiler. Two conditions
must hold there:

- **The cost fits the limit of this call site.** The limit is **80**. In a
  very large caller, more than 5,000 nodes, it drops to 20. Closures get
  twice the limit, and profile-guided optimization can raise it for hot
  call sites. BART relies on none of these exceptions.
- **The compiler has the body.** For a function from another package, the
  body must be in the export data of a package that the caller imports.
  `-m` does not show this condition, the next section shows why it
  matters.

`go build -gcflags=all=-m=2 .` shows the costs, with `all=` also for the
functions of the imported packages. The helpers on the lookup path:

| function | cost |
|---|---:|
| `nodes.Prefixes.Covers` | 21 |
| `nodes.OctetsToU128` | 31 |
| `sparse.Array256.Get` | 49 |
| `netip.Addr.AsSlice` | 53 |
| `nodes.Leaf.Covers` | 58 |
| `nodes.Skip.Covers` | 72 |

All of them are inlined into `Table.Contains`, the walk calls no function:

![The hot path is inlined into one function](images/inline-hotpath.svg)

Some of the source is shaped by this budget:

- **`sparse.Array256.Get` inlines its helpers by hand.** It needs the
  presence test and the rank (see [5. Popcount Compression](Popcount-Compression.md)).
  Both exist as methods, but `Get` repeats their two lines and loads the
  bitset word only once. With cost 49 it stays well below the budget, a
  test in `internal/sparse` makes sure that it stays there.
- **The walk is written in `Table.Contains` itself,** not as a method of
  the root node. `Table.Contains` is far too large to be inlined (cost 478),
  so a method on the node would cost a second, real call per lookup.
- **Small wrappers inline into user code.** `Lite.Contains` only forwards
  to the walk of its table, cost 63. In your code the call of
  `Lite.Contains` disappears, you pay for the walk alone.

The **leaf check** was the last real call for a long time:
`netip.Prefix.Contains` has cost 182, far over the budget. Since a leaf
stores its prefix as address bits and length, it is checked on the octets
like a jump, `nodes.Leaf.Covers` is inlined, and the address is dead
after `AsSlice`, see [Loops, registers and bounds checks](#loops-registers-and-bounds-checks) and the
[experiments](#experiments-that-did-not-pay) that led there.

### Inlining also prevents allocations

`netip.Addr.AsSlice` returns the address as a byte slice, the slice of a
local array:

```go
var ret [16]byte
byteorder.BEPutUint64(ret[:8], ip.addr.hi)
byteorder.BEPutUint64(ret[8:], ip.addr.lo)
return ret[:]
```

Compiled on its own, the array has to outlive the function, so the compiler
moves it to the heap: `-gcflags=-m` reports `moved to heap: ret`.
**Inlined into the lookup, the array lives on the lookup's stack** and
nothing is allocated. The same holds for the stack of nodes in
`Supernets`, a fixed array of 16 pointers; `Lookup` and `LookupPrefix`
need none, they keep only the deepest matching node (see
[8. A Lookup, Step by Step](A-Lookup-Step-by-Step.md)). With the inlining in
place, a lookup allocates nothing, and a test checks that with
`testing.AllocsPerRun`.

## Generics are compiled where they are instantiated

`Table[T]` is generic, and so is most of `internal/nodes`. Go compiles
generic code per *GC shape*: all pointer types share one shape, `int` has
its own, `struct{}` another. And it compiles that code **in the package
that instantiates it**. If your program uses `bart.Table[int]`, the walk of
`Table[int].Contains` is compiled in your package, with the inline
decisions made there.

That has a surprising consequence. `Table.Lookup` calls
`n.Prefixes.AndTop(…)`, a method of the `BitSet256` embedded in the sparse
array, from package `internal/bitset`. Its cost is below 80, and yet it
was a real call as long as `bart` imported `bitset` only indirectly,
through `nodes` and `sparse`. The same happened to `Overlaps` (cost 42),
in `bart` and in the packages of the users.

To inline a function the compiler needs its body, and it reads bodies only
from the export data of the packages it imports. A package exports the
bodies of its own functions, and those of foreign functions **that it
inlined somewhere itself**
([`exportBody`](https://github.com/golang/go/blob/go1.24.7/src/cmd/compile/internal/noder/linker.go#L219)
in the compiler). `nodes` and `sparse` call the bitset methods only in
generic code. That code is not compiled in its own package, so nothing is
inlined there and no body is passed on to `bart`.

The remedy is an import. If `bart` imports `bitset` itself, it reads the
bodies, inlines them, and passes them on in its own export data: **your
package gets them from `bart`**, without ever importing `bitset`. For a
while that was a blank import only for this purpose. Today the
[frozen tables](Frozen-Tables.md) use `bitset` directly, and their import
does it for the whole package.

## Trust the machine code, not the diagnostics

`-gcflags=-m` prints `can inline Overlaps with cost 42`. That only says
that the function *may* be inlined. Whether a particular call site in a
particular package really got the body is a different question, as the
missing import shows. Only the machine code has the answer:

```
go build -gcflags=-S . 2>&1 | grep -E 'TEXT|CALL'
```

Every `TEXT` line starts a function, every `CALL` below it is a call that
was not inlined. Generic functions appear once per shape. In `Contains`
and `Lookup` of `Table` and `Frozen` only calls into the runtime (panics,
stack growth) and into `math/bits` (the `POPCNT` fallback, see below) are
left: the whole trie walk is one function, the leaf check included. A new
Go version may change its inliner, then it is time to look again.

### POPCNT and GOAMD64

The rank in `sparse.Array256.Get` counts bits with `bits.OnesCount64`. On
amd64 that is a single `POPCNT` instruction, but only CPUs from about 2008
on have it. With the default `GOAMD64=v1` the compiler therefore checks
a CPU flag before every `POPCNT` and keeps a call to the software fallback.
With `GOAMD64=v3` it may assume the instruction: in `Table.Contains` the
flag tests and the fallback call disappear, the function shrinks from 1,031
to 901 bytes. **Build with `GOAMD64=v3` or higher if every CPU that runs
the program supports that level.** On an older CPU such a binary stops at
the start with an error message, even if the CPU has `POPCNT`: v3 requires
more, AVX2 for example. `POPCNT` alone is already in v2. If you don't know
the CPUs, stay with the default, it runs everywhere. The benchmarks in the
README are run with `GOAMD64=v4`.

## Loops, registers and bounds checks

Three more effects are visible only in the machine code.

**Loops written out.** The Go compiler does not unroll loops. A
`BitSet256` has exactly four words, so its methods are written out by
hand, word by word:

```go
func (b *BitSet256) Overlaps(c *BitSet256) bool {
	return (b[0]&c[0] | b[1]&c[1] | b[2]&c[2] | b[3]&c[3]) != 0
}
```

No loop counter, no branch per word: four ANDs, three ORs, one compare,
and the four words are independent, so the CPU can work on them in
parallel. `FirstSet` computes all four trailing-zero counts first and
decides afterwards, for the same reason. `AndTop` checks the top word
first, outside its loop. Written out costs inline budget, though. Measured
with `-m=2` on a loop version of the same methods:

| method | as loop | written out |
|---|---:|---:|
| `Overlaps` | 21 | 42 |
| `AndTop` | 42 | 67, top word outside the loop |
| `FirstSet` | 23 | 79 |

`FirstSet` sits one point below the limit of 80. **Unrolling by hand buys
speed with inline budget,** and the budget is the limit.

**Registers.** A loop that runs 16 times per lookup should keep everything
it needs in registers. Every variable that is live over the whole loop
occupies one. The walk once kept the IP version in an `is4` variable.
Nothing wrong with it, but it occupied a register in the hot loop, the compiler
spilled the current octet to the stack, and on one test machine the IPv6
miss lookup got about 25 % slower. Now the IP version comes from
`len(octets)`, which the loop needs anyway. For the same reason a skip
edge converts the address on each jump instead of caching it in a variable:
jumps are rare, a cache would cost a register on every level.

The address itself is such a variable. A `netip.Addr` is three words; as
long as a leaf is checked with `netip.Prefix.Contains(ip)`, it is live
over the whole walk, next to a real call in the loop. A leaf stores its
prefix as address bits and length instead and is checked on the octets,
like a jump, so `ip` is dead after `AsSlice`. In the frozen table that
shrank the stack frames by more than a third and made the lookups 6%
faster ([11. Frozen Tables](Frozen-Tables.md)); in `Table` the frame of
`Contains` went from 184 to 88 bytes, `Lookup` got up to 9% faster, and
14% more throughput over the whole table.

**Bounds checks.** Go checks every index against the length of the slice or
array, unless the compiler can prove that the index fits. This *bounds
check elimination* (BCE) works best with fixed-size arrays and indices of
a known range:

- `BitSet256` is a `[4]uint64`, and a bit index is a `uint8`. The word
  index `bit >> 6` is at most 3, so it always fits: **package `bitset` has
  no bounds check at all.**
- In `sparse.Array256.Get`, the bitset word and the rank cache, a
  `[4]uint8`, are read with that same word index, without checks. Only the
  index into the items slice is checked, its length is known only at run
  time.
- `Find` is the walk that `Get`, `Delete` and `Modify` share. It keeps a
  path of 16 frames, which a delete needs for the cleanup on its way back.
  `f.sp&depthMask` before `f.path[...] = frame{...}` proves that the index
  fits into this path, and the check disappears. For `octets[d]` in
  `Lookup` and `Contains` it stays: the slice has 4 or 16 bytes, the
  compiler cannot know which. That check is a compare of two registers and
  is always predicted correctly.

`-gcflags=-d=ssa/check_bce` lists all checks that remain.

## Branches without a pattern

The CPU does not wait for the result of a branch, it guesses and runs
ahead. A right guess costs almost nothing, a wrong one about 15 to 20
cycles. Some branches of a lookup depend on the address, and for random
addresses there is no pattern to learn. Three of them cost more than the work
they saved, all in the [frozen tables](Frozen-Tables.md):

- **Does this node hold a match?** `Frozen` tested a bit for that on every
  level and remembered the node. Without the test a lookup with a match got
  28% faster for IPv4.
- **Which kind of match is it?** Where the descent ended, the longest match was
  a fringe, a prefix of the node or one above it, and each was found in its
  own way. Now a node has
  [the longest match for every octet ready](Frozen-Tables.md#the-longest-match-in-advance),
  all are found the same way, and a lookup with a match got another 42%
  faster for IPv4.
- **Is the answer known already?** After two octets `LiteFrozen` knows it
  for about a third of the IPv4 probes with a match, random addresses in
  random routes. It returned at once for these and read a node for the
  others. Now it reads a node for all of them, a shared one where the answer
  is known ([Lite: only yes or no](Frozen-Tables.md#lite-only-yes-or-no)).
  That is more work for a third of these lookups, and a match takes 4.1
  instead of 7.5 ns.

So an early return is not always a gain, it must also be predicted well. For
IPv6 it is, there `LiteFrozen` still returns after two octets.

The machine code does not show such a branch, it looks like any other. The
hardware counters do (`perf stat -e branch-misses`), and a benchmark only if
its probes come in a random order, see the next section.

## Benchmarks that measure what users run

A benchmark can lie in several ways. The most subtle one in Go 1.24:
**inside the body of a `b.Loop` loop, the compiler does not inline
calls** (see [`isTestingBLoop`](https://github.com/golang/go/blob/go1.24.7/src/cmd/compile/internal/inline/interleaved/interleaved.go#L254)).
That is intended, it keeps the compiler from optimizing the
benchmarked code away. But for a wrapper like `Lite.Contains`, which is
inlined in user code, a benchmark written the obvious way measures a call
that users never pay.

The BART benchmarks therefore run the lookups in **batch functions**:

![Batch functions keep the inlining of user code](images/bloop-batch.svg)

```go
contains: func(ips []netip.Addr, start int) (hits int) {
	for r, j := uint32(start), 0; j < batchSize; j++ {
		r = lcg(r)
		if t.Contains(ips[r>>probeShift]) {
			hits++
		}
	}
	return hits
},
```

The `b.Loop` body calls the batch function once per 1,024 lookups. Inside
it, `Contains` is inlined exactly as in user code. `lcg` draws the next of
the 1,024 probes at random, see below. A helper `perOp`
divides the elapsed time by `b.N × 1024` and reports it as `ns/op`. Only
the time: with `-benchmem`, `B/op` and `allocs/op` stay those of a whole
batch. The result goes to a package variable, so the compiler cannot drop the work.

A few more rules, each learned the hard way:

- **Names in key=value form.** A benchmark is named like
  `BenchmarkLookup/ip=v4/data=tier1/probe=match/op=Contains/impl=Lite`.
  `benchstat` can then put any key into the rows and columns:
  `-row /op,/ip,/probe -col /impl` gives the tables of the README, with
  `Table` or `Lite` beside its frozen copy.
- **`-bench` splits at the slashes.** Each part of the pattern matches one
  level of the name, an empty part matches anything:
  `-bench='^BenchmarkTxn$////impl=Table'`.
- **Real data.** The lookups run against the full Tier-1 tables, with
  addresses that hit and addresses that miss. Random prefixes would build a
  different trie, with fewer leaves and other depths.
- **Allocations are exact, times are not.** `B/op` and `allocs/op` are the
  same on every machine and in every run. Times vary with the CPU, its
  clock, and everything else that runs on the machine. Time is measured
  with `-count=6` or more on a quiet machine, and compared with `benchstat`,
  which reports the spread and whether a difference is significant.
- **Probes in a random order.** The lookups ran over the same 1,024 probes
  in the same order, again and again. The branch predictor learns such a
  sequence by heart, and the CPU runs ahead along the predicted paths. A
  binary search over 1M sorted values with the same 1,024 probes took
  18 ns in a fixed order, 124 ns in a random order, and 80 ns without
  branches in either. For BART the frozen copy looked a third faster than
  the table in the caches; in a random order it was a few percent, and
  the cause was a branch of the frozen lookup itself
  ([11. Frozen Tables](Frozen-Tables.md)). Now an LCG in registers draws the
  next probe, the probes and their caches stay the same.
- **Check what a benchmark really measures.** The transaction benchmark of
  [chapter 10](Persistence-and-Transactions.md) first had a batch called
  `sorted`, and it was much faster than `random`. The same routes in
  shuffled order allocated exactly the same: the speed came from the routes
  being neighbors, not from their order. The batch is now called
  `neighbors`.

## What the numbers mean: caches

`BenchmarkLookup` uses 1,024 probe addresses and draws them again and
again, in a random order. The nodes these probes touch stay in the CPU
caches. The numbers on
[Home](index.md) are therefore the **warm case**: realistic for traffic with
locality, many packets to few destinations, but not for addresses spread
over the whole table.

`BenchmarkCacheSweep` makes this visible. The table stays the same, the
full Tier-1 IPv4 table with its 31 MB. Only the number of probe addresses
grows, from 256 to 4 million, all of them random addresses in random stored
prefixes. Up to 64k probes, 4k for the chase, they are drawn in a random
order. Larger probe sets are read in order: they are too many for the
branch predictor to learn, and the prefetcher loads the probe slice ahead.
With few probes, the touched nodes fit into L1 and L2. With more, they need
the L3. From a few hundred thousand probes on, the whole table is in play.
Two variants, both with `Lookup`, on the table and on its [frozen
copy](Frozen-Tables.md), 13 MB:

- **lookup:** independent lookups. The CPU works on several lookups at
  once and overlaps their cache misses. This is the **throughput** a
  router sees.
- **chase:** every lookup depends on the previous one: the next probe
  index is computed from the looked up value. Nothing overlaps, this is
  the **latency** of a single lookup.

The `chase` variant needs a loaded value. A `bool` from `Contains` is the
result of branches, and the CPU predicts it and runs ahead speculatively:
the next lookup would not really wait for it. And both variants must do the
same work per lookup, so `lookup` uses `Lookup` too: `Contains` stops at
the first covering prefix, and the difference between the columns would mix
that with the dependency.

Measured on the EPYC 9275F, a virtual machine whose cache sizes `lscpu`
doesn't report reliably, and for the table also on a laptop with an AMD
Ryzen 7 PRO 4750U, no virtual machine (512 KB L2 per core, 4 MB L3 per core
complex), ns per lookup. The Ryzen columns were measured with the earlier
lookup that kept a stack and with the probes in a fixed order, so their
times for small probe sets are too low. The EPYC columns were measured with
the current lookup and with the probes in a random order:

| probes | EPYC lookup | EPYC chase | EPYC frozen lookup | EPYC frozen chase | Ryzen lookup | Ryzen chase |
|---:|---:|---:|---:|---:|---:|---:|
| 256 | 18.2 | 32 | 6.2 | 16 | 21 | 31 |
| 1,024 | 18.8 | 35 | 6.9 | 20 | 29 | 43 |
| 4,096 | 25.2 | 53 | 8.2 | 23 | 35 | 58 |
| 16,384 | 30.1 | 64 | 12.0 | 33 | 127 | 213 |
| 65,536 | 32.6 | 68 | 13.6 | 33 | 136 | 226 |
| 262,144 | 38.6 | 90 | 11.6 | 33 | 139 | 240 |
| 1,048,576 | 46.3 | 96 | 11.3 | 33 | 138 | 228 |
| 4,194,304 | 43.2 | 94 | 11.3 | 33 | 138 | 228 |

![Lookup time over the number of probe addresses](images/cache-sweep.svg)

The steps are the caches:

- **Between 1k and 4k probes the L2 runs full.** On the EPYC the time per
  independent lookup rises by a third and the latency by half, on the Ryzen
  they rise by a fifth to a third.
- **On the Ryzen, the L3 runs full at 16k probes.** The latency jumps from
  58 to over 210 ns, the lookups go to main memory. 4 MB of L3 hold only a
  small part of the 31 MB table. The time per independent lookup jumps as
  well, from 35 to over 125 ns: overlapping the misses saves about 40
  percent, but the lookups still wait for main memory.
- **On the EPYC, there is no such jump.** The latency rises slowly to about
  95 ns; a lookup that has to go to DRAM on several levels would take far
  longer. The L3 of one core complex, 32 MB, is just large enough for the
  whole table of 31 MB: **the full IPv4 Internet table, in BART, fits into
  the L3 cache of a server CPU.** That is the payoff of 29 bytes per
  prefix. The next section shows where that limit is.
- **The frozen copy stays flat.** From 16k probes on it needs 11 to 14 ns
  per lookup and 33 ns of latency, whatever the number of probes: with 13 MB
  it fits into the L3 with room to spare, where the table, 31 MB, fills it.
  Over the whole table it is four times as fast as the table, its latency a
  third. Direct pointing saves two of the dependent loads, the node has the
  longest match ready, and with less than half the memory fewer of the loads
  that are left miss the caches.
- **In the caches the frozen copy is faster too.** With 1k probes it
  needs 6.9 ns, the table 18.8 ns. Its descent keeps nothing but the node
  and the depth, and there is only one way to the value where it ends, see
  [Three ends, one way](Frozen-Tables.md#three-ends-one-way).

### Beyond the L3

To see where the L3 of the EPYC ends, `BenchmarkCacheSweepSize` turns the
experiment around. The probe set stays large, 1 million addresses, and
the table grows: from 8k to 4M synthetic IPv6 prefixes with random lengths
from `/16` to `/56`. Random prefixes share few paths, so these tables need
about 70 bytes per prefix, much more than real ones, and the largest one
needs about 290 MiB. Both variants use `Lookup` here. `Contains` would stop
at the first covering prefix, and in a synthetic table full of short
prefixes that is almost always near the root. Each table is also frozen
and measured, the frozen copy needs about two thirds of the memory. The 1M
probes are read in order, too many to learn.

| prefixes | table size | lookup | chase | frozen size | frozen lookup | frozen chase |
|---:|---:|---:|---:|---:|---:|---:|
| 8,192 | 0.7 MiB | 17 ns | 27 ns | 1.0 MiB | 11 ns | 18 ns |
| 65,536 | 3.7 MiB | 23 ns | 43 ns | 2.9 MiB | 15 ns | 30 ns |
| 131,072 | 7.5 MiB | 26 ns | 48 ns | 5.3 MiB | 17 ns | 37 ns |
| 262,144 | 15.3 MiB | 31 ns | 56 ns | 10.9 MiB | 21 ns | 44 ns |
| 524,288 | 36 MiB | 84 ns | 133 ns | 24 MiB | 37 ns | 68 ns |
| 1,048,576 | 87 MiB | 174 ns | 300 ns | 56 MiB | 86 ns | 189 ns |
| 4,194,304 | 287 MiB | 248 ns | 512 ns | 191 MiB | 153 ns | 396 ns |

![Lookup time over the table size](images/cache-size.svg)

Up to 15 MiB the time grows slowly. Between 15 and 36 MiB it more than
doubles, and beyond that the lookups go to main memory. The step sits
where AMD puts the limit: the 256 MB of L3 of the EPYC 9275F are
**eight separate caches of 32 MB**, one per core complex, and a core sees
only the L3 of its own complex
([AMD EPYC 9005 architecture overview](https://www.amd.com/content/dam/amd/en/documents/epyc-technical-docs/user-guides/58462_amd-epyc-9005-tg-architecture-overview.pdf)).
The real Tier-1 IPv4 table with its 31 MB sits just below that limit, the
IPv6 table with 13 MB far below.

Drawn over the size, the frozen copies lie below the curves of the tables:
at the same number of bytes a frozen lookup takes 26 to 40% less time, a
dependent one 12 to 35%. The rest of the gain is the smaller size, most
where it keeps the copy in a cache the table no longer fits into: at 524k
prefixes, 24 instead of 36 MiB, the frozen copy is 55% faster. In main memory
a dependent lookup gains less, 23% for the largest table: direct pointing
saves the top levels, which stay in the cache anyway, the deep levels miss
for both.
The 8k table is the exception, its frozen copy is larger than the table, the
two arrays of direct pointing need 512 KiB.

In summary, for IPv4 on the EPYC: `Lookup` takes **18 to 19 ns warm, about
45 ns over the whole table**, and 32 to 96 ns for a single isolated lookup,
depending on where its nodes are. On the frozen copy: **6 to 7 ns warm,
about 11 ns over the whole table**, and 16 to 33 ns isolated.

## Experiments that did not pay

I measured every idea in BART before I kept it. Here are some that did not
pay.

**An inlined leaf check, twice.** `netip.Prefix.Contains` was the only real
call in the walk. It handles every case: IPv4 and IPv6, with and without
zone, invalid prefixes. At a leaf, BART knows the IP version, so a short
replacement for exactly that case seemed obvious. It was inlined as
planned. Result: no gain, and IPv6 misses got 2–5 % slower: the replacement
still worked on `ip`, which stayed live over the whole walk. A second
replacement compared on the octets, but converted the stored `netip.Prefix`
on every check: neutral again. What paid in the end was the third way,
storing the leaf as address bits and length, see above. Changing only the
check was not enough, the stored format had to change.

**Lookup without a stack, the first attempt.** The old lookup pushed every
node on a stack and walked back up. The first lookup without a stack
asked every node on the way down with an AND against `lpm.LookupTbl`
whether it covers the octet. In the caches it was 12% faster. In the
cache sweep over the whole table it lost up to 37% throughput, with the
same latency: the walk with the stack read only the slots on the way
down, the new one read the prefix bitset of every node too, and fewer
lookups fit into the out-of-order window of the CPU at once. Asking only
the nodes the walk leaves halved the loss; a covered bit per node instead
of the AND, on its own, did not help. Only both together beat the stack,
warm and cold. A benchmark that stays in the caches would never have
shown the problem.

**A node with room for its skip edge.** The base of a skip edge needs 24
bytes (see [7. Path Compression](Path-Compression.md)). Storing it in the node
itself instead of a separate `Skip` object would grow every node from 128
to 152 bytes, beyond two cache lines. The expectation was a measurable
cost on the lookup path. The measurement on the EPYC: identical lookup
times. So the cache lines were *not* an argument for the separate `Skip`.
The arguments that stay are memory and the common path, see chapter 7.
(The node has since grown to 160 bytes anyway, for the covered octets of
chapter 5.)

**A variable for the IP version,** the `is4` story above. It looks harmless
and cost 25 % on one machine.

The lesson of all four: **intuition about the hot path is often wrong.**
The compiler, the CPU and its caches decide. A benchmark with `benchstat`,
and a look at the machine code, are the only arguments that count.

## Checklist

For anyone who writes a hot path in Go:

- Keep the helpers on the hot path below cost 80, check with
  `-gcflags=all=-m=2`.
- Import the packages whose functions you want inlined, a blank import is
  enough if you don't need them otherwise.
- Write short fixed-size loops out by hand, as long as the cost stays
  below 80, and let the compiler prove your indices (fixed arrays, masks).
- Write the hot loop in the function the user calls, not one call further.
- Check the inlining in the machine code (`-gcflags=-S`) of the package
  where the generic code is instantiated.
- Inlining decides about allocations, too: check the hot path for 0
  allocations. `allocs/op` and `testing.AllocsPerRun` are averages, rounded
  down, an allocation in only some of the calls may show as 0. So measure
  many calls as one operation.
- Keep few variables live across the hot loop.
- Look for branches without a pattern. A little more work for everyone can
  be faster than an early return for some.
- In benchmarks, run the measured calls in a batch function, not directly
  in the `b.Loop` body.
- When bit counting matters, build with the highest `GOAMD64` level that
  every target CPU supports.
- Measure every idea, keep only what pays, and write down what did not.

---

Previous: [11. Frozen Tables](Frozen-Tables.md) ·
Next: [13. Testing a Trie](Testing-a-Trie.md)
