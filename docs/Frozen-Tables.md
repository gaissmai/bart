# 11. Frozen Tables

> **In short:** `Table.Freeze` and `Lite.Freeze` make an immutable copy of a
> table that can only answer `Lookup` and `Contains`, but faster and with
> less memory. It is the same trie, compiled into a few flat arrays
> without pointers; the first two octets of an address are resolved by
> one array access, *direct pointing*, and every node knows the longest
> match above it, so a lookup keeps nothing on the way down and reads the
> prefixes of one node only. Freezing
> is optional: a `Table` or `Lite` does everything on its own, a frozen
> copy pays off only for large tables that are read far more often than
> they change. A frozen `Lite` keeps even less, only the answers for
> `Contains`. This chapter explains how a frozen table is built, as a
> guide to `frozen.go` and `frozen_lite.go`.

## Why a second structure

A lookup in BART descends the trie level by level, an IPv4 lookup in the
full Internet table passes about three levels. Where the next node is in
memory is known only after the current node has been read: the loads
depend on each other, the CPU cannot overlap them, and every change of
level costs at least one full memory access. A frozen table attacks that
chain. It is the same trie in flat arrays, indices instead of pointers,
the first two octets are resolved by one array access, and every node
knows the longest match above it, so the descent keeps nothing and reads
the prefixes of one node only.

Why not put this into `Table` itself? A `Table` is mutable and
persistent. A persistent update copies the path it changes; with the
array of direct pointing it would have to copy 512 KiB on every update,
and every function that changes the trie, from `Insert` to `Union` and
`AggregatePersist`, would have to keep the array in sync. Frozen, the
array is built once and never changes.

For such a table the work can be split, as in a router. The control
plane keeps the routing table, the RIB: complete, updated whenever a
route changes. The data plane forwards with the forwarding table, the
FIB: compiled from the RIB for fast lookups and replaced as a whole when
the RIB has changed. In that role a `Table` is the RIB, a `Frozen` the
FIB, and `Freeze` the compilation. But the split is a choice, not a
requirement: most programs need no FIB, a `Table` alone is fast, can be
updated at any time and has the full API. Unlike a classic FIB, a
`Frozen` keeps every prefix and any value `T`; `AggregatePersist` before
`Freeze` does what FIB compression does in a router, it removes the
prefixes that change no lookup and merges neighbors with the same value.

