# 6. Leaves and Fringes

> **In short:** a slot with only one prefix below it needs no node. BART
> stores that prefix directly in the slot: as a **leaf**, the prefix with its
> value, or as a **fringe** when the prefix ends exactly with the slot's
> octet, then only the value, because the prefix follows from the position.
> This **leaf and fringe compression** is a first kind of path compression:
> the path ends early, in the slot. In the Tier-1 tables six of ten prefixes
> are fringes. A node is created only where a slot really needs more than
> one prefix below it.

## Nodes that only carry a prefix

Chapter 2 named the third problem of a multibit trie: a single prefix deep
below needs a whole chain of nodes, each with one entry, just to reach the
place where the prefix ends. In IPv6, where a `/48` is six octets deep and
a host route `/128` sixteen, these chains are everywhere.

The observation behind BART's fix: **if a slot has only one prefix below
it, there is nothing to decide below that slot.** A lookup that reaches the
slot only has to check that one prefix. So the slot can hold the prefix
itself instead of a node, and the path ends right there. I call this
**leaf and fringe compression**: the chain of single-entry nodes below the
slot is compressed into the slot itself.

## Leaves

A **leaf** is a prefix with its value, stored directly in a slot. A leaf is
stored **as far up as possible**: in the first slot on the path of the
prefix that is free.

A lookup that reaches a slot with a leaf compares the address with the
leaf's prefix: if the prefix contains the address, the leaf is the match.
Either way the lookup ends there, because there is nothing else below a
leaf.

A leaf stores its prefix as the address bits and the length, not as a
`netip.Prefix`: the lookup compares the leading bits with the octets of
the address it already holds, the way a jump of
[chapter 7](Path-Compression.md) does. That needs no function call and no
pointer in the leaf.

## Fringes

A special case is very common: a prefix that ends exactly with the octet of
its slot. In a node at depth *d* that is a prefix of length 8(*d*+1): a `/8`
in the root, a `/16` in a node at depth 1, a `/24` in a node at depth 2. I
call it a **fringe**: it lies on the fringe of the node, where the prefix
table ends and the slots begin.

A fringe needs even less than a leaf: **its prefix follows from its
position**, the base of the node plus the slot's octet. So a fringe stores
only the value. And a lookup that reaches a fringe doesn't even have to
compare: the fringe covers every address below its slot, it is always a
match.

Here are the three kinds of slot contents side by side, in a node at depth 1
with the base `10.0.0.0/8`:

![Fringe, leaf and node in the slots of a node](images/leaf-fringe.svg)

From here on, the pictures show a node as it is stored: only the occupied
slots, packed without gaps. The number in a slot is its octet; it comes from
the bitset of [chapter 5](Popcount-Compression.md), it is not the position in
the array.

- slot 1 holds a **fringe**: the prefix `10.1.0.0/16` ends exactly with
  octet 1, only its value is stored;
- slot 2 holds a **leaf** with the prefix `10.2.3.0/24`: it is the only
  prefix below slot 2, but it ends one octet deeper, so the prefix is
  stored with it;
- slot 3 leads to a **node** at depth 2: below `10.3` there is more than one
  prefix.

### One prefix, two possible homes

A stride-aligned prefix like `10.1.0.0/16` has two possible places: as a
fringe in slot 1 of the node at depth 1, or as the prefix `/0`, index 1, in
the prefix table of a node at depth 2 with the base `10.1.0.0/16`. BART's
rule: **it is a fringe as long as the slot is free.** When a second prefix
below `10.1` arrives and the slot needs a node, the fringe moves into that
node as index 1; when the node goes away again, it becomes a fringe again.

## What it costs

A slot holds a pointer, wrapped in an `any`, 16 bytes in the items of the
node (chapter 5). Behind it is an object with the content. As in the prefix
table, the value is of type `T`, the value type of the table: usually a
small type or a pointer to a larger route structure, 8 bytes.

| content | object behind the slot | with an 8-byte `T` |
|---|---|---|
| fringe | the value `T` only | 8 bytes |
| leaf | the prefix as address, length and IP version (18 bytes) and the value `T` | 32 bytes, with padding |
| node | the node and its items | 160 bytes plus items |

For `bart.Lite`, `T` is the empty struct `struct{}` of size zero. A fringe
is then a pointer to an object of size zero, and Go doesn't allocate
anything for it.

## The effect

How many prefixes end up where in the Tier-1 tables:

![Where the prefixes of the Tier-1 tables are stored](images/where-prefixes.svg)

| | IPv4 | IPv6 |
|---|---|---|
| prefixes | 1,079,475 | 263,049 |
| in prefix tables | 382,358 | 94,775 |
| as fringes | 695,861 | 153,367 |
| as leaves | 1,256 | 14,907 |
| nodes | 25,657 | 36,271 |

**Six of ten prefixes are fringes**, most of them the `/24` routes of the
IPv4 table: no node of their own, no stored prefix, just a value in a slot.
Compared to a leaf, every fringe saves the 24 bytes of its prefix and the
comparison in the lookup: for the 695,861 fringes of the IPv4 table that is
more than 16 MB.

## When a slot needs a node

What happens when a second prefix arrives for a slot that holds a leaf or a
fringe? The slot then has two prefixes below it and needs a node. But at
which depth?

A node directly below the slot is not always enough. Two IPv6 host routes
like `2001:db8::1/128` and `2001:db8::2/128` share 15 octets and differ
only in the last one. A node at the next depth would again hold just one
entry, the way down to the next node, and so would the next one: a chain
of nodes with a single entry each.

BART creates exactly one node, directly at the depth where the two
prefixes part, and jumps over the octets in between. Besides leaf and
fringe compression, this is another kind of **path compression**: the
classic idea of the Patricia trie from chapter 2, applied to whole octets
instead of single bits, and the subject of the next chapter.

---

Previous: [5. Popcount Compression](Popcount-Compression.md) ·
Next: [7. Path Compression](Path-Compression.md)
