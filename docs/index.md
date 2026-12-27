> **Applies to BART v0.32.1 and later.**

# How BART works

**BART** (Balanced Routing Tables) is a Go package for IP routing tables:
store millions of CIDR prefixes, and for any IP address find the most
specific prefix that contains it, in 10 to 40 nanoseconds.

The *balanced* in the name is not about balancing a tree. It is the
balance between speed and memory: BART does not chase the last nanosecond
that plain arrays in every node would give, at many times the memory.
It aims for very good speed with very little memory, about 19 to 29 bytes
per IPv4 prefix.

This guide explains what makes BART fast and small, and how it works inside.
It is written for three kinds of readers:

- **Network engineers** who know CIDR, routing tables and ACLs by heart, but
  have never needed to build the data structure behind them. No prior
  knowledge of tries is assumed, every idea comes with a picture.
- **Go developers** who want to know how the package works, or who are
  interested in what it takes to make Go code this fast. Chapter 12 is for
  you in particular.
- **Developers in other languages,** Rust, C, C++, Zig or any other, who
  would like to port BART. Nothing in the data structure is tied to Go:
  Part I describes it in detail, the layout of a node, the invariants and
  the algorithms, and Part II adds persistence, transactions and frozen
  tables. Chapter 12 is about Go, but most of it transfers: what the
  compiler must inline, bounds checks, popcount instructions, caches.
  Chapter 13 shows how to check that a port is right, with a brute-force
  model as reference, invariant checks and fuzzing. BART is MIT licensed,
  and a port is very welcome: open an issue and tell me about it.

The chapters build on each other, but each one starts with a short summary,
so you can jump in anywhere. For the idea in one page, where BART comes
from, what is new in it and what it shares with older designs, read
[The Idea Behind BART](The-Idea-Behind-BART.md).

## Contents

**Part I: The data structure**

1. [Longest-Prefix Match](Longest-Prefix-Match.md): the problem, and why the
   obvious solutions don't work
2. [From Tries to Multibit Tries](From-Tries-to-Multibit-Tries.md): the classic
   data structure and its trade-off
3. [ART: Prefixes as a Complete Binary Tree](ART-Base-Index.md): Knuth's idea
   for the prefixes inside one node
4. [The Bitset Trick](The-Bitset-Trick.md): a longest-prefix match inside a node
   with one AND and one leading-zero count
5. [Popcount Compression](Popcount-Compression.md): 256 slots for the memory of
   the few that are used
6. [Leaves and Fringes](Leaves-and-Fringes.md): no node for a single prefix
7. [Path Compression](Path-Compression.md): no chains of nodes for long common
   paths
8. [A Lookup, Step by Step](A-Lookup-Step-by-Step.md): everything together, on
   one example
9. [Beyond Lookups: What the Bitsets Give](Beyond-Lookups.md): prefix queries,
   comparing tables, aggregation, and the price for sorted output

**Part II: Beyond the data structure**

10. [Persistence and Transactions](Persistence-and-Transactions.md): lock-free
    readers, copy-on-write updates
11. [Frozen Tables](Frozen-Tables.md): an immutable copy, flat arrays and
    direct pointing, for faster lookups
12. [Performance Engineering in Go](Performance-Engineering-in-Go.md): inlining,
    branches, benchmarks, and experiments that did not pay
13. [Testing a Trie](Testing-a-Trie.md): how to know that it is right
14. [Using BART](Using-BART.md): `Table`, `Lite` or frozen, the payload,
    updates with concurrent readers, the rules

## BART in numbers

Measured with a full Internet routing table, a snapshot of
[bgp.tools](https://bgp.tools) called the Tier-1 table in this guide, on an
AMD EPYC 9275F (a virtual machine with 4 cores of it):

| | IPv4 | IPv6 |
|---|---|---|
| prefixes | 1,079,475 | 263,049 |
| `Contains`, address matched | 15.1 ns | 27.4 ns |
| `Contains`, address not matched | 7.7 ns | 25.6 ns |
| `Lookup`, address matched | 17.5 ns | 36.7 ns |
| `Lookup`, address not matched | 8.2 ns | 25.7 ns |
| memory per prefix, `Table[*T]` | about 29 bytes | about 49 bytes |
| memory per prefix, `Lite` | about 19 bytes | about 41 bytes |
| heap allocations per lookup | 0 | 0 |

`Table[*T]` is the usual case: a pointer to a route or an ACL entry,
shared by many prefixes. `Lite` stores no payload, only the prefixes: for
an ACL or a blocklist that only asks "is this address covered?". The
full IPv4 table then takes 20 MiB instead of 29 MiB. Other payloads need
more or less memory, see
[Choosing the payload](Using-BART.md#choosing-the-payload).

For large tables that rarely change there are frozen copies, faster and
smaller: an IPv4 address with a match takes about 12 ns with
`Frozen.Lookup` and 4 ns with `LiteFrozen.Contains`, the full IPv4 table
14 and 1.1 MiB, see [11. Frozen Tables](Frozen-Tables.md).

The lookup times are the warm case: 1,024 probe addresses that repeat in a
random order, the touched part of the table stays in the CPU caches. With
random addresses over the whole IPv4 table, `Lookup` takes about 40 ns; the table fits
into the L3 cache of the EPYC. See
[What the numbers mean](Performance-Engineering-in-Go.md#what-the-numbers-mean-caches).

## Credits

BART stands on the shoulders of giants:

* Donald E. Knuth, who invented the Allotment Routing Table (ART), [his CWEB sketch](https://github.com/hariguchi/art/blob/master/orig/iprt.w)
* Yoichi Hariguchi, who [deciphered it](https://github.com/hariguchi/art/blob/master/docs/art.pdf)
* the engineering team at Tailscale, whose ART implementation in Go was the starting point
* Daniel Lemire for his blog about fast bit manipulation.

The full Internet routing table of the measurements is a snapshot of
[bgp.tools](https://bgp.tools), used with their permission.

Claude, the AI assistant by [Anthropic](https://www.anthropic.com), helped
me with the wording of this guide, since I am not a native English speaker.
Almost all diagrams were drawn by Claude, in close consultation with me and
corrected by me.
