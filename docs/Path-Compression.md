# 7. Path Compression

> **In short:** where all prefixes below a slot share several octets, BART
> doesn't build a chain of nodes with one entry each. The slot holds a
> **skip edge** instead: a jump to a node several levels deeper, with the
> skipped octets stored on the edge. A lookup checks them in one comparison
> and jumps. Insert **splits** an edge where a new prefix leaves the common
> path, delete **merges** a node with a single entry away. The result:
> every node except the root has at least two entries, there are never more
> nodes than prefixes, and the structure depends only on the prefixes, not
> on the order of the updates.

## Chains of single-entry nodes

At the end of the last chapter, two IPv6 host routes needed a node:
`2001:db8::1/128` and `2001:db8::2/128`. They share their first 15 octets
and part only in the last one. A trie that adds one level per octet builds
a chain: 15 nodes, each with a single entry, the way to the next one.

![A chain of nodes and the same prefixes with a skip edge](images/chain-vs-skip.svg)

On the right, the same two prefixes with path compression: the root slot
`0x20` holds a skip edge to a node at depth 15, and that node holds both
host routes as fringes in its slots `0x01` and `0x02`. Two nodes and one
skip instead of sixteen nodes.

This is the classic idea of the Patricia trie from chapter 2, applied to
whole octets instead of single bits.

## Skip edges

A **skip edge** is a slot content like a leaf or a fringe. It points to a
node, but not to a node directly below: to a node at a depth more than one
level deeper. It stores two things:

- the **depth** of its target node;
- the **base** of its target, the octets that every address below the jump
  shares, e.g. `2001:db8::/120` for the node at depth 15.

Plain edges, a slot that points to a node at the next depth, don't need
any of that: the base of a node follows from the path from the root. Only
jumps pay for depth and base, a small object of 32 bytes. The node itself
stays the same 160-byte node.

Base and depth are **absolute**: they don't depend on where the skip
hangs. The same skip object is valid in every slot along its path. That
will make splits and merges cheap.

### A lookup through a skip edge

A lookup that reaches a skip edge doesn't know the skipped octets of the
address yet, it only followed the octets up to the slot. So it checks
them: **do the leading octets of the address match the base of the skip?**

- If yes, the lookup continues at the target node, at its depth.
- If no, the address is not below the jump. And nothing else is in this
  slot, so the search in this direction is over.

The check compares the first *depth* × 8 bits of the address with the base,
both held as two 64-bit words: an XOR, a mask, a test for zero. The code in
BART's `Contains`:

```go
case *nodes.Skip[T]:
	// the skipped octets must match, otherwise nothing below the
	// jump covers the address, and nothing else is in this slot
	if !kid.Covers(nodes.OctetsToU128(octets)) {
		return false
	}
	n, d = kid.Target(), kid.Depth()
```

A jump over 14 octets costs one comparison, not 14 steps.

### Why a skip object, and not a base in the node?

The obvious alternative is the classic one: give every node a field for
its base, and let a node simply hang deeper than its parent's slot
suggests. BART stores the jump in a separate small object in the slot
instead, for three reasons:

- **Only jumps pay.** A base needs the address and its length, 24 bytes
  with alignment. Every node would grow from 160 to 184 bytes, which Go
  allocates in its 192-byte size class: 20% more per node. For the Tier-1
  tables, with a pointer as payload, that adds up to 3% more memory per
  prefix for IPv4, where the fringes dominate, and 8% for IPv6. But the
  IPv4 table has one skip for 25,657 nodes, the IPv6 table 2,189 skips for
  36,271 nodes. A skip object costs 32 bytes, and only where a jump is.
- **No extra test on the common path.** A lookup already looks at the type
  of each slot content: node, leaf or fringe. A skip is just one more case
  of the same type switch, and plain edges run exactly the code they would
  run without path compression. With a base in the node, every step would
  have to check whether the next node is deeper than expected, also in the
  dense parts of the table where there are no jumps at all.
- **A jump that doesn't match never loads its target.** The skipped octets
  are checked at the small skip object. If they don't match, the lookup is
  over without touching the target node. With the base in the node, the
  lookup would first have to load the node, possibly a cache miss, only to
  find out that the address doesn't belong there.

## Insert: splitting

When a new prefix collides with the content of a slot, the slot needs a
node. Path compression decides where: **at the first depth where the paths
of the two part, or where one of the prefixes ends**. No nodes in between.

**Splitting a leaf** is the example from above. The root slot `0x20` holds
the leaf `2001:db8::1/128`, then `2001:db8::2/128` arrives. Both share 15
octets and end in the same stride, so the new node is created at depth 15.
A skip edge with the base `2001:db8::/120` leads from the root slot to it,
and both host routes become fringes there, because a `/128` ends exactly
with the octet of a slot at depth 15.

**Splitting a skip edge** happens when a new prefix leaves the common path
of a jump somewhere in the middle:

![Splitting a skip edge on insert](images/split-jump.svg)

