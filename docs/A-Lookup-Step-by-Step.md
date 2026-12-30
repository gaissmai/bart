# 8. A Lookup, Step by Step

> **In short:** this chapter puts the pieces together on one small table.
> `Lookup` walks down along the octets of the address once. Before it goes
> down from a node, it tests with one bit whether a prefix of this node
> covers the octet, and keeps the deepest such node as `best`. A fringe or
> a matching leaf ends the search at once. Where the walk ends, the
> prefixes of that node, or else those of `best`, give the longest match,
> with the bitset trick. `Contains` is the same walk, it stops at the first
> covering prefix.

## The example table

Seven prefixes, a small routing table with a value for each:

| prefix | value |
|---|---|
| `10.0.0.0/8` | core |
| `10.1.0.0/16` | site A |
| `10.1.2.0/23` | office |
| `10.1.7.0/24` | lab |
| `10.5.6.64/26` | dmz 1 |
| `10.5.6.128/26` | dmz 2 |
| `10.20.30.0/24` | branch |

`fmt.Println(tbl)` or `tbl.Fprint(os.Stdout)` shows the content as a
hierarchy: every prefix below its longest covering prefix, in CIDR order.
This is the view of the routing table, independent of how the trie is
built:

```text
IPv4 (7 prefixes)
└─ 10.0.0.0/8 → core
   ├─ 10.1.0.0/16 → site A
   │  ├─ 10.1.2.0/23 → office
   │  └─ 10.1.7.0/24 → lab
   ├─ 10.5.6.64/26 → dmz 1
   ├─ 10.5.6.128/26 → dmz 2
   └─ 10.20.30.0/24 → branch
```

And this is the trie that BART builds from these prefixes:

![The example trie of chapter 8](images/example-trie.svg)

The prefixes and the children of a node are both sparse arrays
([chapter 5](Popcount-Compression.md)): only the entries in use are stored,
packed without gaps. The numbers come from the bitsets: for a prefix it is
the index in the node, for a child the octet of its slot.

The picture follows BART's internal debug dump, which the tests use to
compare structures:

```text
IPv4  size 7  nodes 4  skips 1  leaves 1  fringes 1
● 0.0.0.0/0  depth 0
└─[10] node  10.0.0.0/8  depth 1
   │     10.0.0.0/8
   ├─[1] node  10.1.0.0/16  depth 2
   │  │     10.1.0.0/16
   │  │     10.1.2.0/23
   │  └─[7] fringe  10.1.7.0/24
   ├─[5] skip 6 ⇒ node  10.5.6.0/24  depth 3
   │        10.5.6.64/26
   │        10.5.6.128/26
   └─[20] leaf  10.20.30.0/24
```

How to read it:

- a line `[octet] node  base  depth d` is a slot and the node it leads to;
  the root is the line with `●`;
- the indented prefixes below a node line are the prefixes of its prefix
  table;
- `[7] fringe` and `[20] leaf` are slot contents with their prefix;
- `[5] skip 6 ⇒ node  10.5.6.0/24  depth 3` is a skip edge in slot 5: it
  jumps over the octet `6` to a node at depth 3.

Compare the two views: the hierarchy shows `10.5.6.64/26` directly below
`10.0.0.0/8`, because no prefix in between covers it. In the trie it is
two levels deeper, behind a jump, in a node of its own.

Everything from the previous chapters is in there:

- **prefix tables**: `10.0.0.0/8` is index 1, the `/0`, in the node at
  depth 1; `10.1.2.0/23` is index 129 in the node at depth 2 (chapter 3);
- a **fringe**: `10.1.7.0/24` ends exactly with octet 7 of the node at
  depth 2 (chapter 6);
- a **leaf**: `10.20.30.0/24` is the only prefix below `10.20`, it sits in
  slot 20 of the node at depth 1 (chapter 6);
- a **skip edge**: below `10.5` there are only the two `/26` prefixes, they
  share the octets `10.5.6`, so slot 5 jumps directly to a node at depth 3
  (chapter 7).

## One walk down

