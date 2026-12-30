# 2. From Tries to Multibit Tries

> **In short:** a trie stores prefixes as paths of bits. A lookup follows
> the bits of the address and remembers the last prefix it passed: that is
> the longest match. A binary trie needs up to 32 steps for IPv4 and 128 for
> IPv6. A multibit trie takes 8 bits per step instead, 4 steps for IPv4 and
> 16 for IPv6, but its nodes are big, and prefixes that don't end on an
> octet boundary don't fit its slots. BART keeps the 8-bit steps and solves
> both problems, chapters 3 to 7 show how.

## Addresses and prefixes as bits

For the data structure an address is just a string of bits, 32 for IPv4,
128 for IPv6:

```text
10.1.2.3     = 00001010 00000001 00000010 00000011
10.1.0.0/16  = 00001010 00000001
10.1.2.0/23  = 00001010 00000001 0000001
```

A prefix is the beginning of such a bit string, the rest doesn't matter. **An**
**address lies in a prefix if its bit string starts with the bits of the**
**prefix.**

## The binary trie

A **trie** (from re*trie*val, often pronounced "try") is a tree in which the
path from the root spells out a key. In a binary trie for IP prefixes, every
node decides on one bit: a 0 leads to the left child, a 1 to the right one.
A prefix of length L is the node at depth L, reached by following its L
bits. The nodes where a stored prefix ends are marked.

To keep the picture small, here is a trie for a toy address space of only
4 bits, with six prefixes A to F:

![A binary trie with a lookup path](images/binary-trie.svg)

A lookup walks down along the bits of the address and **remembers the last
marked node it passed**. When the path ends, either because the address has
no more bits or because there is no child for the next bit, the remembered
node is the longest match. There is no search and no comparison of
prefixes, only one step per bit.

Inserting a prefix creates the missing nodes along its path and marks the
last one; deleting unmarks it and removes nodes that are no longer needed.

### The problem: too many steps

The depth of a binary trie is the address length: up to 32 steps for IPv4,
up to 128 for IPv6. Each step loads a node from memory, and in a large table
the nodes don't fit into the CPU cache. A memory access that misses the
cache costs about as much as a hundred simple instructions. A hundred such
steps per lookup is far too slow.

The classic improvement is the **Patricia trie** (or radix tree), used for
decades in operating system kernels: a chain of nodes with only one child
each is replaced by a single edge that stores the skipped bits. That saves
nodes, but in the dense upper part of a real routing table there are few
such chains, and a lookup still decides on one bit at a time.

## The multibit trie

The other classic improvement is to decide on several bits per step. A
node then has 2<sup>k</sup> children for a **stride** of k bits. BART uses
a stride of 8 bits: every node decides on one octet of the address and has
256 children, called **slots**. The octet itself is the index of the slot,
so a step costs one array access:

![A multibit trie with stride 8](images/multibit-trie.svg)

An IPv4 lookup now takes at most 4 steps, an IPv6 lookup at most 16. The
address `10.1.2.3` reads the slots 10, 1, 2 and 3 of four nodes. A nice
side effect: an octet is exactly what you see in the dotted notation of IPv4
and in every pair of hex digits of IPv6, so the structure of the trie is
easy to read for humans.

The depth of a node in octets also tells which part of the address it
belongs to: a node at depth 2 handles the third octet, all addresses below
it share the first two octets, for example `10.1.0.0/16`. I call that
prefix the **base** of the node.

### Problem 1: prefixes that don't end on an octet boundary

`10.1.0.0/16` ends exactly after two octets: it is the slot 1 in the node
at depth 1. But about a third of the prefixes in a real table do not end at
an octet border. Where does `10.1.2.0/23` go? Its first 16 bits lead to the
node at depth 2, and the remaining 7 bits cover two of the 256 slots there:

![Prefix expansion in a multibit trie](images/prefix-expansion.svg)

The classic answer is **controlled prefix expansion**: store the prefix in
every slot it covers. A /23 needs 2 slots, a /20 16 slots, a /17 128 slots.
Every insert and delete has to update all of them, and when prefixes
overlap, every slot has to know which of them is the longest. Updates
become slow and complicated.

### Problem 2: memory

A node with 256 slots of 8-byte pointers needs 2 KiB. Most nodes in a real
table use only a handful of their slots: in the Tier-1 IPv6 table, more
than a third of all nodes have exactly two entries. Full arrays of 256
slots would waste almost all of their memory.

### Problem 3: nodes for single prefixes

A prefix like `10.1.2.0/32` in an otherwise empty region of the address
space needs a whole chain of nodes just to reach the slot where it ends,
each node with a single entry. In IPv6 this gets worse: a `/48` is 6 octets
deep, a host route `/128` is 16 octets deep.

## Where BART comes in

BART keeps the multibit trie with stride 8 and its 4 or 16 steps, and
solves these problems one by one:

| problem | BART's answer | chapter |
|---|---|---|
| prefixes inside a node, without expansion | the ART base index | [3](ART-Base-Index.md) |
| longest match inside a node, fast | one bitset AND | [4](The-Bitset-Trick.md) |
| 256 slots per node | popcount-compressed sparse arrays | [5](Popcount-Compression.md) |
| a node for a single prefix | leaves and fringes | [6](Leaves-and-Fringes.md) |
| chains of nodes along long paths | path compression | [7](Path-Compression.md) |

The result: a node of the Tier-1 IPv4 table holds 42 prefixes on average,
and the whole table of 1,079,475 prefixes needs only 25,657 nodes.

---

Previous: [1. Longest-Prefix Match](Longest-Prefix-Match.md) ·
Next: [3. ART: Prefixes as a Complete Binary Tree](ART-Base-Index.md)
