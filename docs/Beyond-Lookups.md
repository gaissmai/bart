# 9. Beyond Lookups: What the Bitsets Give

> **In short:** the node structure of the previous chapters is not only
> good for lookups. Prefix queries, comparing two tables and aggregating
> prefixes all work on whole bitsets at a time, with the precomputed tables
> of the packages `lpm` and `allot`; union and difference just use these
> queries. There is a price: the bits yield the
> prefixes of a node in index order, not in address order, so everything
> that must come out sorted needs extra work.

## Insert and delete

A trie needs no rebalancing. Insert and delete follow the path of the
prefix, at most 4 nodes for IPv4 and 16 for IPv6, and change one node:
set or clear a bit, insert or remove an item in its packed slice
(chapter 5). Only where a slot gets its second prefix or a node loses its
second entry, a split or a merge changes the structure locally, as shown
in chapter 7. Nothing else in the table moves.

## Prefix queries

The lookups of chapter 8 take an address. These methods take a prefix:

- `LookupPrefix(pfx)`: the value of the longest stored prefix that covers
  all of `pfx`; for a `Lite` only whether there is one;
- `LookupPrefixLPM(pfx)`: the same, and also that stored prefix itself;
- `Supernets(pfx)`: all stored prefixes that cover `pfx`, the longest first;
- `Subnets(pfx)`: all stored prefixes inside `pfx`, in CIDR order;
- `OverlapsPrefix(pfx)`: is any stored prefix inside `pfx`, or covers it?

They walk down like a lookup, but only to the node where `pfx` ends: in
that node `pfx` is a prefix of the stride itself, with an ART index. And
for that index the precomputed tables give both directions at once:

- `lpm.LookupTbl[idx]`, from chapter 4: the index and its **ancestors**,
  the prefixes of this node that cover `pfx`;
- `allot.PfxRoutesLookupTbl[idx]`: the index and its **subtree**, the
  prefixes of this node inside `pfx`;
- `allot.FringeRoutesLookupTbl[idx]`: the **octets** covered by `pfx`, the
  slots whose whole content lies inside `pfx`.

An example on the table of chapter 8, the prefix `10.1.0.0/21`. It ends in
the node at depth 2 with the base `10.1.0.0/16`. There it is
`0/5 = 00000₂/5`, the index 32:

![Supernets and subnets of a prefix in one node](images/subnets-allot.svg)

- `Supernets(10.1.0.0/21)`: in this node, the ancestors of 32 that are
  stored: only 1, `10.1.0.0/16`. Above it, the node at depth 1 adds
  `10.0.0.0/8` as in a lookup. Result: **`10.1.0.0/16`, `10.0.0.0/8`**.
- `Subnets(10.1.0.0/21)`: the stored prefixes in the subtree of 32: 129,
  `10.1.2.0/23`. The occupied slots among the octets 0 to 7: slot 7, the
  fringe `10.1.7.0/24`. Result: **`10.1.2.0/23`, `10.1.7.0/24`**. If slot 7
  held a whole subtrie, all of it would belong to the result, without any
  further test.
- `OverlapsPrefix` asks both directions and only needs to know whether any
  bit is left. `8.0.0.0/6` is the index 66 in the root, it covers the octets
  8 to 11, slot 10 is occupied: **true**, without descending at all.
  `192.0.2.0/24` meets an empty slot: **false**.

A skip edge needs one rule more: if it jumps past the node where `pfx`
ends, everything behind it is either inside `pfx` or disjoint from it, one
comparison of its base decides.

## Comparing two tables

### Equal

Two tables are equal if they hold the same prefixes with equal values. The
canonical structure of chapter 7 makes that a structural comparison: equal
content means equal shape. In every node pair:

1. compare the bitsets, two times 32 bytes: any difference, and the tables
   differ;
2. the bitsets are equal, so the items of both nodes are in the same order:
   compare them pairwise, the values with their `Equal` method if the type
   has one, the slots by kind, and descend into child nodes.

Versions of a table made by persistent updates or transactions (chapter
10) share most of their nodes. A shared node is equal to itself without
looking inside, so comparing two versions only costs the paths where they
differ.

`BenchmarkEqual` shows the difference on the EPYC, for the full Tier-1
tables, IPv4 and IPv6 together:

| | `Table[int]` | `Lite` |
|---|---:|---:|
| two tables built independently | 37.4 ms | 17.9 ms |
| two versions, one route replaced by another prefix | 0.69 µs | 0.72 µs |

Built independently, the tables share no node, so `Equal` walks all of
them; `Table[int]` also compares the values, and its larger nodes move
more bytes through the caches. The two versions share everything except
the paths of the two updates: a few nodes compared, on each level
mostly pointers. That is 25,000 to 54,000 times faster, and it doesn't
depend on the size of the table. The values hardly appear, so `Table`
and `Lite` are equally fast.

