# 5. Popcount Compression

> **In short:** a node has room for 255 prefixes and 256 slots, but uses
> only a few of them. BART stores each part as a **sparse array**: a bitset
> of 256 bits that says which positions are occupied, and a packed slice
> with only the occupied items. The position of an item in the slice is the
> number of set bits below its index, its **rank**, computed with the CPU's
> popcount instruction. A node needs 160 bytes plus its items, instead of
> several kilobytes.

## Most of a node is empty

From chapter 3 you know the two parts of a node: the prefix table with room
for 255 prefixes, and 256 slots. Stored uncompressed, as plain arrays like
in the classic ART, the slots alone would need 256 × 8 bytes = 2 KiB per
node, and the prefix table as much again for 8-byte values: 4 KiB per node.

Many real nodes are almost empty. In the Tier-1 IPv6 table, more than a third
of all nodes have exactly two entries, and about two thirds have at most
four.
Plain arrays would waste almost all of their memory on empty positions.

## Sparse arrays

Instead, BART stores each part of a node as a **sparse array** of 256
positions:

- a **bitset** of 256 bits, bit *i* set if position *i* is occupied;
- a **slice** with the items of the occupied positions only, packed, in
  ascending order of their index. An item is the **payload** of its index:
  in the prefix table a value of type `T`, e.g. a next hop; in the slots a
  child node, or one of the space savers of the next chapters.

![A popcount-compressed sparse array](images/sparse-array.svg)

The bitset is exactly the set that chapter 4 needed: for the prefix table,
the bits are the stored prefixes, ready for the AND with `LookupTbl`. The
slice holds the values that belong to them.

### Finding an item: the rank

Where in the slice is the item of index *i*? Because the items are packed in
index order, **its position is the number of occupied positions below *i***,
the number of set bits below bit *i*. This number is called the **rank** of
*i*.

In the example above, only bit 3 is set below 10, so the rank of 10 is 1,
and its payload is `items[1]`, B.

Counting set bits is what the CPU instruction **POPCNT** (population count)
does: it counts the ones in a 64-bit word in a single instruction. The rank
of *i* is the popcount of all bits below *i*: the full words below the word
of *i*, plus the lower part of its own word.

### The rank cache

For an index in the last word that would be up to four popcounts. BART
keeps a tiny **rank cache** next to the bitset: `cum[w]` is the number of
set bits in all words below word *w*. Then every rank needs only one
popcount:

![The rank of an index with the rank cache](images/rank-cache.svg)

The code, from the package `sparse`:

```go
func (a *Array256[T]) rank0(i uint8) int {
	wi := i >> 6                     // the word of i
	mask := uint64(1)<<(i&63) - 1    // the bits below i in that word
	return int(a.cum[wi]) + bits.OnesCount64(a.BitSet256[wi]&mask)
}
```

The cache needs 4 bytes, one counter per word; no counter can exceed 192,
three full words. Insert and delete update it: setting bit *i* adds one to
the counters of all words above the word of *i*.

### Inserting and deleting

Inserting an item at index *i* sets bit *i* and inserts the item into the
slice at position rank(*i*), shifting the items behind it by one. Deleting
does the opposite. The shift costs time proportional to the number of
items, but a node has at most 256 of them, usually far fewer, and copying a
few dozen bytes is fast.

## The node

A BART node is two sparse arrays, and the prefix table carries one more
bitset:

```go
type Node[T any] struct {
	Prefixes Prefixes[T]          // the prefix table, indexed by ART index
	Children sparse.Array256[any] // the slots, indexed by octet
}

type Prefixes[T any] struct {
	sparse.Array256[T]
	covered bitset.BitSet256 // the octets a stored prefix covers
}
```

![Memory layout of a BART node](images/node-layout.svg)

Each sparse array is 64 bytes: 32 bytes for the bitset, 24 for the slice
header, 4 for the rank cache, 4 bytes padding. `covered` has one bit per
octet of the stride, set if a prefix of this node covers that octet. It
follows from the prefixes, insert and delete keep it up to date, and it
lets a lookup ask with a single bit whether this node holds a match on
its way ([chapter 8](A-Lookup-Step-by-Step.md)). **A node is 160 bytes**,
whatever its content. The items live in their own slices on the heap, only
those that are there. A slice may have some spare capacity, because `append`
grows it by more than one item and a delete does not shrink it.

The size of the items is known:

- **prefix items** are of type `T`, the value type of the table. In a
  routing table that is typically a pointer to a larger route structure,
  **8 bytes**.
- **slot items** are of type `any`, because a slot can hold different kinds
  of content: a child node, or one of the space savers of the next two
  chapters. An `any` is an interface, a type word and a pointer,
  **16 bytes**.

## What popcount compression gives

An uncompressed ART node needs 4 KiB, however few entries it has. A
popcount-compressed BART node needs 160 bytes plus 8 bytes per prefix and 16
bytes per occupied slot: with 3 prefixes and 2 slots that is
160 + 3 × 8 + 2 × 16 = **216 bytes**, about a nineteenth. On both sides that
is the node alone, without spare capacity and without the objects its slots
point to; [chapter 6](Leaves-and-Fringes.md) counts those.

Real nodes are mostly far from full. The nodes of the Tier-1 tables below
the root, counted by their entries, prefixes plus occupied slots:

| entries | IPv4 nodes | IPv6 nodes |
|---|---:|---:|
| 2 | 2,310 | 12,152 |
| 3 to 8 | 6,231 | 17,315 |
| 9 to 64 | 10,837 | 6,208 |
| 65 to 256 | 6,233 | 579 |
| more than 256 | 45 | 16 |

The fullest node has 416 entries in IPv4 and 400 in IPv6, of 511
possible. Uncompressed, the 25,657 nodes of the IPv4 table alone would
take 100 MiB; BART needs 29 MiB for the whole table, with a pointer as
payload for every prefix.

A lookup in a node is still a handful of instructions: one bit test whether
the slot is occupied, one popcount for its position, one load.

**This is the balance in BART's name.** The uncompressed ART node finds a
slot with a single array access, as fast as it gets, but pays with 4 KiB
per node. BART pays one popcount per step and needs, values included, less
than a third of that memory for the full IPv4 table and less than a tenth
for the IPv6 table. It gives up the last bit of speed for a large gain in
memory, and with millions of prefixes, memory that fits into the caches
also makes the lookups fast again.

But some nodes would still be wasteful: a node with a single entry, just to
carry one prefix further down. The next chapter removes them.

---

Previous: [4. The Bitset Trick](The-Bitset-Trick.md) ·
Next: [6. Leaves and Fringes](Leaves-and-Fringes.md)
