# The Idea Behind BART

> **In short:** BART is not a pile of tricks, it is one idea and its
> consequences. I read Knuth's complete binary tree of prefixes, the heart
> of ART, as a **set of bits**. The longest-prefix match inside a node then
> becomes an AND with a precomputed set, and the same bits give the
> positions in a compressed array. Cutting the tree at the stride border,
> to keep the code small enough to inline, produced the second idea:
> **fringes**, prefixes that need no node at all.

This chapter tells where BART comes from, what is new in it, and what it
shares with older designs. It assumes the ideas of
[3. ART](ART-Base-Index.md) to [6. Leaves and Fringes](Leaves-and-Fringes.md),
but it can also be read first, as a map of them.

## How it started

I am a network engineer, and I need fast longest-prefix matches. Years ago
I wrote my own IPAM in Perl, and for it the CPAN modules `Net::IPAM::IP`,
`Net::IPAM::Block` and `Net::IPAM::Tree`, which I published. When I moved
to Go, I looked for a fast LPM library. The ART implementation of Tailscale appealed to me
immediately: Knuth's numbering of the prefixes in a node is beautiful, and
a lookup is a few array accesses. But I also saw its problems: every node
is a full array, and every prefix is copied into all entries below it.
That costs a lot of memory, and an update has to rewrite whole subtrees.

The idea that started BART was a chain of four steps: **ART → bitset →
lookup tables and AND → the same bitset for popcount.** The rest came
during the development, as I will show below.

## The heart of ART: one function

ART is a multibit trie: it takes several bits of the address in one step,
the **stride**. Every prefix within a stride gets a number, its **base
index**. One function computes it, everything else follows from it:

```go
// baseIndex returns the number of the prefix key/len within a stride.
func baseIndex(key, len int) int {
	return 1<<len | key>>(stride-len)
}
```

The shift to the right leaves the `len` bits of the prefix, and `1<<len`
puts a 1 in front of them. Why the 1? `0₂`, `00₂` and `000₂` all have the
value 0, but they are three different prefixes. With the 1 in front they
are `10₂`, `100₂` and `1000₂`, three different numbers: the position of the
1 is the length.

An example with three prefixes. BART has a stride of 8, but here I take a
stride of 3, so that the numbers stay small and the tree fits in a drawing:

| | bits | call | index |
|---|---|---|---|
| <span class="in-blue">prefix A</span> | <span class="in-blue">`1₂`</span> | `baseIndex(100₂, 1)` | <span class="in-blue">`11₂` = 3</span> |
| <span class="in-green">prefix B</span> | <span class="in-green">`10₂`</span> | `baseIndex(100₂, 2)` | <span class="in-green">`110₂` = 6</span> |
| **key 5** | **`101₂`** | `baseIndex(101₂, 3)` | **`1101₂` = 13** |

The key of a lookup needs no rule of its own, it is the prefix with the
full length. And now the tree comes for free:

- **One bit more or less.** A prefix one bit longer has one bit more at
  the end of its index, `2i` or `2i+1`, one bit shorter it is `i>>1`. So
  the numbers form a complete binary tree, numbered like a heap, with the
  `/0` as root 1.
- **The covering prefixes** of index *i* are its ancestors,
  `i>>1, i>>2, …, 1`: for key 5 the indices 6, 3 and 1, so both B and A
  cover it.
- **A longer prefix has a larger index** than every prefix that covers it:
  B with 6 is the longest match, not A with 3.

With stride 8 the key is an octet of the address, the prefixes `/0` to
`/7` get the indices 1 to 255 and the octets 256 to 511.
In BART the function is `art.PfxToIdx`, for `/0` to `/7` only, as I will
show below. [Chapter 3](ART-Base-Index.md) derives all this step by step.

## What ART does with it: allotment

A node of the trie holds the prefixes of one stride. Classic ART stores it
as an array over all these indices and **allots** every prefix: its value
is copied into every position below it that has no longer prefix of its
own. A lookup then reads one entry, the one of the key, and has the longest
match at once.

The drawing shows the node with the prefixes A and B from above, on both
sides, and the lookup of key 5:

![ART with allotment and BART with bitsets, for one node](images/idea-art-bart.svg)

On the left, ART:

- The node is an array of 2³⁺¹ − 1 = 15 entries, with stride 8 it has
  2⁹ − 1 = 511.
- A is copied into the entries below it that have no longer prefix of
  their own, 7, 14 and 15; B into 12 and 13.
- The lookup of key 5 reads its fringe, entry 13, and finds B: one array
  access.