The sizes must be equal for this measurement. With a different number of
prefixes `Equal` returns at once, without comparing a node.

### Overlaps

`Overlaps(a, b)` asks whether any prefix of table `a` overlaps any prefix
of table `b`. Done naively, that is every prefix against every prefix. BART
walks both tries in parallel and always compares two nodes at the same
position, same depth and same base:

![Overlaps compares two nodes at the same position](images/overlaps-nodes.svg)

In each node pair, the prefixes of both sides are checked against each
other and against the occupied slots of the other side, with the same
tables as above. Then it descends only into the slots that **both** tables
occupy, one AND of the two slot bitsets. A slot that only one side occupies
can only overlap with a prefix of the other node, and that was just
checked. Where one side has a skip edge and the other doesn't, or both
jump to different depths, the shallower side follows the octets of the
jump until both are at the same depth again.

So the work depends on where the two tables overlap, not on their size.
Measured with the full Tier-1 tables against random tables of 1 to 65,536
real-world prefixes: an overlap is found in 5 to 12 ns for IPv4 and in 10
to 27 ns for IPv6, whatever the size of the second table. Random prefixes
overlap a full table already near the root, and the walk stops at the
first overlap.

The harder case is no overlap at all: then the walk has to follow every
path the two tables share. The full Tier-1 table, more than a million
IPv4 and IPv6 prefixes, against five unrouted prefixes such as
`192.0.2.0/24` and `2001:db8::/32` takes 47 ns: the walk follows only the
few paths of the small table, and nothing else of the large one.

## Aggregation

`Lite.AggregatePersist` returns the smallest set of prefixes that covers
exactly the same addresses: drop every prefix that is covered by another
one, and merge two sibling prefixes into their parent, again and again.
Another example, a `Lite` with seven prefixes, printed with `String()`:

```text
IPv4 (7 prefixes)
├─ 10.1.0.0/23
│  └─ 10.1.0.0/25
├─ 10.1.2.0/24
├─ 10.1.3.0/24
├─ 10.1.4.0/24
├─ 10.1.5.0/24
└─ 10.1.6.0/23
```

`10.1.0.0/25` hangs below `10.1.0.0/23`, it adds no address. The rest are
neighbors without gaps. After `AggregatePersist`:

```text
IPv4 (1 prefix)
└─ 10.1.0.0/21
```

Inside the node at depth 2 all of this is bitset work:

![Aggregation merges pairs of siblings](images/aggregate-pairs.svg)

- **covered prefixes and slots**: `PfxRoutesLookupTbl` and
  `FringeRoutesLookupTbl` of every stored prefix mark what it covers;
  `10.1.0.0/25` lies below `10.1.0.0/23` and is dropped;
- **sibling pairs**: two siblings are the indices *2k* and *2k+1*, their
  parent is *k*. The function `AlignedPairs` marks all even bits whose
  odd neighbor is set too, for the whole bitset in a few instructions.
  The fringes in slot 2 and 3 become the prefix 129, `10.1.2.0/23`; together
  with 128 that becomes 64, and so on up to 32, `10.1.0.0/21`.

The aggregation works bottom-up, node by node, and copies only the nodes it
changes. For the full Tier-1 table, more than a million prefixes, it
takes about 33 ms for a `Lite`.

`Table.AggregatePersist` applies the same two rules with values: a prefix
is dropped only if its nearest cover has an equal value, two siblings are
merged only if their values are equal, compared with the method
`Equal(T) bool` of `T` if it has one, otherwise with `==`. That needs a comparison per pair
and per prefix, not one bitset operation for all of them, and takes about
100 ms for the full table with `Table[*T]`.

Whether there is an `Equal` method is decided on the type `T`, not on each
value. `Table.Equal` compares the values in the same way:

- The signature must match exactly: an `Equal(any) bool`, for example, is
  not used, and the values are compared with `==`.
- For an interface type `T` it is always `==`, even if the interface itself
  asks for an `Equal` method. Two pointers to equal routes are then
  different values. Use the concrete type instead, e.g. `Table[*Route]`.
- Values that `==` cannot compare, a slice for example, also one in an
  interface, panic at the first comparison.

Afterwards every lookup gives a value equal to the one before, by the
`Equal` method of `T` if it has one: with routes compared only by their
next hop, a lookup may return the route of the covering prefix instead of
the removed one, with the same next hop but another metric. For this,
`Equal` must be symmetric and transitive: if a equals b, b equals a, and if
also b equals c, a equals c. An `Equal` with a tolerance, such as |a-b| <=
1, could chain 2, 1 and 0 and change a lookup from 2 to 0. And the rules
compare in both directions: a merge compares the first half with the
second, a removal compares a prefix with its cover. So an `Equal` like "is
a subset of" could merge {} and {y} into {}, then remove it below a cover
{x}, and change a lookup from {y} to {x}.