This is BART's `Lookup`, without the IPv4/IPv6 setup and with shorter
comments:

```go
var best *nodes.Node[T] // the deepest node with a covering prefix
var bestOctet uint8     // and the octet of its depth

d := 0
LOOP:
for {
	octet := octets[d]
	kid, found := n.Children.Get(octet) // bit test and popcount
	if !found {
		break // empty slot
	}
	switch kid := kid.(type) {
	case *nodes.Node[T]:
		if n.Prefixes.Covers(octet) { // one bit, see chapter 5
			best, bestOctet = n, octet
		}
		n, d = kid, d+1 // next octet
	case *nodes.Fringe[T]:
		return kid.Value, true // covers everything below the slot
	case *nodes.Leaf[T]:
		if kid.Covers(nodes.OctetsToU128(octets)) {
			return kid.Value, true
		}
		break LOOP // nothing else below a leaf
	case *nodes.Skip[T]:
		if !kid.Covers(nodes.OctetsToU128(octets)) {
			break LOOP // the skipped octets don't match
		}
		if n.Prefixes.Covers(octet) {
			best, bestOctet = n, octet
		}
		n, d = kid.Target(), kid.Depth() // jump
	}
}

// the walk ends in n: its prefixes are the deepest
if octet := octets[d]; n.Prefixes.Covers(octet) {
	top, _ := n.Prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octet)])
	return n.Prefixes.MustGet(top), true
}
if best == nil {
	return val, false
}
top, _ := best.Prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(bestOctet)])
return best.Prefixes.MustGet(top), true
```

Why is `best` enough? **The longest match is the deepest one.** A prefix
in a deeper node is always longer than any prefix in a node above it on
the same path. So the last node on the way down that has a covering
prefix holds the longest match, the nodes above it don't matter anymore.

On the way down a node only has to answer *whether* one of its prefixes
covers the octet, and `covered` of chapter 5 answers that with one bit.
*Which* one is the longest is asked once, at the end, with `AndTop` and
the bitset trick of chapter 4.

On the way down, the covered bit is tested only in nodes from which the
walk goes further down. The node where the walk ends is the deepest, so it
is tested first after the loop; a hit there is the answer. A fringe or a
matching leaf returns at once, without a test of the node that holds it: it
is the deepest possible match on this path, nothing exists below it.

## Six lookups

The figure goes through six lookups in the example trie, one step at a time.

<div class="bart-demo" data-demo="lookup" data-ips="10.1.7.9 10.20.30.40 10.20.31.1 10.1.3.5 10.5.6.200 10.5.6.100" markdown>

