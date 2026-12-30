# 3. ART: Prefixes as a Complete Binary Tree

> **In short:** the Allotment Routing Table (ART), invented by Donald E.
> Knuth and described by Yoichi Hariguchi, numbers all prefixes of a stride
> like the nodes of a complete binary tree. That works for any stride. With
> a stride of 8 bits, as in BART, a node handles one octet of the address.
> The prefixes of the relative lengths /0 to /7 get the **base indices** 1
> to 255. The prefixes that end exactly with the octet, relative /8, get
> the **fringe indices** 256 to 511, one per octet. So the strides end at
> /8, /16, /24. The numbers encode the tree: parent, children and ancestors
> are simple bit operations. ART keeps a node as an array of these 511
> prefixes and an array of 256 children; BART keeps the numbering, but puts
> the fringes into the slots. That is the foundation of everything that
> follows.

## The prefixes of one stride

In the last chapter, `10.1.2.0/23` didn't fit into the slots of a node: its
first 16 bits lead to the node at depth 2, and the remaining 7 bits cover
two slots there. Look at it from the node's point of view.

The node at depth 2 has the base `10.1.0.0/16`: all addresses below it
start with `10.1`. It decides on the third octet. A prefix that ends in this
octet has between 1 and 8 bits in it:

| prefix | bits in the third octet | relative length |
|---|---|---|
| `10.1.0.0/17` | `0` | /1 |
| `10.1.128.0/17` | `1` | /1 |
| `10.1.2.0/23` | `0000001` | /7 |
| `10.1.2.0/24` | `00000010`, all 8 | /8 |

