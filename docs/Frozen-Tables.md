# 11. Frozen Tables

> **In short:** `Table.Freeze` and `Lite.Freeze` make an immutable copy of a
> table that can only answer `Lookup` and `Contains`, but faster and with
> less memory. It is the trie of the table, compiled into a few flat arrays
> without pointers. The first two octets of an address are resolved by
> one array access, *direct pointing*, and every node has the longest match
> for each of its octets ready, so a lookup goes down, reads one value and
> is done. Freezing is optional: a `Table` or `Lite` does everything on its
> own, a frozen copy pays off only for large tables that are read far more
> often than they change. A frozen `Lite` keeps even less, only the answers
> for `Contains`. This chapter explains how a frozen table is built, as a
> guide to `frozen.go` and `frozen_lite.go`.

## Why a second structure

A lookup in BART descends the trie level by level, an IPv4 lookup in the
full Internet table passes about three levels. Where the next node is in
memory is known only after the current node has been read: the loads depend
on each other, the CPU cannot overlap them, and every change of level costs
at least one full memory access. A frozen table shortens that chain. It is
the same trie in flat arrays, with indices instead of pointers. The first
two octets are resolved by one array access. And every node has the longest
match for each of its octets ready, so a lookup keeps nothing on the way
down and searches nothing at the end.

Why not build all this into `Table` itself? Because an update would no
longer be local. In a `Table` an update changes one or two nodes, and a
persistent one copies only the path to them, about 10 KB for IPv4, and
shares the rest with the old version. A frozen table is fast because it
gives that up:

- The nodes, their children and their values lie one after the other in a few
  arrays, none of them can grow or be shared on its own.
- Every node also has the matches from the levels above. A new next hop for
  the IPv4 default route would change 10,320 of the 25,657 nodes in the full
  Internet table, in a `Table` it changes one.
- Direct pointing adds two arrays with 512 KiB per IP version, and a short
  prefix can change thousands of their entries.

A transaction would not change that: at best it does once per batch what
`Freeze` does after the batch anyway. So all updates go into the `Table`,
one by one or in a `Txn`, and then you freeze it again, after every batch
if you like. With a `Txn`, freeze the table that `Commit` returns, the old
one stays unchanged.

So the work is split, as in a router. The control plane keeps the routing
table, the RIB: complete, updated whenever a route changes. The data
plane forwards with the forwarding table, the FIB: compiled from the RIB
for fast lookups and replaced as a whole when the RIB has changed. In
that role a `Table` is the RIB, a `Frozen` the FIB, and `Freeze` the
compilation. But the split is a choice, not a requirement: most programs
need no FIB, a `Table` alone is fast, can be updated at any time and has
the full API. Unlike a classic FIB, a `Frozen` takes any value `T`;
`AggregatePersist` before `Freeze` does what FIB compression does in a
router, it removes the prefixes that change no lookup and merges
neighbors with the same value.

