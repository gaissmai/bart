## [0.32.2] - 2026-12-27

### Changed

- `Frozen` has a new node. It no longer stores the prefixes but what they
  decide: the longest match for each of its octets, found once by
  `Table.Freeze` instead of by every lookup, one value for each range of
  octets with the same longest match. On the full Internet table
  `Frozen.Lookup` is 42% faster than before for IPv4 addresses with a match
  and 20% without, for IPv6 20% and 17%; over the whole IPv4 table it is 33%
  faster. Compared with `Table.Lookup` it takes 61% less time for IPv4
  matches and 43% less for IPv6. The memory shrinks from 13.9 to 12.0 bytes
  per prefix for IPv4 and from 30.2 to 28.5 for IPv6, with pointers as
  values. Only next to IPv6 host routes a lookup is 5% slower, `Contains`
  12%, and `Table.Freeze` takes about 10% longer. The idea is from Poptrie
  (Asai and Ohara, 2015).
- A `Frozen` may store a value more than once: on the full Internet table
  there are 12% more values than prefixes for IPv4 and 32% for IPv6. If `T`
  is a large struct, a `Frozen` can take more memory than before, a pointer
  to it is better. `Table` is not affected.

### Documentation

- The chapter on frozen tables is rewritten for the new node, with new
  drawings and the interactive lookup, and all numbers of frozen tables
  are measured again.

## [0.32.1] - 2026-12-27

### Changed