The chapter describes the frozen `Table` first. A frozen `Lite` has the same
kind of arrays, but a simpler node, see
[Lite: only yes or no](#lite-only-yes-or-no).

How the frozen table came about is told at the end, in
[How it came about](#how-it-came-about).

## The same trie, flat

A frozen table holds exactly the trie of the table: the same nodes, the
same slots with nodes, fringes, leaves and skip edges, here called jumps,
the same prefixes in the same nodes. Only the representation is different.

![A Table node with pointers and the same node in the flat arrays of a frozen table](images/frozen-layout.svg)

There are five arrays for the trie; direct pointing adds two more, see
[below](#direct-pointing).

| array | element | what it holds |
|---|---|---|
| `children` | `ref`, 4 bytes | the children of all nodes, one per occupied slot |
| `nodes` | 112 bytes per node | the bitsets of the children and prefixes, where the children and the prefix values are, the number of prefixes, the match above the node |
| `leaves` | prefix and `T` | the leaves |
| `skips` | 32 bytes | the jumps of path compression: base, depth, target node |
| `values` | `T` | the values of all prefixes and fringes |

A node is not an object of its own on the heap, it is an element of the
array `nodes`, and its index `n` takes the place of the pointer. Its fields
are those of a `Table` node without `covered`, and with offsets instead of
slices: the bitset `hasChild` with a bit per occupied slot, for each of its
4 words `childOffset`, where its children begin in `children`, the prefix
bitset with the same kind of offset `valueOffset` into `values`, the number
of prefixes, and the match above the node. How the offsets find a slot
follows in [A slot in three steps](#a-slot-in-three-steps), how the fields
are arranged in memory in [The node in memory](#the-node-in-memory).

The pictures in this chapter come from the internal debug dump of a
frozen table, for the example table of
[chapter 8](A-Lookup-Step-by-Step.md). The dump reads the arrays and prints
the trie in the format of the `Table` dump shown there, a line that says
whether the IP version has direct pointing, and at the end of each line
where the element is: `n#` the index of a node in `nodes`, `v#` of a value in `values`, `l#` of a leaf, `s#` of a jump, and
`above v#` for [the match above a node](#the-match-above-a-node).

![The example trie of chapter 8 as dump of the frozen table, with the indices into the arrays](images/frozen-dump-tree.svg)

Without these notes the dump of the frozen table is the dump of the
table, character for character. The tests compare exactly that, for
the tables they freeze, the full table and `FuzzFrozen` included: the
whole structure, not only the answers of some lookups.

## A slot in three steps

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

An example. A node uses the slots 3, 70, 71 and 200, and its run in
`children` starts at index 100:

| word `w` | slots in the word | bits set | `childOffset[w]` |
|---|---|---|---|
| 0 (slots 0..63) | 3 | 1 | 100 |
| 1 (slots 64..127) | 70, 71 | 2 | 101 |
| 2 (slots 128..191) | none | 0 | 103 |
| 3 (slots 192..255) | 200 | 1 | 103 |

Where is the child in slot 71? In word 1, below bit 7, only slot 70 is set,
so it is `children[101 + 1]` = `children[102]`:

![Finding slot 71 of a frozen node in three steps](images/frozen-slot.svg)

The prefixes work the same way, with the prefix bitset and `valueOffset[w]`
pointing into `values`.

The dump can also print the arrays as they are, node by node: the
bitsets and offsets, then each prefix with the index of its value and
each slot with the index of its child, `c#`.

![The arrays of the frozen example table, node by node](images/frozen-dump-arrays.svg)

Node n#1 has its slots 1, 5 and 20 all in word 0, its run in `children`
starts at `childOffset[0]` = 1: c#1, c#2, c#3. Node n#2 shows the prefixes
with two words: prefix 1 (10.1.0.0/16) is in word 0, `valueOffset[0]` = 1,
so its value is v#1; prefix 129 (10.1.2.0/23) is in word 2,
`valueOffset[2]` = 2, no bit below it in that word, so its value is v#2.

## The node in memory

A level of the descent needs exactly two fields of the node: the word
`hasChild[w]`, with `w = i >> 6`, and its `childOffset[w]`. Stored field by
field, they are far apart: `hasChild` fills the first 32 bytes, the offsets
follow, and `hasChild[1]`, `childOffset[1]` and `valueOffset[1]` lie between
byte 8 and byte 56, depending on where the node starts in two cache lines.

So the node is stored word by word. The values of one word form a
**group** of 16 bytes: `hasChild[w]`, `childOffset[w]` and `valueOffset[w]`,
the offset for the same word of the prefix bitset, which fills the group. The
four groups fill the first 64 bytes; the prefix bitset, the match above
and the number of prefixes follow, they are read only in the node where
a lookup ends. A node is 104 bytes of data padded to 112, a multiple of
16: a group never crosses a cache line, and a level reads one line,
without the nodes being aligned to lines.

![A frozen node in memory, ordered by field and by word](images/frozen-groups.svg)

The frozen table had two arrays at first, a hot part with
what the descent reads, one cache line, and a cold part with the
prefixes, after *hot/cold splitting*. It gained little: a level reads
one line in either layout, and the nodes are a small part of a frozen
table, 25,657 of them for the full IPv4 table, 2.9 MB of about 15 MB. In
one array the prefixes of the node where a lookup ends lie in the node
itself, often in a line the prefetcher has already brought: on synthetic
tables of 8k to 262k prefixes a lookup got 6 to 21% faster, with the
same memory. Padded to 128 bytes, the offset of a node would be a shift
instead of a multiplication by 112, but a table that just fit into the
L3 no longer did: 37% slower at 524k prefixes.

## Kind and index

A slot of a `Table` node is an interface value, and the lookup asks for
its type. In a frozen table a child is a `ref`, a `uint32` of its own type:
the **kind** in the top 3 bits and an **index** in the other 29. It says what
comes next in the lookup. [The match above a node](#the-match-above-a-node)
and [direct pointing](#direct-pointing) use it too, so there is one encoding
for all of them.

![The bit layout of a ref, a kind and an index](images/frozen-ref.svg)

| kind | the index points into | the lookup |
|---|---|---|
| `kindMiss` | | is done, no match; never a child |
| `kindValue` | `values` | is done, this is the match; a child of this kind is a fringe |
| `kindNode` | `nodes` | continues at that node |
| `kindLeaf` | `leaves` | checks the prefix of the leaf against the address |
| `kindSkip` | `skips` | checks the base of the jump and continues at its target |

A fringe in a `Table` is a heap object that holds only a value. Frozen, it
is just the index of its value in `values`: a fringe match is one load,
and 70% of the IPv4 lookups in the full table end at a fringe.

## The match above a node

In a trie, every node has exactly one path from the root. The prefixes on
that path that cover the address of the node are therefore fixed, and so is
the longest of them: the **match above** the node. A lookup that ends in a
node without a match of its own has that match as its answer.

`Freeze` passes it down while it builds the arrays. The root has none.
Below a slot of node `n`, the match above is the longest prefix of `n`
that covers the octet of the slot, if there is one, else the match above
`n`: prefixes of `n` are longer than any above it. That is the
intersection of [chapter 4](The-Bitset-Trick.md), done once per occupied
slot, not on every lookup. It is stored in the node, `above`, as a `ref`:
its value, or `kindMiss` for none.

In the example, 10.0.0.0/8 (v#0) covers the octets 1 and 5 of n#1, the
slots of the node n#2 and of the jump to n#3: both have the match above
v#0, in the dump `above v#0`.

The `Table` cannot do this. A prefix inserted at the top would change the
match above every node below it; a persistent update would have to copy
them all.

## Direct pointing

Direct pointing is common ground in IP lookup, not my idea. DIR-24-8
(Gupta, Lin and McKeown, 1998) resolves the first 24 bits of an IPv4
address with one access into a table of 16 million entries, and DPDK's
LPM library is built on it. DXR (Zec, Rizzo and Mikuc, 2012) starts with
an array over the first 16 to 20 bits, Poptrie with 18 bits. BART uses 16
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
- `fallback[key]`: the longest match among the prefixes of the root and of
  the node at depth 1, also a `ref`: its value, or `kindMiss` for none. It is
  the answer when a leaf or jump in `dir` does not match the address. A
  walk that goes on at depth 2 does not need it: the node there has the
  same match as its match above.

![Direct pointing over the first two octets of an address](images/frozen-dir.svg)

To compute an entry, `directPointing` does exactly what a lookup would do:

1. In the root, slot `octet0`. An empty slot: the answer is the longest
   root prefix that covers `octet0`, or a miss. A fringe: that is the
   match. A leaf: it must be checked against the whole address, the root
   prefix becomes the fallback.
2. A node in the root slot: in that node, slot `octet1`, and its prefixes
   are longer than those of the root, so its longest match covering
   `octet1` replaces the root match as the fallback. Then the same cases
   for its slot: a child there, also a node or a jump, is the entry as it is.
3. A jump in the root slot is the subtle case. It leads past depth 1
   without a node. Only the keys whose `octet1` equals the second octet of
   the base of the jump can be below its target; for all others the walk
   ends with the root match. A jump to a node at depth 2 needs no check
   at all, the key already fixes both octets of its base, so the entry is
   its target, a `kindNode`.

The two arrays cost 512 KiB per IP version. For a table of ten prefixes
that would be absurd, and a small trie is shallow and in the cache anyway.
So `Freeze` builds them only for an IP version with at least 1,024
prefixes (`frozenDirMin`); below, the lookup starts at the root like in a
`Table`.

The example table has only seven prefixes, so it gets no direct
pointing. Forced for the dump, the 65,536 entries are 9 runs of equal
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
([chapter 8](A-Lookup-Step-by-Step.md)) and returns at a fringe or a
matching leaf. Unlike `Table.Lookup` it keeps nothing on the way down,
neither a node with a match nor a bit to test. With direct pointing it
starts at depth 2, or at the target of a jump.

1. `key` from the first two octets, `start = dir[key]`.
2. `kindMiss`: no match. `kindValue`: the value, done. `kindLeaf`: if the
   leaf matches, its value, else `fallback[key]`. `kindSkip`: if the
   address is below the jump, continue at its target, else
   `fallback[key]`. `kindNode`: continue at that node, depth 2.
3. The descent: in node `n`, the child in the slot of the octet of this
   depth, in three steps as above. A node: one level deeper. A fringe: done.
   A leaf: check it; if it does not match, stop. A jump: check it and
   continue at its target, or stop. No child: stop.
4. The descent stops in a node `n`. Its prefixes are the longest left: if
   it has any (`npfx`), intersect its prefix bitset with the
   ancestors of the octet, as in [chapter 4](The-Bitset-Trick.md); the
   highest bit is the longest match.
5. Otherwise the match above `n`, its `above`, or no match.

The match of depth 0 and 1 needs no extra variable either: it is the
match above the node at depth 2 where the descent starts. Only a leaf or
jump in `dir` that does not match needs `fallback[key]`.

The figure goes through a lookup in these arrays, one step at a time. Seven
prefixes are too few for direct pointing. The checkbox turns it on anyway, as
in the dump of `dir` above.

<div class="bart-demo" data-demo="frozen" data-ips="10.1.7.9 10.1.3.1 10.5.6.10 10.20.31.1 10.9.9.9" markdown>

The figure needs JavaScript, it is in the
[guide on the web](https://gaissmai.github.io/bart/Frozen-Tables/#a-lookup-frozen).

</div>

### The same in the trie

The arrays are a trie in another form, so every lookup is also a way through
the trie. The three pictures below show this way in the dump from the
beginning of the chapter, without direct pointing, so it starts at the root.
The three addresses end in three different ways: at a fringe, at a prefix of
the last node, and at the match above it.

**10.1.7.9** ends at a fringe. The way goes from the root n#0 to n#1 and
n#2. In slot 7 of n#2 is the fringe 10.1.7.0/24. A longer prefix cannot match
the address: there is nothing below a fringe. So its value v#3 is the answer,
and the prefixes of the three nodes are not read.

![The lookup of 10.1.7.9 ends at a fringe](images/frozen-lookup-fringe.svg)

**10.1.3.1** ends in the empty slot 3 of n#2. The prefixes of n#2 are read:
10.1.2.0/23 covers the octet 3, the answer is v#2. The match above n#2,
v#0, is shorter and not needed.

![The lookup of 10.1.3.1 ends in an empty slot of n#2, whose prefixes match](images/frozen-lookup-end.svg)

**10.5.6.10** passes the jump to n#3. In n#3 the slot 10 is empty and
neither /26 covers .10, the end node misses. The answer is the match
above n#3, v#0, the value of 10.0.0.0/8: read from n#3, which the
descent has just loaded. `Table.Lookup` remembers n#1 on the way down
and reads its prefixes at the end; the frozen table reads one set of
prefixes, n#3, and none of n#1.

![The lookup of 10.5.6.10 finds nothing in n#3 and takes the match above it](images/frozen-lookup-above.svg)

With direct pointing the same lookup would read `dir[10.5]`, the jump s#0.
The address is below it, the descent starts at n#3, misses the same way,
and the answer is again the match above n#3.

So the prefixes are read for one node at most, the end node. The loop has only
`n` and `d` live, which fit the registers: the Go compiler keeps them
there on every level, and the CPU has no branch to mispredict on whether
a node holds a match.

## Contains

`Contains` only needs to know whether any prefix matches, not which one is
the longest. It descends like `Lookup` and asks at the end node: is there
a match above it, or does one of its prefixes cover the octet? That is
the only read of prefixes, where `Table.Contains` tests the covered
octets of every node on the way down, until one matches.

It could stop earlier, at the first node with a match above. But that is
the test per level, the branch without a pattern; the descent to the end
without it is faster, clearly so for IPv4 hits.

This is the `Contains` of a frozen `Table`. For a `Lite` there is a better way.

## Lite: only yes or no

A `LiteFrozen` has only `Contains`, and *is there a match* is a simpler
question than *which match is the longest*: for most octets of a node,
`Freeze` can answer it in advance. So the node of a `LiteFrozen` does not
store its prefixes, it stores the answers, two bits per octet:

| `contained` | `hasChild` | every address below this octet |
|---|---|---|
| 1 | 0 | is contained: a prefix of the node covers it, or the slot holds a fringe |
| 0 | 0 | is not contained |
| 0 | 1 | is not decided yet: go on at the node, leaf or jump below |

The lookup starts with direct pointing as above and descends as long as the
`hasChild` bit is set. Then the `contained` bit is the answer, or the check
of a leaf or jump. The full IPv4 table has no routes longer than /24, there
one node is enough, at depth 2, and in it one word with a bit test, instead
of a child to load, its kind to look at and maybe prefixes to intersect.

For 84% of the 65,536 IPv4 keys not even this node is needed, two octets
decide. But to return early was slower than to read a node. Of random
addresses in random routes, the probes of the benchmarks, direct pointing
decides about a third, the others need a node, without a pattern, and a
mispredicted branch costs more than one more bit from the caches. So these
keys point to one of two shared nodes, one without any address contained and
one with all of them. Now nearly every IPv4 lookup takes the same path,
direct pointing and one word of one node, and an address with a match is
found in about half the time.

For IPv6 direct pointing still returns early, there the branch has a
pattern: two octets decide nearly all random addresses without a match, but
hardly any address with a match or near a route. So it is predicted well,
and saves the node.

The two bits of an octet lie in one group of 16 bytes, word by word as in
[The node in memory](#the-node-in-memory), then comes `childOffset` for the
four words, and `children` holds only the undecided ones. That is a node of
80 instead of 112 bytes, and prefixes, match above, `values` and `fallback`
are gone.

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
find the value of the longest match, so it keeps every prefix.

## Freezing

`freezeNode` appends a node and, recursively, everything below it:

1. The index of the node first, `self = len(nodes)`, and an empty node is
   appended. The nodes below get the following indices.
2. The prefixes: the bitset unchanged, `valueOffset` counted from the current
   end of `values`, then the prefix values are appended, in bitset order.
3. The children: the whole run of the node is reserved in `children` before
   the recursion, so that it stays contiguous; the nodes below append
   their own runs behind it. Then each child is filled in: a node recursively,
   a fringe as the index of its value, a leaf as an element of `leaves`, a
   jump as an element of `skips` after its target node is frozen
   recursively. A node below the slot, directly or behind a
   jump, gets its match above: the longest prefix of this node covering
   the octet of the slot, else the match above this node.
4. The node is assembled in a local variable and stored at the end, by
   index, because the recursion may have reallocated the array.

The arrays of the example show that order. Node n#1 reserves its run
c#1 to c#3 before n#2 is frozen, so the run of n#2 comes behind it, c#4.
The values follow the same walk: v#0 for the prefix of n#1, v#1 and v#2
for the prefixes of n#2, v#3 for its fringe, then v#4 and v#5 for n#3.

After the trie, `directPointing` builds `dir` and `fallback`, and all
arrays are copied to their exact length: `append` leaves spare capacity,
up to a quarter for large arrays, and a frozen table never grows.

Two details guard the encoding. Every index must fit into the 29 bits of
a `ref`; `idx` converts every length and checks it, and
`run` checks the last index of a run too, not only the first. A table
with more than 2²⁹ elements in one array, about 56 GiB of nodes, makes
`Freeze` panic instead of writing an index into the kind bits.

## What it costs, what it gives

Measured on the Tier-1 table of the benchmarks, on an AMD EPYC 9275F,
`Table[*T]`, the probes in a random order; the cache sweep with
`Table[int]`, its million probes one after the other:

| | IPv4 | IPv6 |
|---|---|---|
| `Lookup` in the caches, `Table` → `Frozen`, match / miss | −33% / −7% | −28% / ~ |
| `Lookup` over the whole table ([cache sweep](Performance-Engineering-in-Go.md#what-the-numbers-mean-caches)), throughput / latency | −52% / −50% | |
| `Contains` in the caches, `Lite` → `LiteFrozen`, match / miss | −73% / −46% | −36% / −20% |
| bytes per prefix, `Table` → `Frozen` | 28.6 → 13.9 | 49.4 → 30.2 |
| bytes per prefix, `Lite` → `LiteFrozen` | 19.4 → 1.1 | 40.6 → 7.7 |

Freezing the full IPv4 table takes about 50 ms with pointer values, 8 ms
for a `Lite`; with pointers every value stored costs a write barrier of
the garbage collector.

An address with a match is found 33% faster for IPv4 and 28% for IPv6, in
the caches. An address without a match gains little: its walk mostly ends
at an empty slot, without loading an item or a value, and that is cheap in
the `Table` too. Over the whole table, where L1 and L2 are too small, the
frozen copy is more than twice as fast, with half the memory. Direct
pointing is worth a quarter to a third at every size.

A frozen `Lite` gains more, also without a match: the answer is one bit in
the node, no matter whether it is yes or no.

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
| IPv4 /8–/16 | 17.2 → 8.6 ns, −50% | 32.1 → 18.8 ns, −41% |
| IPv4 /17–/24 | 42.6 → 18.8 ns, −56% | 89.6 → 46.6 ns, −48% |
| IPv4 miss | 10.0 → 8.7 ns, −13% | |
| IPv6 /17–/32 | 26.4 → 17.4 ns, −34% | 49.9 → 36.4 ns, −27% |
| IPv6 /33–/40 | 37.6 → 26.7 ns, −29% | 61.6 → 48.5 ns, −21% |
| IPv6 /41–/48 | 51.9 → 32.8 ns, −37% | 86.2 → 63.5 ns, −26% |
| IPv6 miss | 31.6 → 28.2 ns, −11% | |

The frozen copy is faster in every group, most for the IPv4 /17–/24,
where 1.06M of the 1.08M IPv4 routes lie: direct pointing resolves the
first two octets, of three nodes one is left. Its chase of 46.6 ns is
close to the 48.5 ns of the cache sweep over the whole table.

What a level costs shows in the latency, the step from one group to the
next:

| | `Table` | `Frozen` |
|---|---:|---:|
| IPv4 /8–/16 → /17–/24 | +57.5 ns | +27.8 ns |
| IPv6 /17–/32 → /33–/40 | +11.7 ns | +12.1 ns |
| IPv6 /33–/40 → /41–/48 | +24.6 ns | +15.0 ns |

For IPv4 both walks add the same node, the one at depth 2. In the `Table`
it costs twice as much: the node, its items and the fringe or leaf with
the value are separate objects on the heap, in the frozen copy they lie in
flat arrays of half the size. The IPv6 table is smaller, with 263k routes
more of it is in the caches: a level costs 12 to 15 ns in the frozen copy,
12 to 25 ns in the `Table`.

Independent lookups gain more than dependent ones: a frozen lookup has
fewer instructions, more of them fit into the window of the CPU at once,
and their cache misses overlap.

A miss is cheap, although it goes about as deep as a match: 90% of the
IPv4 misses end in a node at depth 2, the IPv6 misses at depth 3 to 5. But
nine of ten or more end at an empty slot, and to see that, the node is
enough, no item and no value is loaded. The nodes are the smaller part of
the memory, 4 of 31 MB in the IPv4 table. So there is little to save for
the frozen copy, 11 to 13%.

## How it came about

The frozen table came about in steps. The percentages of the first three
were measured with the benchmarks of that time, which ran their probes in
a fixed order: the branch predictor learned the lookups, and the gains in
the caches look larger than they are.

My first guess was that the pointers cost the time, every slot of a
`Table` node an interface value, every fringe and leaf an object on the
heap. A prototype with flat arrays and indices was 3% faster and needed a
third of the memory: the change of level stayed, now through an index.
The second prototype removed level changes with direct pointing, about
30% for IPv4. The third gave each child a covered bit, so a lookup
knew on the way down which nodes hold a match; `Table` has since taken
the idea over as a bitset of covered octets per node
([chapter 5](Popcount-Compression.md#the-node)).

With probes in a random order the frozen copy was hardly faster than the
`Table` in the caches, 3% for IPv4 hits instead of 30%. The hardware
counters showed fewer cache misses than in the `Table`, but more
mispredicted branches: the test of the covered bit has no pattern for
random addresses, and the remembered node was one live variable too many
for the registers. The match above a node removed both, a lookup with a
match got 28% faster for IPv4 and 20% for IPv6. The last step merged the
hot and the cold array into one array of nodes, see
[the node in memory](#the-node-in-memory).

Up to then a frozen `Lite` was a frozen `Table` without values. The idea to
decide the octets in advance came from a look at
[netipz](https://github.com/oschwald/netipz) by Gregory Oschwald, an IP set
that stores only where membership changes, for large IPv4 sets in a bitmap
over all /24s. In a trie the same works for each node on its own. The two
shared nodes for IPv4 come from there too: netipz reads a bit for every
/16, also where the whole /16 has the same answer.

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