Unlike the `Lite` case, the result is not always the smallest table with
the same lookups: the rules don't pick a new value for a cover just to
save exceptions below it, a cover only changes when its two halves merge.
A `10.0.0.0/24` with A and its four /26 with B, B, B and A become three
prefixes, `10.0.0.0/24` with A, `10.0.0.0/25` and `10.0.0.128/26` with B.
Two would do: `10.0.0.0/24` with B and `10.0.0.192/26` with A. An optimal
algorithm for this exists, ORTC (Draves, King, Venkatachary and Zill,
1999, see the [references](The-Idea-Behind-BART.md#references)), but it
computes the whole table anew in three passes over a binary trie; for a
forwarding table with few next hops the simple rules already remove most
prefixes.

## Union and difference: no algorithm of their own

Two operations have no node-level algorithm of their own: both work prefix
by prefix of the other table, with the public methods and the queries of
this chapter. `Union` inserts its prefixes one by one. `Difference`
deletes, for each prefix `q` of the other table, what lies inside `q`
(`Subnets`), and replaces the prefixes covering `q` (`Supernets`) by the
siblings along the path down to `q`, the largest prefixes beside it:

```
10.0.0.0/8 minus 10.1.0.0/16 =
  10.0.0.0/16, 10.2.0.0/15, 10.4.0.0/14, 10.8.0.0/13,
  10.16.0.0/12, 10.32.0.0/11, 10.64.0.0/10, 10.128.0.0/9
```

With several covers, each one gives its value only to the siblings down to
the next longer cover. With `10.0.0.0/8` → A and `10.1.0.0/16` → B, minus
`10.1.2.0/24`, the siblings from `/9` to `/16` get A, those from `/17` to
`/24` get B. A sibling that is already in the table keeps its value.

So their cost grows with the other table and, for `Difference`, the
prefixes of the table inside it, not with the size of the table: the full
Tier-1 IPv4 table minus about a thousand prefixes takes 3.7 ms. Both could
merge two tries node by node, but they are rarely used and not
performance critical, so they stay simple. How to use them, and what
`Difference` promises for the values, is in
[14. Using BART](Using-BART.md#combining-tables).

## The price: sorted output

The bits of a prefix table yield the indices in ascending order, and the
ART index sorts by length first: all `/1` prefixes before all `/2`
prefixes. That is not the address order. `All` doesn't care, it yields the
prefixes in the order they are stored. But `AllSorted`, `Subnets` and
`Fprint` promise the canonical CIDR order, sorted by address:

![Sorted output merges prefixes and slots](images/sorted-merge.svg)

Two steps make that possible without sorting:

1. **rank instead of index.** `art.RankOfIdx` gives every index its
   position in the CIDR order of the stride, from a table built once.
   Setting the ranks in a bitset and reading them back yields the prefixes
   in address order.
2. **merge with the slots.** The occupied slots are already in octet order.
   Prefixes and slots are merged like two sorted lists: slots below the
   first octet of the next prefix come first, a slot with the same octet
   comes after the prefix, because everything below a slot is longer.

`Fprint` additionally has to find the parent of each prefix in the output
hierarchy, across nodes, and the hierarchy of chapter 8 shows that it often
differs from the structure of the trie. So the sorted functions cost more:
`AllSorted` over the full Tier-1 table takes about 24 ms for a `Lite` and
35 ms for a `Table[*T]`, `All` about 16 and 25 ms.

## All operations at a glance

| operation | what the node structure gives |
|---|---|
| Insert, Delete | no rebalancing, one path, a bit and a shifted item per node |
| Lookup, Contains | one bit of the covered octets per node; Lookup one AND and a leading-zero count at the end |
| LookupPrefix, Supernets | the same with the ART index of the prefix |
| Subnets, OverlapsPrefix | subtree and covered slots in one AND each |
| Overlaps | node pairs at the same position, descend only where both have a slot |
| Equal | compare bitsets first, then items pairwise; shared nodes are equal at once |
| AggregatePersist | `Lite`: covered prefixes and sibling pairs per node in bitset operations; `Table`: the same, with a value comparison per pair and prefix |
| Union, UnionPersist | nothing, it inserts one by one |
| Difference, DifferencePersist | prefix by prefix of the other table: `Subnets` and `Supernets` of each, siblings along the path |
| AllSorted, sorted Subnets, Fprint | the price: rank table and merging, about 1.5 times the cost of `All` |

---

Previous: [8. A Lookup, Step by Step](A-Lookup-Step-by-Step.md) ·
Next: [10. Persistence and Transactions](Persistence-and-Transactions.md)