The chapter describes the frozen `Table` first. A frozen `Lite` has the same
kind of arrays, but a simpler node, see
[Lite: only yes or no](#lite-only-yes-or-no).

How the frozen table came about is told at the end, in
[How it came about](#how-it-came-about).

## The trie in flat arrays

A frozen table has the nodes, the leaves and the skip edges of the table,
here called jumps, each at its place in the trie. A node no longer has its
prefixes and fringes. It has their result instead: the longest match for
every octet.

![A Table node with pointers and the same node in the flat arrays of a frozen table](images/frozen-layout.svg)

There are six arrays for the trie; direct pointing adds two more, see
[below](#direct-pointing).

| array | element | what it holds |
|---|---|---|
| `nodes` | 96 bytes per node | two bitsets, `hasChild` and `valueBounds`, and where their elements begin in `children` and `values` |
| `children` | `ref`, 4 bytes | the children of all nodes, one per bit in `hasChild` |
| `leaves` | prefix and `T` | the leaves |
| `skips` | 32 bytes | the jumps of path compression: base, depth, target node |
| `values` | `T` | the longest matches of all nodes, one per bit in `valueBounds` |
| `matches` | 1 bit | for each value, whether it is a match or stands for *no match* |

A node is not an object of its own on the heap, it is an element of the
array `nodes`, and its index `n` takes the place of the pointer. It answers
two questions for an octet: is there anything below it, a node, leaf or
jump? And if nothing below matches, what is the longest match? The first
answer is a bit in `hasChild` and an element of `children`, the second one a
value.

The internal debug dump of a frozen table shows both, node by node. This is
the example table of [chapter 8](A-Lookup-Step-by-Step.md): `n#` is the index of
a node, `c#` of a child, `v#` of a value, `l#` of a leaf and `s#` of a jump.

![The arrays of the frozen example table, node by node](images/frozen-dump-arrays.svg)

## The longest match, in advance

Where a descent ends in a node, the answer is the longest match for the
octet: the fringe in this slot, else the longest prefix of the node that
covers the octet, else the longest match of the nodes above. A `Table`
searches for it in every lookup. In a frozen table nothing changes any more,
and every node has exactly one path from the root, so for each of the 256
octets the answer is fixed. `Freeze` finds it once and stores its value.

256 values per node would be far too many. But a prefix covers a range of
octets, so neighbors mostly have the same longest match. A node stores one
value per **range**, and its second bitset, `valueBounds`, has a bit for the
last octet of each range.

Node n#2 of the example has 10.1.0.0/16, 10.1.2.0/23 and the fringe
10.1.7.0/24. That makes five ranges:

![The ranges of node n#2 with the same longest match, and the lookup of octet 5](images/frozen-ranges.svg)

In which range is octet 5? The bits below it say how many ranges end in
front of it: two, so it is the third range, and its value is the third one of
the node.

A fringe is a range of one octet, like 7 here. It is no child any more, there
is nothing below it. And a longest match from above is a value like any
other: in n#3 the two /26 leave the octets 0 to 63 and 192 to 255 free, there
10.0.0.0/8 matches, so its value *core* is stored in n#3 again, for both
ranges. Where not even the nodes above have a match, as in the root of this
table without a default route, the range has a value too, but its bit in
`matches` is not set.

So a value may be stored more than once. In the full Internet table these
are 12% more values than prefixes for IPv4 and 32% for IPv6. But there are
never more than three values per prefix: a prefix adds at most two ranges
to those of its node, a node without prefixes has one, and with path
compression there are no more nodes than prefixes. For a pointer or a
number that is less than what the prefixes needed; if `T` is a large
struct, use a pointer to it.

The `Table` cannot do this. A prefix inserted at the top would change the
longest match in the nodes below it; a persistent update would have to copy
them all.

The idea is not mine, it is from Poptrie (Asai and Ohara, 2015), which stores
equal neighbors among its leaves only once.

Why not store every value only once, with an index per range? I tried it.
The index must be loaded before the value, one more dependent load. With
values of 8 bytes `Lookup` got 18% slower for IPv4 in the caches, 44% over
the whole table and 51% if each lookup waits for the one before, and the
table got larger, 15.1 instead of 12.0 bytes per IPv4 prefix. With structs
of 64 bytes it saved 8% of the memory for IPv4 and 17% for IPv6, but
`Lookup` was 6 to 25% slower. If you want that trade, you can have it: a
`Table[uint32]`, its values are indices into a slice of your own.

## An index in three steps

In a `Table` node, a slot is found in a sparse array: the bitset says
whether the slot is used, the rank, the number of set bits below it, is
the position in the dense `items` slice
([chapter 5](Popcount-Compression.md)). A rank cache stores for each of the 4
bitset words the number of bits in the words below.

The frozen node goes one step further. All children of a node are a
contiguous run in the one big `children` array, so the node does not need
a slice of its own: it stores for each bitset word the **absolute offset**
in `children` where the children of this word begin, `childOffset[w]`. The
rank cache and the start of the run are added up once, when the table is
frozen. The index of the child in slot `i` is then

```
childOffset[i >> 6] + popcount(hasChild[i >> 6] & (1 << (i & 63) - 1))
```

one load of a bitset word, one popcount, one add.

An example. A node has children in the slots 3, 70, 71 and 200, and its run
in `children` starts at index 100:

| word `w` | slots in the word | bits set | `childOffset[w]` |
|---|---|---|---|
| 0 (slots 0..63) | 3 | 1 | 100 |
| 1 (slots 64..127) | 70, 71 | 2 | 101 |
| 2 (slots 128..191) | none | 0 | 103 |
| 3 (slots 192..255) | 200 | 1 | 103 |

Where is the child in slot 71? In word 1, below bit 7, only slot 70 is set,
so it is `children[101 + 1]` = `children[102]`:

![Finding slot 71 of a frozen node in three steps](images/frozen-slot.svg)

The values of a node are a run in `values` in the same way, and the index of a
value is the same sum, with `valueBounds` and `valueOffset`. In the code the two
look alike, with `rank` for the popcount of the bits below:

```go
child := children[wd.childOffset+wd.hasChild.rank(octet)]
value := values[wd.valueOffset+wd.valueBounds.rank(octet)]
```

The bit of the octet itself makes the difference. In `hasChild` it is tested
first, without it there is no child. In `valueBounds` it does not matter: every
octet is in a range.

In the dump, n#1 has its children 1, 5 and 20 all in word 0, its run in
`children` starts at `childOffset[0]` = 1: c#1, c#2, c#3. Node n#3 has a range
that ends in each of its words, its `valueOffset` is 7, 8, 9, 10. Octet 200
is in word 3, there no bit is set below it, so its value is v#10.

## The node in memory

A level of the descent needs one word of `hasChild`, with `w = i >> 6`, and its
`childOffset[w]`, and where the descent ends the same word of `valueBounds`
and its `valueOffset[w]`. Stored field by field, `hasChild` fills the first 32
bytes and `childOffset` begins at byte 64: every level would read two cache
lines.

So the node is stored word by word: `hasChild[w]`, `valueBounds[w]`,
`childOffset[w]` and `valueOffset[w]` side by side are a **word** of 24 bytes,
four of them are the node, 96 bytes.

![A frozen node in memory, ordered by field and by word](images/frozen-groups.svg)

One of the four words still lies in two cache lines. With 32 bytes per word
none would, but then a node would take 128 bytes. I tried that with an
earlier node of 112 bytes: a table that just fit into the L3 no longer did,
37% slower at 524k prefixes. The nodes are a small part of a frozen table,
25,657 of them for the full IPv4 table, 2.5 MB of about 13 MB, but every
lookup reads them.

## Kind and index

A slot of a `Table` node is an interface value, and the lookup asks for
its type. In a frozen table a child is a `ref`, a `uint32` of its own type:
the **kind** in the top 3 bits and an **index** in the other 29. It says what
comes next in the lookup. [Direct pointing](#direct-pointing) uses it too, so
there is one encoding for both.

![The bit layout of a ref, a kind and an index](images/frozen-ref.svg)

| kind | the index points into | the lookup |
|---|---|---|
| `kindMiss` | | is done, no match; never a child |
| `kindValue` | `values` | is done, this is the longest match; never a child |
| `kindNode` | `nodes` | continues at that node |
| `kindLeaf` | `leaves` | checks the prefix of the leaf against the address |
| `kindSkip` | `skips` | checks the base of the jump and continues at its target |

## Direct pointing

Direct pointing is a known technique in IP lookup, not my idea. DIR-24-8
(Gupta, Lin and McKeown, 1998) resolves the first 24 bits of an IPv4
address with one access into a table of 16 million entries, and DPDK's LPM
library is built on it. DXR (Zec, Rizzo and Mikuc, 2012) starts with an
array over the first 16 to 20 bits, Poptrie with 18 bits. BART uses 16
bits, two octets: with a stride of 8 the array ends exactly at a node
boundary, at depth 2, and the rest of the trie stays as it is. The papers
are listed in the [references](The-Idea-Behind-BART.md#references) of The
Idea Behind BART.

The root and the nodes at depth 1 are the same for every lookup of the
same first two octets. So `Freeze` does the walk through depth 0 and 1
once, for all 65,536 combinations of the first two octets, and stores the
result in two arrays:

- `dir[key]`, with `key = octet0 · 256 + octet1`: how the walk through
  depth 0 and 1 ends. An entry is a `ref`, like a child: no match at all
  (`kindMiss`), a final value (`kindValue`), the node at depth 2 to continue
  with (`kindNode`), or a leaf or jump that has to be checked against the
  whole address first (`kindLeaf`, `kindSkip`).
- `fallback[key]`: the longest match of the root and of the node at depth 1,
  also a `ref`: its value, or `kindMiss` for none. It is the answer when a
  leaf or jump in `dir` does not match the address. A walk that goes on at
  depth 2 does not need it: the node there has it in its own values.

![Direct pointing over the first two octets of an address](images/frozen-dir.svg)

To compute an entry, `directPointing` does exactly what a lookup would do:

1. In the root, `octet0`. No child: the entry is the longest match of the
   root for `octet0`, a value or a miss. A leaf: it must be checked against
   the whole address, the longest match of the root becomes the fallback.
2. A node in the root: in that node, `octet1`. Its longest match is the
   fallback now, it includes the one of the root. Then the same cases: no
   child, or a child that is the entry as it is, also a node or a jump.
3. A jump in the root is the subtle case. It leads past depth 1
   without a node. Only the keys whose `octet1` equals the second octet of
   the base of the jump can be below its target; for all others the walk
   ends with the longest match of the root. A jump to a node at depth 2
   needs no check at all, the key already fixes both octets of its base, so
   the entry is its target, a `kindNode`.

The two arrays cost 512 KiB per IP version. For a table of ten prefixes
that would be absurd, and a small trie is shallow and in the cache anyway.
So `Freeze` builds them only for an IP version with at least 1,024
prefixes (`frozenDirMin`); below, the lookup starts at the root like in a
`Table`.

The example table has only seven prefixes, so it gets no direct
pointing. Forced for the dump, the 65,536 entries are 9 ranges of equal
neighbors:

![The direct pointing entries of the example table, equal neighbors as one range](images/frozen-dump-dir.svg)

Every key outside 10.x is a miss. Of the 256 keys 10.x, 253 are answered
by the value of 10.0.0.0/8 with one array access. Only for 10.1, 10.5
and 10.20 does the lookup go on, to the node, the jump and the leaf, with
10.0.0.0/8 as fallback.

For the Tier-1 table of the benchmarks, about a million IPv4 prefixes,
the 65,536 IPv4 keys are:

| entry | keys | |
|---|---|---|
| `kindValue` | 24,326 | done with one array access |
| `kindNode` | 25,440 | continue at depth 2 |
| `kindLeaf` | 1,256 | check one leaf |
| `kindSkip` | 0 | |
| `kindMiss` | 14,514 | no route at all |

and 8,317 keys have a fallback. These are keys, not lookups: how many
lookups end where depends on the addresses looked up. For its 263,000
IPv6 prefixes the same array is almost empty: only 64 keys are used, 59
nodes, 3 leaves, 2 jumps, because its routes lie in only 64 of the /16
blocks, all between 2000 and 2c0f. For IPv6, direct pointing saves the first two levels, but it
does not spread the lookups like for IPv4.

## A lookup, frozen

`Frozen.Lookup` descends like `Table.Lookup`
([chapter 8](A-Lookup-Step-by-Step.md)), but it keeps nothing on the way down,
neither a node with a match nor a bit to test. With direct pointing it
starts at depth 2, or at the target of a jump.

1. `key` from the first two octets, `start = dir[key]`.
2. `kindMiss`: no match. `kindValue`: the value, done. `kindLeaf`: if the
   leaf matches, its value, else `fallback[key]`. `kindSkip`: if the
   address is below the jump, continue at its target, else
   `fallback[key]`. `kindNode`: continue at that node, depth 2.
3. The descent: in node `n`, is the bit of the octet set in `hasChild`? Then
   the child, in three steps as above. A node: one level deeper. A leaf: if it
   matches, its value, done. A jump: if the address is below it, continue at
   its target.
4. No child, or a leaf or jump that does not match: nothing deeper matches.
   The index of the value for this octet, in three steps as above. Its bit in
   `matches` is not set: no match, and no value is loaded. Else its value.

The figure goes through a lookup in these arrays, one step at a time. Seven
prefixes are too few for direct pointing. The checkbox turns it on anyway, as
in the dump of `dir` above.

<div class="bart-demo" data-demo="frozen" data-ips="10.1.7.9 10.1.3.1 10.5.6.10 10.20.31.1 10.9.9.9" markdown>

The figure needs JavaScript, it is in the
[guide on the web](https://gaissmai.github.io/bart/Frozen-Tables/#a-lookup-frozen).

</div>

### Three ends, one way

The first three addresses of the figure find three different kinds of longest
match. A `Table` ends each of these lookups in a different way:

| address | longest match | `Table` | `Frozen` |
|---|---|---|---|
| 10.1.7.9 | 10.1.7.0/24, a fringe | the fringe in slot 7, its value | n#2, octet 7: v#5 |
| 10.1.3.1 | 10.1.2.0/23, a prefix of the last node | slot 3 is empty, search the prefixes of the node | n#2, octet 3: v#3 |
| 10.5.6.10 | 10.0.0.0/8, from above | slot 10 is empty, no prefix here covers it, back to the prefixes of the node at depth 1 | n#3, octet 10: v#7 |

With random addresses the CPU cannot guess which way comes next, and every
wrong guess costs more than the work it saves, see
[Branches without a pattern](Performance-Engineering-in-Go.md#branches-without-a-pattern).
In the full IPv4 table about 70% of the lookups with a match end at a fringe,
30% at a prefix of the last node. In the frozen table both are the same way,
there is nothing to guess. This step alone made a lookup with a match 42%
faster for IPv4 in the caches.

The loop has only `n` and `d` live, which fit the registers: the Go compiler
keeps them there on every level.

## Contains

`Contains` is `Lookup` without the value: the same descent, and the bit in
`matches` is the answer.

It could stop earlier, at the first node with a match for the octet, as
`Table.Contains` does. But that is a test per level, again a branch without a
pattern: when I tried it, the descent to the end was faster, clearly so for
IPv4 hits.

This is the `Contains` of a frozen `Table`. For a `Lite` there is a better way.

## Lite: only yes or no

A `LiteFrozen` has only `Contains`, and *is there a match* is a simpler
question than *which match is the longest*. The answer is one bit, without
ranges and values, and a match decides an octet even if there is something
below it: nothing deeper can change it. So a node of a `LiteFrozen` has two
bits per octet:

| `contained` | `hasChild` | every address below this octet |
|---|---|---|
| 1 | 0 | is contained: a prefix of the node covers it, or the slot holds a fringe |
| 0 | 0 | is not contained |
| 0 | 1 | is not decided yet: go on at the node, leaf or jump below |

The lookup starts with direct pointing as above and descends as long as the
`hasChild` bit is set. Then the `contained` bit is the answer, or the check
of a leaf or jump. The full IPv4 table has no routes longer than /24, there
one node is enough, at depth 2, and in it one word with a bit test.

For 84% of the 65,536 IPv4 keys not even this node is needed, two octets
decide. But returning early was slower than reading a node. The probes of
the benchmarks are random addresses in random routes. Direct pointing
decides about a third of them, the others need a node. This has no pattern,
and a mispredicted branch costs more than one more bit from the caches. So
these keys point to one of two shared nodes, one without any address
contained and one with all of them. Now nearly every IPv4 lookup takes the
same path, direct pointing and one word of one node, and an address with a
match is found in about half the time.

For IPv6 direct pointing still returns early, there the branch has a
pattern: two octets decide nearly all random addresses without a match, but
hardly any address with a match or near a route. So it is predicted well,
and saves the node.

The two bits of an octet lie in one group of 16 bytes, word by word as in
[The node in memory](#the-node-in-memory), then comes `childOffset` for the
four words, and `children` holds only the undecided ones. That is a node of
80 instead of 96 bytes, and `values`, `matches` and `fallback` are gone.

What saves most of the memory is what is not stored at all:

- **Below a `contained` there is nothing.** What a shorter prefix covers cannot
  change the answer. In the example table that is everything: 10.0.0.0/8
  covers the other six prefixes, frozen it is a single node with a single
  bit, for the octet 10.
- **A node with 256 times `contained` is not a node**, but one `contained` in
  the node above. 10.0.0.0/9 and 10.128.0.0/9 are frozen like 10.0.0.0/8.
  Below a jump it is a leaf.

This is what `AggregatePersist` does for a `Lite`, except that a node may
remain where a leaf or a jump would do. So aggregating before `Lite.Freeze`
is not necessary: it saves another 1% for the full IPv4 table and 6% for
IPv6.

It only works because a `LiteFrozen` can answer nothing else. A `Frozen` must
find the longest match, so it needs everything below a prefix too: a longer
one there has a value of its own.

## Freezing

`freezeNode` appends a node and, recursively, everything below it:

1. The index of the node first, `self = len(nodes)`, and an empty node is
   appended. The nodes below get the following indices.
2. The ranges. One ends in front of each prefix and each fringe, one at its
   last octet, and one at octet 255. No comparison is needed, each of these is
   a real bound: on one side the longest match is this prefix or a longer one
   in it, on the other side neither of them.
3. The runs. The children and the values of this node are counted now, so its
   offsets are known, and its runs stay contiguous: the nodes below append
   their own behind them.
4. A value for each range, the longest match of its last octet: the fringe, or
   the longest prefix of the node, with the intersection of
   [chapter 4](The-Bitset-Trick.md), once per range and not in every lookup.
   If there is none, the longest match from above.
5. The children: a node recursively, a leaf as an element of `leaves`, a jump
   as an element of `skips` after its target node is frozen recursively. A
   node below, directly or behind a jump, gets the longest match of this
   octet as its match from above.

The arrays of the example show that order. Node n#1 has its run c#1 to c#3
before n#2 is frozen; n#2 and n#3 have no children. The values follow the same
walk: v#0 for the root, v#1 for n#1, v#2 to v#6 for n#2, v#7 to v#10 for n#3.

After the trie, `directPointing` builds `dir` and `fallback`, and all
arrays are copied to their exact length: `append` leaves spare capacity,
up to a quarter for large arrays, and a frozen table never grows.

Two details guard the encoding. Every index must fit into the 29 bits of
a `ref`; `idx` converts every length and checks it, and
`run` checks the last index of a run too, not only the first. A table
with more than 2²⁹ elements in one array, about 48 GiB of nodes, makes
`Freeze` panic instead of writing an index into the kind bits.

## What it costs, what it gives

Measured on the Tier-1 table of the benchmarks, on an AMD EPYC 9275F,
`Table[*T]`, the probes in a random order; the cache sweep with
`Table[int]`, its million probes one after the other:

| | IPv4 | IPv6 |
|---|---|---|
| `Lookup` in the caches, `Table` → `Frozen`, match / miss | −61% / −22% | −43% / −19% |
| `Lookup` over the whole table ([cache sweep](Performance-Engineering-in-Go.md#what-the-numbers-mean-caches)), throughput / latency | −76% / −66% | |
| `Contains` in the caches, `Lite` → `LiteFrozen`, match / miss | −73% / −44% | −35% / −19% |
| bytes per prefix, `Table` → `Frozen` | 28.6 → 12.0 | 49.4 → 28.5 |
| bytes per prefix, `Lite` → `LiteFrozen` | 19.4 → 1.1 | 40.6 → 7.7 |

Freezing the full IPv4 table takes about 60 ms with pointer values, 7 ms
for a `Lite`; with pointers every value stored costs a write barrier of
the garbage collector.

In the caches an address with a match is found in 6.9 instead of 17.7 ns for
IPv4 and in 21.1 instead of 37.1 ns for IPv6. An address without a match gains
less: its walk mostly ends at an empty slot, without loading an item or a
value, and that is cheap in the `Table` too. Over the whole table, where L1
and L2 are too small, the frozen copy is four times as fast, with less than
half the memory. Direct pointing alone, measured with an earlier node, was
worth a quarter to a third at every size.

A frozen `Lite` is faster still, 4.2 ns for an IPv4 address with a match: the
answer is one bit in the node, no matter whether it is yes or no.

The gap to a pure forwarding structure like Poptrie gets smaller, but does
not close: Poptrie resolves 18 bits instead of 16 and has 16-bit leaves
instead of an arbitrary `T`. In exchange, a frozen
BART table keeps path compression, so long IPv6 host routes stay cheap,
and it needs no separate routing table beside it for updates.

### By the length of the match

`BenchmarkLookupDepth` splits the lookups over the whole table by the
length of the longest match: 1Mi addresses per group, in the order of
the probes as in the cache sweep, independent lookups (throughput) and
dependent ones (chase, latency). The misses lie near the routes, so the
walk goes down before it misses. Time per lookup:

| longest match | `Lookup`, `Table` → `Frozen` | chase, `Table` → `Frozen` |
|---|---|---|
| IPv4 /8–/16 | 16.6 → 7.8 ns, −53% | 32.3 → 17.4 ns, −46% |
| IPv4 /17–/24 | 42.1 → 11.1 ns, −74% | 96.3 → 33.5 ns, −65% |
| IPv4 miss | 10.0 → 7.1 ns, −29% | |
| IPv6 /17–/32 | 26.4 → 12.9 ns, −51% | 49.0 → 28.8 ns, −41% |
| IPv6 /33–/40 | 36.8 → 16.4 ns, −55% | 60.9 → 37.5 ns, −38% |
| IPv6 /41–/48 | 51.4 → 24.2 ns, −53% | 85.6 → 51.5 ns, −40% |
| IPv6 miss | 31.5 → 22.9 ns, −27% | |

The frozen copy is faster in every group, most for the IPv4 /17–/24,
where 1.06M of the 1.08M IPv4 routes lie: direct pointing resolves the
first two octets, of three nodes one is left. Its chase of 33.5 ns is
close to the 33 ns of the cache sweep over the whole table.

The difference in latency between one group and the next shows roughly what
one more level costs:

| | `Table` | `Frozen` |
|---|---:|---:|
| IPv4 /8–/16 → /17–/24 | +64.1 ns | +16.1 ns |
| IPv6 /17–/32 → /33–/40 | +11.9 ns | +8.7 ns |
| IPv6 /33–/40 → /41–/48 | +24.6 ns | +14.1 ns |

For IPv4 both walks add the same node, the one at depth 2. In the `Table`
it costs four times as much: the node, its items and the fringe or leaf with
the value are separate objects on the heap, in the frozen copy they are one
node and one value in flat arrays of less than half the size. The IPv6 table
is smaller, with 263k routes more of it is in the caches: a level costs 9 to
14 ns in the frozen copy, 12 to 25 ns in the `Table`.

Independent lookups gain more than dependent ones: a frozen lookup has
fewer instructions, more of them fit into the window of the CPU at once,
and their cache misses overlap.

A miss is cheap, although it goes about as deep as a match: 90% of the
IPv4 misses end in a node at depth 2, the IPv6 misses at depth 3 to 5. But
nine of ten or more end at an empty slot, and to see that, the node is
enough, no item and no value is loaded. The nodes are the smaller part of
the memory, 4 of 31 MB in the IPv4 table. So there is less to save for the
frozen copy, 27 to 29%.

## How it came about

The frozen table came about in steps. The percentages of the first three
were measured with the benchmarks of that time, which ran their probes in
a fixed order: the branch predictor learned the lookups, and the gains in
the caches look larger than they are.

My first guess was that the pointers cost the time: every slot of a `Table`
node is an interface value, every fringe and leaf an object on the heap. A
prototype with flat arrays and indices needed a third of the memory, but
was only 3% faster: the changes of level were still there, now through an
index. The second prototype removed level changes with direct pointing,
about 30% for IPv4. The third gave each child a covered bit, so a lookup
knew on the way down which nodes hold a match; `Table` has since taken the
idea over as a bitset of covered octets per node ([chapter
5](Popcount-Compression.md#the-node)).

With probes in a random order the frozen copy was hardly faster than the
`Table` in the caches, 3% for IPv4 hits instead of 30%. The hardware
counters showed fewer cache misses than in the `Table`, but more
mispredicted branches: the test of the covered bit has no pattern for
random addresses, and the remembered node was one live variable too many
for the registers. So each node got the longest match above it as a field of
its own. That removed both, a lookup with a match got 28% faster for IPv4 and
20% for IPv6. Then the nodes, until now split into a hot array for the descent
and a cold one with the prefixes, became one array again: the split had gained
little, a level read one cache line in either layout.

Up to then a frozen `Lite` was a frozen `Table` without values. The idea to
decide the octets in advance came from a look at
[netipz](https://github.com/oschwald/netipz) by Gregory Oschwald, an IP set
that stores only where membership changes, for large IPv4 sets in a bitmap
over all /24s. In a trie the same works for each node on its own. The two
shared nodes for IPv4 come from there too: netipz reads a bit for every
/16, also where the whole /16 has the same answer.

That led back to the frozen `Table`. If a frozen `Lite` can decide its octets
in advance, a frozen `Table` can have its longest matches ready, with the
ranges of Poptrie to store each only once. The prefixes, the match above and
the search at the end of the descent were gone, and a lookup with a match got
another 42% faster for IPv4 and 20% for IPv6.

## Using it

A frozen table has a much smaller API than a `Table`: `Frozen` has only
`Lookup` and `Contains`, `LiteFrozen` only `Contains`. No updates, no
`LookupPrefix`, no `Supernets` or `Subnets`, no `Overlaps`, no iteration,
no `Equal`, no `Fprint`. Everything else stays with the `Table`, which
the program keeps anyway.

When freezing pays off, the pattern is the one of
[chapter 10](Persistence-and-Transactions.md): the writer keeps the `Table`,
applies the updates, freezes a snapshot and publishes it; the readers load
the current frozen table without any lock.

```go
var fib atomic.Pointer[bart.Frozen[*Route]]
fib.Store(rib.Freeze()) // before the readers start, also with an empty rib

// writer, after a batch of updates
fib.Store(rib.Freeze())

// readers
route, ok := fib.Load().Lookup(ip)
```

With `rib.AggregatePersist().Freeze()` the frozen table gets smaller
again, every lookup gives the same result, up to values equal by an
`Equal` method of `T`. For a `Lite` it is not necessary, see
[Lite: only yes or no](#lite-only-yes-or-no).

One thing to keep in mind: the frozen table has its own trie, but the
values are copied by assignment, as by every method except `Table.Clone`.
With `Table[*Route]` the table and the frozen copy point to the same
routes. Don't change a route in place; store a new one and freeze again.

---

Previous: [10. Persistence and Transactions](Persistence-and-Transactions.md) ·
Next: [12. Performance Engineering in Go](Performance-Engineering-in-Go.md)