The skip from the node at depth 2 jumps to depth 8, the base is
`2001:db8:1::/64`. The new prefix `2001:db8:9::/64` shares only 5 octets
with it. So a new node is created at depth 5, where the two paths part:

- a new, shorter skip edge leads from the old slot to the new node;
- the new node holds the **old skip edge, unchanged**, in its slot `0x01`,
  because base and depth of a skip are absolute;
- and the new prefix as a leaf in its slot `0x09`.

If the new node lands directly above the old target, the old skip is no
longer a real jump and is replaced by a plain edge.

## Delete: merging

Delete runs the other way. When a node is left with only one entry, it has
nothing to decide anymore, and it is **replaced in its parent's slot by its
last entry**:

| last entry of the node | replaces the node in the parent slot |
|---|---|
| a skip edge | the same skip edge, moved up |
| a leaf | the same leaf, moved up |
| a plain edge to a node | a new skip edge to that node, now a real jump |
| a fringe | a new leaf: it ends at least one octet deeper than the parent's slots, more behind a jump |
| a prefix of its table | a new leaf, or a fringe if it fits the parent slot |

Because skips and leaves store absolute bases and prefixes, most merges
just move a pointer one level up. The reverse of the host route example:
delete `2001:db8::2/128`, the node at depth 15 is left with the fringe
`2001:db8::1/128`, so the node and its skip disappear, and the root slot
holds the leaf `2001:db8::1/128` again.

## A trie grows and shrinks

Six inserts into an empty table, each one a different case:

| insert | what happens |
|---|---|
| `10.1.7.9/32` | the first prefix makes the root, with a leaf |
| `10.1.7.10/32` | the leaf is split: a skip edge and a node with two fringes |
| `10.5.4.0/22` | the skip edge is split, the old one moves down unchanged |
| `10.0.0.0/8` | ends where a node begins: a prefix in its table |
| `10.1.3.0/24` | a node directly above the target: the skip edge is gone |
| `10.5.6.0/24` | the leaf `10.5.4.0/22` is split and becomes a prefix of the new node |

<div class="bart-demo" data-demo="insert" markdown>

In a figure you can insert these prefixes one by one, and delete them again.
It needs JavaScript and is in the
[guide on the web](https://gaissmai.github.io/bart/Path-Compression/#a-trie-grows-and-shrinks).

</div>

Deleting the prefixes in reverse order goes back through the same tries, one
by one. And any other order of the six inserts ends with the same trie.

## Invariants

Splits and merges keep four invariants. The code relies on them, and the
tests check them again and again during long random sequences of updates:

1. **Every node except the root has at least two entries.** An entry is a
   prefix of its table or an occupied slot.
2. **A skip edge is only used for a real jump**, more than one level, and
   its base lies on the path of its slot.
3. **A leaf is never a fringe candidate** in its slot and never belongs into
   the prefix table of its node.
4. **The structure is canonical:** it depends only on the set of prefixes,
   not on the order of inserts and deletes.

The first invariant bounds the number of nodes, whatever the prefixes look
like. Count the entries of all nodes together: every prefix is an entry
somewhere, in a prefix table or as a leaf or fringe in a slot, and every
node except the root is an entry in exactly one slot of its parent. So
there are N + (nodes − 1) entries for N prefixes. Every node except the
root has at least two of them, and the root of a non-empty table at least
one:

```text
2 × (nodes − 1) + 1  ≤  N + (nodes − 1)
              nodes  ≤  N
```

**There are never more nodes than prefixes.** In practice there are far
fewer: 25,657 nodes for the 1,079,475 prefixes of the Tier-1 IPv4 table,
36,271 for the 263,049 prefixes of the IPv6 table.

A bound of 2N, as often given for trees, counts every stored element as a
node. In BART, leaves and fringes are entries in a slot, not nodes, which
halves the bound.

The fourth invariant has a pleasant consequence: two tables with the same
prefixes have the same shape. Comparing them for equality is a structural
walk, and the tests can check that a table after thousands of random
updates has exactly the structure of a table freshly built from its
prefixes.

## The effect

In the Tier-1 IPv4 table there is almost nothing to compress: the dense
upper part of the address space leaves few common paths, the table has a
single skip. The IPv6 table has 2,189 skips, which jump over 2,313 octets
in total: 2,313 nodes that a trie without path compression would need,
about 6 % more than the 36,271 nodes it has.

The effect shows most where long paths are shared. A good example are
IPv4-mapped IPv6 addresses, `::ffff:a.b.c.d`, as they appear in dual-stack
software:

![IPv4-mapped IPv6 prefixes behind one skip edge](images/mapped-4in6.svg)

All of them share their first 12 octets. With path compression they hang
behind a single skip edge, and below it the trie looks exactly like the
IPv4 trie. The Tier-1 IPv4 table, mapped into IPv6, needs the same 29
bytes per prefix as the IPv4 table itself, with `Table[*T]` (19 with
`Lite`).

---

Previous: [6. Leaves and Fringes](Leaves-and-Fringes.md) ·
Next: [8. A Lookup, Step by Step](A-Lookup-Step-by-Step.md)