Fast, but the node is always the full array, and the copies make updates
expensive: inserting B overwrites three copies of A, deleting B must put
them back. Every insert or delete of a short prefix rewrites the range
below it, [chapter 3](ART-Base-Index.md#one-place-per-prefix) shows it step
by step.

## The idea: the tree as a set

On the right, BART: **the same tree, but read as a set of bits.** Bit *i*
says whether prefix *i* is stored. Nothing is copied, every prefix exists
exactly once.

The longest match is still easy to find, because the numbering encodes the
tree: the prefixes that cover an octet, the key of the lookup, are the
ancestors of its base index *i*: `i>>1, i>>2, …, 1`. That set depends only
on the key, not on what is stored, so it can be **precomputed**, as a
bitset in the lookup table `lpm.LookupTbl`. The covering prefixes that are
stored are then the intersection of two bitsets, **one AND**. And because a
longer prefix always has a larger index, the highest set bit of the result
is the longest match, **one leading-zero count**. No loop over the prefix
lengths, no branch per prefix. Chapter 4 shows this [bitset
trick](The-Bitset-Trick.md) in detail.

The same bitset gives the second half for free. The values are kept in a
dense array, only as many entries as there are prefixes. The position of
prefix *i* in that array is **the number of set bits below *i***, one
popcount. Chapter 5 shows this [popcount compression](Popcount-Compression.md).
A single structure, 256 bits, answers both questions: which prefix is the
longest match, and where its value is. In the drawing it holds 2³ − 1 = 7
prefixes, bit 0 stays unused, and the values take two entries instead of
fifteen.

An update is local again: set or clear one bit, insert or remove one value.

## The cut at the stride border

My first version kept ART's full tree of 511 positions. It worked, but the
bitset had 512 bits, eight machine words and a bit more, and I could not
get the lookup inlined by the Go compiler; chapter 12 explains why
[inlining](Performance-Engineering-in-Go.md) decides about the speed of a Go
lookup.

So I cut the tree between `/7` and `/8`. The prefixes `/0` to `/7`, 255
positions, form the prefix bitset. The 256 positions of length `/8`
coincide with the octets, so they are no prefixes of this node but its
**slots**, the second bitset. Both fit into exactly 256 bits, four 64-bit
words. With a fixed size of four words the loops over a bitset can be
**unrolled**: four independent instructions without a loop counter, which
the CPU runs side by side, and the bitset functions stay small enough for
the compiler to **inline** them into the walk down the trie. `Contains`
and `Lookup` call no other function on their way; they are too large to
be inlined themselves
([12. Performance Engineering in Go](Performance-Engineering-in-Go.md)).

The cut changes where a lookup starts. The key itself, 13 in the drawing,
has no bit in the prefix bitset any more, so the search begins one level
higher, at its parent, 13 >> 1 = 6. That is why the drawing takes
`LookupTbl[6]` for key 5. In BART `art.OctetToIdx` computes this index
directly from the octet, and the lookup table needs only 256 entries
instead of 512.

## Fringes fell out of the cut

The cut raised a question: where does a prefix of length `/8`, `/16`, `/24`
go, a prefix that ends exactly at the border of a node? In the node, it
has no place any more. It belongs to the slot of its last octet.

The obvious answer would be a child node that holds the prefix as its
`/0`. But a prefix at that position is **completely determined by the
slot**: the path to the node and the octet of the slot are its address
bits, and its length is the depth of the slot. So the slot can hold just
the value, without a node and without storing the prefix. That is a
**fringe**, see [6. Leaves and Fringes](Leaves-and-Fringes.md). In the
drawing above it is the dashed bottom row on the BART side: the row that
ART keeps in every node is gone from the prefix bitset.

The effect is large, because routing tables are full of such prefixes: in
the Tier-1 tables, **six of ten prefixes are fringes**, most of them the
`/24` routes of IPv4. Fringes save memory, no node and no stored prefix,
and they make lookups faster: one node less on the way down, and no prefix
comparison as for a leaf. Without fringes BART would not get to 19 to 29
bytes per prefix.

## How it hangs together

None of the pieces stands alone:

1. The tree as a **set** makes the longest match one AND and one
   leading-zero count, with precomputed ancestor sets. Whether there is a
   match at all, as for `Contains`, is the test of one bit: a node also
   remembers which octets its prefixes cover.
2. The same set gives the **positions** in a dense array by popcount.
3. The **cut at `/7`** makes both sets 256 bits, so the code can be
   **unrolled** and **inlined**.
4. The cut leaves the stride-border prefixes without a place, and they
   turn into **fringes**, which need no node at all.

The result: every prefix stored once, an update changes one entry, about
29 bytes per prefix with a pointer as payload, and lookups of 8 to 37 ns
in a full Internet table.

## What BART shares with older designs

BART builds on known ground, and some of it was found before:

- **Multibit tries with a fixed stride** are classic, see
  [2. From Tries to Multibit Tries](From-Tries-to-Multibit-Tries.md). Path
  compression goes back to PATRICIA, and leaves, a single prefix in place
  of a node, are the same idea.
- **Bitmaps whose set bits are counted** to find an entry in a compressed
  array were used by the Luleå algorithm (Degermark et al., 1997), and
  with the popcount instruction by Poptrie (Asai and Ohara, 2015).
- **Tree Bitmap** (Eatherton, Varghese and Dittia, 2004) comes closest.
  Its internal bitmap holds the prefixes of a node shorter than the
  stride, ordered by length and value, which is the same order as Knuth's
  numbering. Its external bitmap marks the children, and both are indexed
  by counting ones. Prefixes of stride length are pushed into the child
  node. I didn't know it when I designed BART: two different roads lead
  to the same layout of a node.
- **Direct pointing,** an array over the first bits of the address that
  skips the top levels with one access, is old: DIR-24-8 (Gupta, Lin and
  McKeown, 1998) uses 24 bits, DXR (Zec, Rizzo and Mikuc, 2012) 16 to 20,
  Poptrie 18. BART uses 16 bits, but only in frozen tables, see
  [11. Frozen Tables](Frozen-Tables.md).

What is new in BART, to my knowledge, and my own work:

- **Reading the bitmap as Knuth's complete binary tree.** Tree Bitmap uses
  the same order but no tree: it finds the longest match by dropping one
  bit after the other, in hardware with a priority encoder. With the tree,
  the ancestors of every octet can be precomputed, and the longest match
  inside a node is one AND and one leading-zero count.
- **Fringes.** Tree Bitmap and others create a child node for a prefix of
  stride length. BART stores only the value in the slot, without a node
  and without the prefix.
- **The design for today's CPUs:** a stride of 8, two bitsets of exactly
  256 bits, unrolled and inlined, see
  [12. Performance Engineering in Go](Performance-Engineering-in-Go.md).

| | ART | Tree Bitmap | BART |
|---|---|---|---|
| a prefix is stored | in all entries below it | once | once |
| order in a node | Knuth's tree | by length and value, the same order | Knuth's tree |
| compression | none | popcount | popcount |
| longest match in a node | one array access | bit by bit, or a priority encoder | one AND, one leading-zero count |
| prefix of stride length | an entry in the array | the zero-length prefix of a child node | a fringe: a value in the slot |
| an update changes | the subtree below the prefix | one node | one entry |

## References

- Yoichi Hariguchi: *ART: A Fast Free Multibit Trie Based Routing Table*,
  the description of Knuth's ART,
  [artlookup.pdf](https://cseweb.ucsd.edu/~varghese/TEACH/cs228/artlookup.pdf)
- Tailscale: the Go implementation of ART,
  [tailscale.com/net/art](https://pkg.go.dev/tailscale.com/net/art)
- M. Degermark, A. Brodnik, S. Carlsson, S. Pink: *Small Forwarding
  Tables for Fast Routing Lookups*, ACM SIGCOMM 1997,
  [doi:10.1145/263109.263133](https://doi.org/10.1145/263109.263133)
- P. Gupta, S. Lin, N. McKeown: *Routing Lookups in Hardware at Memory
  Access Speeds*, IEEE INFOCOM 1998, vol. 3, pp. 1240–1247, DIR-24-8,
  [doi:10.1109/INFCOM.1998.662938](https://doi.org/10.1109/INFCOM.1998.662938)
- B. Lampson, V. Srinivasan, G. Varghese: *IP Lookups Using Multiway and
  Multicolumn Search*, IEEE INFOCOM 1998, and IEEE/ACM Transactions on
  Networking 7(3), 1999, pp. 324–334, binary search on disjoint ranges,
  [ToN99.pdf](https://cseweb.ucsd.edu/~varghese/PAPERS/ToN99.pdf)
- R. P. Draves, C. King, S. Venkatachary, B. D. Zill: *Constructing
  Optimal IP Routing Tables*, IEEE INFOCOM 1999, vol. 1, pp. 88–97, ORTC,
  [MSR-TR-98-59](https://www.microsoft.com/en-us/research/wp-content/uploads/2016/02/tr-98-59.pdf)
- W. Eatherton, G. Varghese, Z. Dittia: *Tree Bitmap: Hardware/Software IP
  Lookups with Incremental Updates*, ACM SIGCOMM Computer Communication
  Review 34(2), 2004,
  [doi:10.1145/997150.997160](https://doi.org/10.1145/997150.997160)
- M. Zec, L. Rizzo, M. Mikuc: *DXR: Towards a Billion Routing Lookups per
  Second in Software*, ACM SIGCOMM Computer Communication Review 42(5),
  2012, [doi:10.1145/2378956.2378961](https://doi.org/10.1145/2378956.2378961)
- H. Asai, Y. Ohara: *Poptrie: A Compressed Trie with Population Count
  for Fast and Scalable Software IP Routing Table Lookup*, ACM SIGCOMM
  2015, [doi:10.1145/2829988.2787474](https://doi.org/10.1145/2829988.2787474)

---

Back to [Home](index.md)
