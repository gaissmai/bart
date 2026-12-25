# 4. The Bitset Trick

> **In short:** which stored prefixes of a node cover a given octet? The
> answer is the intersection of two sets: the prefixes stored in the node,
> and the ancestors of the octet in the tree of chapter 3. BART keeps both
> as bitsets of 256 bits, the ancestor sets precomputed in a table. The
> intersection is four AND instructions, and because a longer prefix
> always has a larger index, **the highest bit of the result is the
> longest match**. No loop over prefixes, no branch per prefix.

## The question inside a node

A lookup walks down the trie octet by octet. In every node on the way it
has to answer one question: **which stored prefixes of this node cover the
octet of the address?** For `Contains` it is enough to know whether there
is any; for `Lookup` it must be the longest one.

Take a node with four stored prefixes, the indices 2, 6, 18 and 26, and the
octet 170 of the address. In binary:

| index | prefix | binary | covers `170 = 10101010₂`? |
|---|---|---|---|
| 2 | `0/1` | `0₂/1` | no, 170 starts with `1` |
| 6 | `128/2` | `10₂/2` | yes |
| 18 | `32/4` | `0010₂/4` | no |
| 26 | `160/4` | `1010₂/4` | yes |

From chapter 3 you know:

- the octet 170 sits below the /7 prefix `1010101₂/7` with the index
  `128 + 170>>1 = 213`;
- the prefixes that cover it are 213 and its ancestors:
  213, 106, 53, 26, 13, 6, 3, 1.

![Stored prefixes and the ancestors of an octet](images/bitset-and.svg)

The covering prefixes are those in both sets: 6 and 26. Both are
beginnings of `10101010₂`. The longest of them is the one with the largest
index, **26**, that is `160/4 = 1010₂/4`.

## The classic way: walk up and test

Without further tricks, a lookup would walk up the ancestors and test each
one:

```go
for idx := art.OctetToIdx(octet); idx > 0; idx >>= 1 {
	if stored.Test(idx) {
		return idx // the first hit is the longest match
	}
}
```

Up to 8 tests per node, each with a branch that depends on the data. The CPU
can't predict these branches well, a mispredicted branch costs about 15 to
20 cycles. In a routing table lookup that runs millions of times per second
this adds up.

## The trick: precomputed ancestor sets

The ancestors of an index never change. So BART computes them once, for all
255 indices, and stores them as bitsets: `lpm.LookupTbl[idx]` is the set of
`idx` and all its ancestors, a 256-bit bitset. For 213 it contains the bits
1, 3, 6, 13, 26, 53, 106 and 213.

The stored prefixes of a node are a bitset of the same kind: bit *i* is set
if the prefix with the index *i* is stored. Then:

- **the covering prefixes are `stored AND LookupTbl[idx]`**,
- **the longest match is the highest bit of the result**, because an
  ancestor always has a smaller index than its descendants,
- `Contains` only needs to know whether the result is non-zero.

A 256-bit bitset is four 64-bit words. The intersection is four AND
instructions, the highest set bit is found with one LZCNT instruction (count
leading zeros) per word:

![The bitset intersection in four words](images/bitset-words.svg)

This is the code at the end of BART's `Lookup`, slightly shortened:

```go
// does a stored prefix in this node cover the octet, and which is the longest?
if n.Prefixes.Covers(octet) {
	top, _ := n.Prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octet)])
	return n.Prefixes.MustGet(top), true
}
```

`AndTop` is "AND, then the highest set bit", its sibling `Overlaps` is
"AND, then test for non-zero", the question whether *any* stored prefix
covers the octet. `Overlaps` has no loop and no branch, `AndTop` looks at
the four words from the top and stops at the first hit. Both are a handful
of instructions, and the Go compiler inlines them.

For that second question BART even keeps the answer ready, `Covers` in the
code above: each node has a bitset of the octets its prefixes cover, one
bit per octet ([chapter 5](Popcount-Compression.md#the-node)). `Overlaps`
is still the tool where no such bitset exists, for instance when two
tables are compared.

The table `lpm.LookupTbl` has 256 entries of 32 bytes, 8 KiB in total: it
fits easily into the CPU's L1 cache. It is generated once by a small program
and checked into the repository as Go source, with a comment for every
entry, so you can read it:

```go
/* idx:  13 */ {0x204a, 0x0, 0x0, 0x0}, // [1←3←6←13]
```

## The other direction

`LookupTbl` answers "which prefixes cover this one?", upwards in the tree.
Some operations need the opposite direction, downwards: "which prefixes and
octets does this prefix cover?" `Subnets` asks that, and so does
`Overlaps`, which compares two tables. BART has two more precomputed tables
for that, in the package `allot`:

- `PfxRoutesLookupTbl[idx]`: the index itself and all its descendants down
  to /7, the prefixes it covers;
- `FringeRoutesLookupTbl[idx]`: the octets it covers, e.g. 160 to 191 for
  `160/3`, all octets that start with `101₂`.

They are the same idea turned upside down. In fact the first one is
`LookupTbl` transposed, which BART's tests check.

## So far

A node can now hold any prefix that ends in its octet, each in one place,
and it answers the central question of a routing table, the longest match
for an octet, in a few instructions. What's missing is the memory: a full
prefix table would need a value for each of the 255 indices, and 256 slots
for the children. The next chapter shows how BART stores only what is
there.

---

Previous: [3. ART: Prefixes as a Complete Binary Tree](ART-Base-Index.md) ·
Next: [5. Popcount Compression](Popcount-Compression.md)