The figure needs JavaScript, it is in the
[guide on the web](https://gaissmai.github.io/bart/A-Lookup-Step-by-Step/#six-lookups).

</div>

Here are the same six lookups in words, in the same order. The text adds
what the figure does not show: the bits of the octets, and why a prefix
covers them or not.

### 10.1.7.9: a fringe

Root, slot 10 → node at depth 1, slot 1 → node at depth 2, slot 7: a
fringe. It covers every address below its slot, so `Lookup` returns
**lab**. On the way the node at depth 1 covered octet 1 and became
`best`, but the fringe is deeper; the node at depth 2 is not even asked.

### 10.20.30.40 and 10.20.31.1: a leaf

Root, slot 10 → node at depth 1, slot 20: a leaf with `10.20.30.0/24`.

- `10.20.30.40` lies in it: **branch**, done.
- `10.20.31.1` doesn't. Nothing else is below a leaf, the walk ends in
  the node at depth 1. Its covered bit for octet 20 is set, so the
  answer is there: the /7 of 20 is `0001010₂/7` with the index 138, and
  the ancestors of 138 contain the index 1, `10.0.0.0/8`, stored in this
  node: **core**.

### 10.1.3.5: an empty slot

Root → depth 1, which covers octet 1 and becomes `best` → depth 2, slot
3: empty, the walk ends. The node at depth 2 covers octet 3, so the answer
is in it, `best` is not needed: the octet is `3 = 00000011₂`, its /7 is
`0000001₂/7`, index 129. Its ancestors are 129, 64, 32, 16, 8, 4, 2 and 1. The node
stores 1 and 129, the AND gives both, the highest bit is **129**, that is
`10.1.2.0/23`: **office**. The `/16` with index 1 covers the address too,
but the `/23` is longer.

### 10.5.6.200: a skip edge, and best stays above

![Lookup walks down once and keeps best](images/lookup-best.svg)

Root → depth 1, slot 5: a skip edge with the base `10.5.6.0/24`. The
address starts with `10.5.6`, so the lookup jumps. Before it leaves the
node at depth 1, it asks its covered bit for octet 5: `10.0.0.0/8` covers
it, the node becomes `best`. Depth 2 is skipped.

Depth 3: slot 200 is empty, the walk ends here. The node stores 5 and 6,
`01₂/2` and `10₂/2`, the two `/26` prefixes; they cover the octets 64 to
127 and 128 to 191, and `200 = 11001000₂` starts with `11₂`. So the
covered bit for 200 is not set, the answer is not in this node.

So `AndTop` on `best`, the octet 5, index 130: its ancestors contain 1,
**core**.

### 10.5.6.100: inside the jump target

Like the previous lookup down to the node at depth 3, slot 100 is empty
too. But `100 = 01100100₂` lies in `01₂/2`, the covered bit is set, and
the answer is in this node: the /7 of 100 has the index 178, with the
ancestors 178, 89, 44, 22, 11, 5, 2, 1, and `AndTop` gives 5, `01₂/2`,
that is `10.5.6.64/26`: **dmz 1**.

## `Contains`: the first match will do

`Contains` only wants to know whether *any* prefix covers the address, not
which one is the longest. It is the same walk, but it returns at the first
node with a covering prefix instead of remembering it:

```go
if n.Prefixes.Covers(octets[d]) {
	return true
}
```

For `10.5.6.200` that is the node at depth 1: `10.0.0.0/8` covers octet 5,
`Contains` returns `true` without even looking at the skip edge. `Lookup`
has to go on from there, a deeper node could hold a longer prefix.

## What a lookup costs

An IPv4 lookup visits at most 4 nodes, an IPv6 lookup at most 16, fewer
with skip edges. Per node: a bit test, a popcount and a load to find the
slot, and one more bit test of `covered`. At the end, once, four ANDs and a
leading-zero count. `best` and its octet are two variables, **a lookup
allocates no memory at all**.

Earlier versions of BART walked down without looking at the prefixes,
pushed every node on a stack of 16 pointers, and walked back up until a
node had a covering prefix. The stack had to be cleared on every call, and
a lookup without a match walked all the way back. The first walk without a
stack had no covered bit yet: it tested every node on the way down with an
AND against `lpm.LookupTbl`. That was faster in the caches, but up to 37%
slower in throughput over a whole table, because there the prefixes of each
node on the way cost one more memory access (chapter 12 has the
measurements). With the covered bit, and asking only the nodes the walk
leaves, the walk with `best` is faster than the stack everywhere: a lookup
on the Tier-1 tables 6 to 42% in the caches, and at least as fast over the
whole table.

In real tables the paths are short. In the Tier-1 IPv4 table, 1,065,889 of
the 1,079,475 prefixes are held by a node two edges below the root, nearly
all of them /17 to /24 routes; on average a prefix is 1.99 edges away. In
the IPv6 table it is 4.41 edges, although the nodes that hold the prefixes
are 4.50 octets deep on average: the skip edges save the difference. (The
numbers come from the internal statistics of the trie, `Stats` in
`internal/nodes`.)

On the full Tier-1 tables that adds up to the numbers on the [home
page](index.md): about 15 ns for `Contains` and 18 ns for `Lookup` on IPv4,
28 ns and 38 ns on IPv6, in the warm case where the touched nodes stay in
the CPU caches.

---

Previous: [7. Path Compression](Path-Compression.md) ·
Next: [9. Beyond Lookups: What the Bitsets Give](Beyond-Lookups.md)