`10.1.0.0/16` itself has no bit in the third octet: it ends with the second
octet, it is a /8 of the node at depth 1, on its fringe. **A stride ends
with its octet**: the node at depth *d* holds the prefixes of the lengths
8*d*+1 to 8*d*+8, here /17 to /24, the root /1 to /8. Only the root holds a
/0 in addition, the default route. That is the rule of ART; BART makes one
exception: if the slot of a fringe holds a node, the fringe is the /0 of
that node, see [An ART node](#an-art-node) below.

I write a prefix within its stride as `octet/length`, e.g. `2/7` for
`10.1.2.0/23`. In binary I write only the prefix bits and the length, with
a subscript 2: `2/7 = 0000001₂/7`, the 7 bits that matter. Numbers without
a subscript are decimal.

How many such prefixes are there? Two of length 1, four of length 2, and
so on up to 256 of length 8, one per octet: 2 + 4 + … + 256 = 510, with the
/0 of the root 511 = 2⁹ − 1, the indices 1 to 511 of the prefix array of an
ART node below.

## Knuth's numbering: the stride as an array

Ordered by length, the prefixes of a stride form a complete binary tree:
every prefix of length L has its two extensions of length L+1 as
children, from the /0 at the root down to the /8, the fringes, at the
bottom. It is the binary trie of chapter 2 with every possible prefix of
the stride inserted. Knuth's idea is the **numbering**: put a 1 in front of
the prefix bits and read them as a binary number, the **base index**.
These numbers are exactly the indices of a binary heap, the root is 1, the
children of *i* are *2i* and *2i+1*. So the tree becomes an array without
pointers, and its edges become arithmetic; the number of a prefix is its
way through the trie, as the formula below shows.

![The prefixes of a stride as a complete binary tree](images/stride-tree.svg)

Reading the picture:

- `0/0`, the whole octet, is index 1, the root.
- The two halves `0/1 = 0₂/1` and `128/1 = 1₂/1` are the indices 2 and 3.
- `160/3 = 101₂/3`. **Each bit is a step down: 0 goes left, 1 goes
  right.** `101₂` is right, left, right.
- The numbers on that way are **array indices**, as in a binary heap that
  stores a complete binary tree in an array: the left child of index *i* is
  *2i*, the right child *2i+1*. So the walk for `101₂` visits the indices
  1 → 2·1+1 = 3 → 2·3 = 6 → 2·6+1 = 13.
- The /7 prefixes have the indices 128 to 255.
- The /8 prefixes are the bottom row, the indices 256 to 511. Hariguchi
  calls them the **fringe indices**. They correspond one to one with the
  octets: the octet `o` has the fringe index `256 + o`.

### The formula

The index of a prefix `octet/len` can be computed directly, without
walking the tree:

```text
idx = 1<<len | octet>>(8-len)
```

<div class="bart-demo" data-demo="index" data-octet="160" data-len="3" markdown>

![The base index of 160/3 is 13](images/base-index.svg)

</div>

Why the formula gives the heap index: the walk starts at the root, index
1, and every prefix bit is one step down, `i → 2i + bit`, that is, shift
left by one and append the bit. For `101₂`:

```text
1  →  11₂ = 3  →  110₂ = 6  →  1101₂ = 13
```

So the index in binary **is the way through the heap**, read from left to
right: `1101₂` is 1 the root, then 1 right, 0 left, 1 right. The 1 of the
root moves up one place per step, after `len` steps it stands at bit
`len`, with the `len` prefix bits below it: exactly
`1<<len | octet>>(8-len)`. The position of the highest set bit is the
depth in the heap, which is the prefix length. In BART this is
`art.PfxToIdx`, and `art.IdxToPfx` is the inverse.

For `len = 8` the formula gives `256 + octet`, the fringe index: in
Hariguchi's paper `fringeIndex(a)` is just `baseIndex(a, 8)`. BART computes
the formula only up to /7, in a byte; the fringes are its slots, see below.

The example from above: `10.1.2.0/23` is `2/7` in the node at depth 2,
the octet `00000010₂` with the 7 prefix bits `0000001₂`: the shift `2>>1`
drops the last 0. So its index is `1<<7 | 2>>1` = 128 + 1 =
**129 = 10000001₂**: the 1 of the root at bit 7, depth 7, then the 7
prefix bits. As a way through the heap: `1` the root, `000000` six times
left, `1` once right.

<div class="bart-demo" data-demo="heap" data-octet="2" data-len="7" markdown>

![The index 129 as a way through the heap: root, six times left, once right](images/heap-way.svg)

</div>

### What the numbering gives for free

Because the numbers encode the tree, the relations between prefixes are
bit operations:

- **Parent** of *i*, the prefix with one bit less: `i >> 1`
- **Children** of *i*, the two prefixes with one bit more: `2i` and `2i+1`
- **Ancestors** of *i*, all shorter prefixes that cover it:
  `i>>1, i>>2, …, 1`
- **Length** of *i*: the position of its highest set bit
- **Ordering:** an ancestor always has a smaller index than its
  descendants. **A longer prefix always has a larger index than every
  prefix that covers it.**

The next chapter is based on the last property.

### The one idea behind ART

A prefix is its bits and its length: `0₂/1`, `00₂/2` and `000₂/3` all have
the value 0, but they are three different prefixes, each one inside the one
before. Knuth's mapping puts a 1 in front of the bits: `10₂` = 2, `100₂` = 4,
`1000₂` = 8, three different numbers. That number is at once the place of
the prefix in an array and its place in the tree. Everything else follows
from it: parent, children and ancestors are shifts, the fringe of an
address is `baseIndex(a, 8)`, a delete finds the next shorter prefix at
`X[i >> 1]`, and BART's bitsets of ancestors and the longest match as the
highest set bit are only possible because of it.

In hindsight it looks obvious, and to Knuth it surely was. It took me a
while to see it: that a tree of prefixes of different lengths, which looks
like it needs nodes and pointers, is a plain array once every prefix has
its number. That one step is ART.

### The octet of an address

An address doesn't end inside a node, it continues with a full octet: the
octet `o` leads to the fringe index `256 + o`. Its parent is
`(256+o) >> 1 = 128 + o>>1`, the /7 prefix that contains the octet. **So
the prefixes covering an octet are its fringe `256 + o`, the /7 prefix
`128 + o>>1` and the ancestors of that.** In BART, `art.OctetToIdx` gives
the /7, `128 + o>>1`; the fringe is the slot of the octet.

## Any stride, and why 8

Nothing in the numbering depends on 8. Knuth describes it for prefixes of
any length: put a 1 in front of the prefix bits and read the result as a
binary number. The empty prefix is 1, `0101011101` becomes
`10101011101₂`, and the prefixes of up to 32 bits are the numbers 1 to
2³³ − 1. For a stride of *s* bits a node has the base indices 1 to
2ˢ − 1 and the fringe indices 2ˢ to 2ˢ⁺¹ − 1. The drawings of a node with
stride 3 in this guide are exactly that, with *s* = 3.

Knuth's own sketch, a CWEB program `iprt.w` in Hariguchi's repository,
has three levels of 16, 8 and 8 bits for IPv4: a first table of 2¹⁷
entries for the prefixes up to /16, tables of 512 entries below it. The
name fringe is his, for the deepest entries of a table's tree. And it
starts with a wink: Knuth has no time to describe the ideas carefully, so
he will assume "that the reader is very SMART". He came up with ART while
reviewing Hariguchi's paper on SMART, the Smart Multi-Array Routing Table,
published at INET 2001, a patent-pending design.

Less than a year later, in April 2002, Hariguchi described ART in a second
paper, with Knuth's permission, as a routing table free for anyone to use.
That paper explains ART with strides of 8 bits; his library takes the
stride of every level as a parameter. Tailscale's implementation uses 8
bits on every level, and so does BART.

A stride of 8 has good reasons:

- **The prefixes:** the strides end at the octet boundaries, where
  prefixes are usually cut, at /8, /16, /24 and in IPv6 at /32, /48. The
  most common prefix of the Internet, the IPv4 /24, ends exactly with a
  stride.
- **The key is a byte:** the octets of the address, read without shifts
  across byte boundaries, the same for IPv4 and IPv6, with one node type
  for every level. And a human reads the trie in the dotted notation.
- **The size of a node:** 255 prefixes and 256 slots, two bitsets of 256
  bits, four 64-bit words each ([chapter 5](Popcount-Compression.md)). A
  stride of 16 would need bitsets of 65,536 bits per node, a smaller
  stride more levels and more steps per lookup.

## An ART node

An ART node for one stride has two arrays, as in Tailscale's
implementation of ART, which BART started from:

- the **prefixes**: 512 entries, the indices 1 to 511 of the tree above,
  index 0 unused. 1 to 255 are the prefixes /0 to /7, 256 to 511 the
  fringes, the /8 prefixes, one per octet; Tailscale calls them host
  routes.
- the **children**: 256 entries, one per octet, the node of the next
  stride below that octet, or none.

A prefix of length 8(*d*+1), a `/8` in the root, a `/16` at depth 1, a
`/24` at depth 2, is the fringe `256 + o` of its last octet `o` in the node
at depth *d*. The child below the same octet starts with the next stride,
the prefixes of one bit more. So no node below the root holds a /0: that
prefix is the fringe in the node above. Only the root uses index 1, for
the default route.

A lookup in a node reads the fringe of the octet, `prefixes[256 + o]`, the
longest match within the node (allotment, see below, makes this one read),
and goes on with `children[o]`, if there is one. The deepest match found
on the way is the answer.

BART keeps the prefix table at the indices 1 to 255 and has no fringe
row: a slot of BART holds a child node or a skip edge, or a fringe or a
leaf instead ([chapter 6](Leaves-and-Fringes.md) and
[chapter 7](Path-Compression.md)). The fringe has only its value in the
slot, its prefix follows from the position. When the slot needs a node,
the fringe goes into that node as index 1, its /0, and back into the slot
when the node goes away again.

## One place per prefix

With the base index every prefix of a node has exactly one place: a number
from 1 to 255, or a slot for a fringe. There is no prefix expansion:
`10.1.2.0/23` is stored once, as index 129, not in two slots. A /17 is one
index, not 128 slots.

Classic ART keeps the base index but gives up the one place. It allots
every prefix: its value is copied into every entry below it that has no
longer prefix of its own, down to the fringe indices. So a lookup reads
only one entry, the fringe of its octet. But updates become expensive. In
the example of [The Idea Behind
BART](The-Idea-Behind-BART.md#what-art-does-with-it-allotment), with stride
3, A at index 3 and B at index 6:

1. Insert A: A goes into its own entry and all six below it, 6, 7, 12,
   13, 14 and 15.
2. Insert B: B overwrites three of them, 6, 12 and 13.
3. Delete B: the delete must find the next shorter prefix that covers B,
   here A, and write it back into 6, 12 and 13. In ART that is the entry of
   the parent index, `X[6 >> 1]`.

![ART with allotment: A copied below it, B overwrites three copies](images/art-allot.svg)

The shorter the prefix, the larger the range: with stride 8, a /1 has 254
entries below it, the fringes included, a /0 all 510.

With one place per prefix, BART touches no other prefix. An insert sets
one bit and inserts the value into the slice of values, a delete clears
the bit and removes the value; the values behind it shift by one place
([chapter 5](Popcount-Compression.md#inserting-and-deleting)). That costs
time proportional to the number of prefixes stored in the node, not to
the range below the prefix, and a delete needs no search for the next
shorter prefix.

The value of a prefix /0 to /7 is stored only once, in the slice of values.
In addition, each node keeps a bitset of the octets its prefixes cover, one
bit per octet, so that a lookup can ask with one bit whether the node holds
a match ([chapter 5](Popcount-Compression.md#the-node)). An insert ORs the
precomputed octets of its prefix into it, a delete computes it again from
the remaining prefixes, one OR each. No value is copied and no next shorter
prefix is searched: which prefix is the longest match, and its value, stays
in the one place of each prefix.

A node therefore has two parts:

- the **prefix table**: which of the 255 possible prefixes are stored, and
  their values;
- the **slots**: the entries for the children, one per octet; each holds
  a child node, a skip edge, a leaf or a fringe, or nothing.

Both are just sets of small numbers, 1 to 255 and 0 to 255. Chapter 5 shows
how BART stores them compactly. But first the central question of a routing
table: which stored prefix of a node is the longest one that covers a given
octet?

## Source

- D. E. Knuth: *IP route lookup*, the CWEB sketch of ART,
  [orig/iprt.w](https://github.com/hariguchi/art/tree/master/orig).
- Y. Hariguchi: *ART – Allotment Routing Table – A Fast Free Multibit Trie
  Based Routing Table*, 2002,
  [art.pdf](https://github.com/hariguchi/art/blob/master/docs/art.pdf). The
  acknowledgement there says that Knuth invented ART while reviewing
  Hariguchi's paper on SMART.

---

Previous: [2. From Tries to Multibit Tries](From-Tries-to-Multibit-Tries.md) ·
Next: [4. The Bitset Trick](The-Bitset-Trick.md)