- `LiteFrozen.Contains` takes about half the time of v0.32.0 for IPv4
  addresses with a match, on the full Internet table, little more than a
  quarter of `Lite.Contains`; without a match it is 4 to 18% faster than
  before. An IPv4 lookup no longer returns after direct pointing, a branch
  the CPU often predicted wrong: the keys decided there point to one of two
  shared nodes, one with nothing and one with everything contained. IPv6
  and the memory stay the same. The idea is from
  [netipz](https://github.com/oschwald/netipz) by Gregory Oschwald.

## [0.32.0] - 2026-12-26

### Changed

- `LiteFrozen` has a node of its own, made for `Contains` only. `Lite.Freeze`
  decides for each octet of a node in advance: contained, not contained, or
  go on below. On the full Internet table `LiteFrozen.Contains` is 23%
  faster than before for IPv4 addresses with a match and 39% without, for
  IPv6 32% and 17%; compared with `Lite.Contains` it takes half the time
  for IPv4 matches. The memory shrinks from 5.9 to 1.1 bytes per prefix for
  IPv4 and from 22.2 to 7.7 for IPv6, `Lite.Freeze` takes 50% and 40% less
  time. Only on an artificial chain, a node for every octet, some lookups
  are 3 to 8% slower.
- `Lite.Freeze` does not store what a shorter prefix covers and merges what
  fills an octet: an `AggregatePersist` before it is no longer necessary.

### Documentation

- The wiki has moved into the repository, to docs/, and is published at
  https://gaissmai.github.io/bart/, with interactive figures of the base
  index and of a lookup.
- An interface type `T` with a `Clone` or `Equal` method: `Table.Clone` and
  the comparison of values do not use these methods, now documented.

## [0.31.4] - 2026-12-24

### Changed

- One allocation less for every node copied by a persistent update, a
  transaction or `Clone`. Since 0.31.0 the copy of the prefix table went to
  the heap first and from there into the new node. On the full Internet
  table `Table.InsertPersist` needs 9 instead of 12 allocations for IPv4
  and 14 instead of 19 for IPv6, `Lite.InsertPersist` 7 instead of 10 and
  12 instead of 18, with 3% less memory for IPv4 and 9% for IPv6. The time
  is about the same.

### Documentation

- Comments and README checked against the code, among others: a node has
  160 bytes, `Union` inserts one by one and is not among the efficient set
  operations, and the memory is a fraction of that of ART; the two orders
  of magnitude hold only for small tables.

### Removed

- `TestInlinedHotPath` and the blank import of `internal/bitset` it
  guarded: `frozen.go` imports the package itself, the lookups are inlined
  as before. The tests of the inline costs in `internal/bitset` and
  `internal/sparse` stay. Internal, no public API is affected.

## [0.31.3] - 2026-12-24

### Changed

- `Table.Freeze` and `Lite.Freeze` can be inlined: they create the frozen
  table themselves and pass it to the freeze of the trie. A caller that
  uses the frozen copy only locally gets it on its stack, one allocation
  less. `Lite.Freeze` no longer builds a `Frozen` and copies it into a
  `LiteFrozen`, it fills the one in the `LiteFrozen` directly.
  Contributed by database64128.

### Tests and benchmarks

- `BenchmarkLookupDepth`: the lookups over the whole Tier-1 table by the
  length of the longest match, for IPv4 /8-/16 and /17-/24, for IPv6
  /17-/32, /33-/40 and /41-/48, and misses near the routes; `Table` and
  `Frozen`, independent and dependent lookups. It shows what a level of
  the trie costs and what direct pointing saves.
- The benchstat hints of the cache benchmarks are one call per
  comparison, `Table` vs. `Frozen` and lookup vs. chase. With both keys in
  the columns every column was compared with the first.
- Tests that `Freeze` of an empty `Table` and `Lite` allocates nothing,
  they fail if `Freeze` no longer inlines.
- CI also runs on changes of the fuzz corpus in testdata.

## [0.31.2] - 2026-12-17

### Changed

- `Frozen` and `LiteFrozen` keep a node in one array instead of a hot
  part and a cold part: per bitset word a group of 16 bytes with what a
  level of the lookup reads, then the prefixes, 112 bytes per node, the
  same memory as before. A level still reads one cache line, and the
  prefixes of the node where a lookup ends are in the node itself. On the
  EPYC 9275F: the synthetic tables of `BenchmarkCacheSweepSize` 6 to 21%
  faster from 8k to 262k prefixes and 10 to 15% from 1M on; over the
  whole IPv4 Tier-1 table a lookup takes 18.6 instead of 20.2 ns; in the
  caches about the same.

## [0.31.1] - 2026-12-16

### Changed

- `Frozen` and `LiteFrozen` store in each node the longest match of the
  nodes above it, computed once by `Freeze`: a node has exactly one path
  from the root. `Lookup` and `Contains` then keep no state on the way
  down and have no branch per level on whether a node holds a match; with
  random addresses that branch had no pattern and the CPU mispredicted
  it. The covered bit of the slot entries is gone. In the caches, on the
  full Internet table: `Frozen.Lookup` with a match 28% faster for IPv4
  (12.1 instead of 16.9 ns, the `Table` 17.6 ns) and 20% for IPv6;
  `LiteFrozen.Contains` with a match 32% faster for IPv4. Over the whole
  IPv4 table a lookup takes 20 instead of 24 ns, the `Table` 44 ns.
  `Freeze` takes as long as before.

### Tests and benchmarks

- The lookup benchmarks draw their probes in a random order. They ran
  over the same 1,024 probes in the same order, the branch predictor
  learned the lookups by heart, and the numbers measured it more than the
  table. The numbers in the README are new.
- Correction to 0.31.0: measured with the probes in a random order, a
  lookup in a frozen copy of 0.31.0 was hardly faster than in the `Table`
  while the lookups stayed in the caches, a few percent, not about 30% for
  IPv4 hits; `LiteFrozen.Contains` about 5% faster than `Lite.Contains`,
  not 9-26%. Over the whole table, out of the caches, it was about 45%
  faster. The change above makes the frozen copy faster in the caches
  too. Direct pointing is faster at every size, by a quarter to a third.

## [0.31.0] - 2026-12-15

### Changed

- `bart.Table` is reimplemented with **internal path compression**: a node
  may hang directly below an ancestor several levels up, the skipped octets
  are stored on the edge. Long common paths, e.g. IPv6 host routes or
  IPv4-mapped IPv6 prefixes, no longer create chains of nodes; there are
  never more nodes than prefixes. The structure is canonical, independent
  of the order of the updates. Lookups are as fast as before or faster,
  much faster on long paths; persistent updates allocate much less.
- `bart.Lite` is a thin wrapper around `Table[struct{}]` now: the same trie
  with internal path compression, an API without values. On real tables it
  needs somewhat more memory than before; on long common paths, e.g. IPv6
  host routes, it needs much less memory and is much faster.
- `AllSorted`, `Subnets` and `Fprint` order the prefixes of a node with a
  precomputed rank table instead of sorting, about 30% faster.
- `All` and `Equal` read the items of a node directly instead of looking up
  each one by its index, and `All` passes the yield of the caller straight
  to the walk: `All` about 17% faster for `Table` and 15% for `Lite`, `Equal`
  about 15% faster, still without allocations.
- bart no longer imports `unsafe` outside of tests: the dump helpers of
  `Frozen` moved into a test file, and a test keeps `unsafe` out (Brad
  Fitzpatrick).
- All tables now use a rank cache in the sparse arrays of their nodes, so that
  finding a child or a prefix in a node needs one popcount instead of four.
  This replaces the per-node cache of `bart.Fast`.
- `Lookup`, `LookupPrefix` and `LookupPrefixLPM` walk down the trie once,
  without a stack of the nodes passed and without walking back. Each node
  keeps a bitset of the octets its prefixes cover, so a node on the way is
  asked with one bit whether it holds a match; only the deepest such node
  is remembered, and its prefixes give the longest match at the end.
  `Contains` asks the same bit. Faster, most of all for addresses without
  a match and on long IPv6 paths.
- A leaf stores its prefix as address bits and length instead of a
  `netip.Prefix`: no pointer in the leaf, fewer bytes, and a lookup
  compares it with the octets of the address it already holds.
- A trie node is 160 bytes instead of 112: the rank cache in each of its
  two sparse arrays and the bitset of the covered octets.
- `Equal` and `AggregatePersist` decide on the type `T` whether values are
  compared with an `Equal(T) bool` method or with `==`, as `Clone` does,
  not on the dynamic type of each stored value. For an interface type
  `T`, e.g. `Table[any]`, it is always `==` now.
- In place updates (`Insert`, `Delete`, `Modify`, `Union`,
  `Difference`) of a `Table` or `Lite` that was copied by value panic
  now, instead of silently changing the nodes of the original too.
  A `Txn` panics on any use of a copy. See "Copies" in the documentation
  of `Table` and `Txn`.
- An update of the table or transaction from inside a `Modify` callback
  (`Insert`, `Delete`, `Modify`, `Union`, `Difference`, and `Commit` for
  a `Txn`)
  panics now. Before, it could lose the entry or corrupt the trie, because
  `Modify` stored at the position it had found before the callback. Reads
  in the callback stay allowed.

### Breaking changes in `bart.Table` (and `bart.Fast`)

- `Modify` has a new callback signature: the callback returns
  `(value, bart.Op)` with `OpKeep`, `OpStore` or `OpDelete` instead of
  `(value, del bool)`, and `Modify` returns the value and existence after
  the operation. `OpKeep` also covers "leave an existing prefix
  unchanged", which the delete flag couldn't express.
- `ModifyPersist` returns `(*Table[T], value, exists)` and returns the
  receiver for `OpKeep` without copying anything.
- **Values are never cloned implicitly.** Persistent updates, `Union` and
  `UnionPersist` share the values between the tables, the callbacks of
  `ModifyPersist` and `Txn.Modify` get the stored value itself. If the
  value type contains pointers, slices or maps, don't change a stored value
  in place; return or store a new value, e.g. `old.Clone()` with the change
  applied. A callback that changed the old value in place, relying on the
  former implicit clone, now changes older versions as well and races with
  their readers. Only `Clone` still uses a `Clone` method of the value
  type, for its deep copy.
- `Fprint` and `String` use a new format: a header per IP version with the
  prefix count, values after an arrow. Characters in a value that aren't
  printable are escaped as in a Go string literal (`\n`, `\t`, `\x1b`, ...),
  so a value stays on its line and can't send escape sequences to a
  terminal.
- Removed: `MarshalText`, `MarshalJSON`, `DumpList4` and `DumpList6`. Use
  `Fprint` for a tree diagram and `AllSorted` for an ordered list.

### Breaking changes in `bart.Lite`

- `Aggregate()` is replaced by `AggregatePersist() *Lite`: it returns the
  aggregated table and leaves the receiver unchanged, sharing all unchanged
  nodes with it; if nothing can be aggregated, it returns the receiver
  itself. Replace `l.Aggregate()` by `l = l.AggregatePersist()`.

- `Fprint` uses the new format of `Table.Fprint`.
- Removed: `MarshalText`, `MarshalJSON`, `DumpList4`, `DumpList6` and the
  type `DumpListNode`. Use `Fprint` for a tree diagram and `AllSorted` for
  an ordered list.

### Added

- `Table.DifferencePersist` returns a table without the addresses of
  another, e.g. a routing table minus bogons: every other address looks
  up the same value as before. A prefix covering prefixes of the other is
  split into the smallest set of prefixes around them, each part gets the
  value of the longest prefix covering it. The new table shares the
  untouched nodes. It works prefix by prefix of the other table, its
  cost grows with that table and the prefixes of the receiver inside it,
  not with the size of the receiver: a full routing table minus a
  thousand prefixes takes a few ms. `Table.Difference` does the
  same in place, and
  `Lite.DifferencePersist` and `Lite.Difference` for access lists, e.g.
  allowed minus denied networks.
- `Table.Txn` starts a transaction (`bart.Txn`) for batches of updates:
  `Insert`, `Delete`, `Modify` and `Union` on a private version that copies
  each node at most once, reads with `Get`, `Lookup`, `LookupPrefix`,
  `LookupPrefixLPM`, `Contains` and `Size` on the current state, and
  `Commit` returns the new table. The original table stays unchanged, the
  transaction panics after `Commit`. Meant for e.g. a BGP session reset,
  published with an `atomic.Pointer`.
- `bart.Op` with `OpKeep`, `OpStore` and `OpDelete` for the `Modify`
  callbacks.
- `Lite.Txn` (`bart.LiteTxn`): transactions for `Lite`, and `Lite.String`.
- `Table.AggregatePersist`: aggregation with values. A prefix whose nearest
  covering prefix has the same value is removed, two siblings with the same
  value are merged into their parent; every address keeps its lookup, up
  to values that are equal by an Equal method of `T`, which must be
  symmetric and transitive. Use it e.g. to build a compact forwarding table
  from a routing table with few next hops. `Lite.AggregatePersist` is the
  same without values.
- `Table.Freeze` returns a `bart.Frozen`, an immutable copy for fast lookups
  with only `Lookup` and `Contains`: the trie compiled into flat arrays
  without pointers, with direct pointing over the first 16 bits for an IP
  version with at least 1,024 prefixes, and a bit in each slot entry that
  tells whether the node holds a match. On a full Internet table a lookup is
  about 30% faster than in the `Table` for IPv4 addresses that match, about
  as fast for IPv4 addresses that miss, which rarely get past the top of the
  trie, and 20-30% faster for IPv6; over the whole table, out of the caches,
  it is almost twice as fast. The copy needs half the memory for IPv4, two
  thirds for IPv6; freezing the full IPv4 table takes about 50 ms with
  pointer values. The direct pointing costs a fixed 512 KiB per IP version:
  for a table of a few thousand prefixes most of the copy, for a full table
  about 5%; lookups are faster with it at every size. Meant for large tables
  read much more often than they change: freeze a snapshot and publish it
  with an `atomic.Pointer`. `Frozen.Contains` stops at the first match.
- `Lite.Freeze` returns a `bart.LiteFrozen` with only `Contains`, the same
  for ACLs: on a full table 9-26% faster than `Lite.Contains` for IPv4 and
  about 20% for IPv6, with a third of the memory for IPv4; freezing
  the full IPv4 table takes about 14 ms.

### Tests and benchmarks

Internal, no public API is affected.

- Six fuzz targets check against a simple reference table:
  `FuzzTableOps` (sequences of in-place and persistent updates,
  transactions and clones; every older version must stay unchanged),
  `FuzzTableQueries`, `FuzzTableUnion`, `FuzzTableDifference`,
  `FuzzLiteAggregate` and `FuzzTableAggregate`. `go test`
  runs their seed inputs, fuzzing is started by hand, see `fuzz_test.go`.
  `FuzzFrozen` compares a frozen copy with its table.
- `BenchmarkCacheSweep` and `BenchmarkCacheSweepSize` show the effect of
  the CPU caches: the Tier-1 table with growing probe sets, and synthetic
  IPv6 tables up to 300 MiB, both as throughput and as latency.
- `BenchmarkTxn`: the batch `sorted` is called `neighbors` now.
- `TestInlinedHotPath` checks in the assembly that `Lookup` and `Contains`
  of `Table` and `Frozen` call nothing but the runtime: the whole walk is
  inlined.

### Deprecated

- `bart.Fast` is deprecated and now a generic type alias for `bart.Table`.
  Normally, existing code keeps compiling. The alias will be removed in a
  future release.
  With Go 1.26 or later, `go fix ./...` replaces `bart.Fast` with `bart.Table`
  automatically, see the README section "Deprecated: `bart.Fast`".

### Removed

- The code generator (`scripts/gen.go`) and the templates for the table
  and node methods: with one trie implementation there is nothing left to
  generate. Internal, no public API is affected.

- The 256-byte child rank cache of `bart.Fast` and its separate node type.
  These were internal, no public API is affected apart from the deprecation
  above.
