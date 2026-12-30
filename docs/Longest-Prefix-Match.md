# 1. Longest-Prefix Match

> **In short:** a routing table or an ACL holds many CIDR prefixes, and they
> nest. For an address the most specific matching prefix wins. Hash maps
> can't answer that directly, a linear scan is far too slow for a million
> prefixes. This chapter states the problem precisely and shows why it needs
> a data structure of its own.

## Prefixes nest

A CIDR prefix like `10.1.0.0/16` stands for all addresses whose first 16
bits are those of `10.1.0.0`: the range `10.1.0.0` to `10.1.255.255`. A
shorter prefix covers a larger range, a longer prefix a smaller one, and two
prefixes are either disjoint or one lies completely inside the other. They
never overlap partially.

So a table with many prefixes contains prefixes that are nested several
levels deep. Take this small routing table:

| prefix | next hop |
|---|---|
| `0.0.0.0/0` | upstream |
| `10.0.0.0/8` | core |
| `10.1.0.0/16` | site A |
| `10.2.0.0/16` | site B |
| `10.1.2.0/24` | LAN |

The address `10.1.2.3` lies in four of these prefixes at once:

![Nested prefixes containing the address 10.1.2.3](images/lpm-nested.svg)

The rule that every router applies: **the most specific prefix wins**, that
is the longest one. `10.1.2.3` goes to the LAN, `10.1.9.9` to site A,
`10.3.0.1` to the core, `8.8.8.8` upstream. This is the
**longest-prefix match** (LPM).

BART answers two variants of this question:

- `Lookup(ip)`: the value stored with the longest matching prefix, e.g. the
  next hop. That is the question of a routing table.
- `Contains(ip)`: is the address covered by any prefix at all? That is the
  question of an ACL or a blocklist. It is easier: the first match found is
  enough, it need not be the longest.

Both come with prefix variants: `LookupPrefix(pfx)` finds the longest stored
prefix that covers all of `pfx`, and there are iterators over all
**supernets** (the covering prefixes) and all **subnets** (the covered ones)
of a prefix.

## Why the obvious solutions don't work

**A linear scan** checks every prefix and remembers the longest match. That
is correct and simple, BART's tests use it as their reference (chapter 13).
But a full Internet routing table has about 1.08 million IPv4 and 263,000
IPv6 prefixes. A million comparisons per packet is out of the question.

**A hash map** finds an exact key in constant time. But the key you are
looking for is not the address, it is a prefix of unknown length. One way
out: try every length. Mask the address to /32, /31, /30 and so on, and look
up each candidate in the map. The first hit is the longest match:

![The candidates for a longest-prefix match of 10.1.2.3](images/lpm-candidates.svg)

This works, and BART's tests use exactly this trick for their fast
reference. But it costs up to 33 map lookups per IPv4 address and up to 129
per IPv6 address. Each one hashes a 16- or 32-byte key and touches a random
place in memory. That is hundreds of nanoseconds up to a microsecond per
address, and the map
itself needs much more memory than the prefixes.

**Sorting** helps for many range problems: sort the ranges, then binary
search. Nested ranges have no single order that finds the innermost one in
one search. But they can be cut beforehand into disjoint ranges, each with
the value of the innermost prefix that covers it, as Lampson, Srinivasan
and Varghese did in 1998. Then one binary search finds the longest match,
in little memory, and some libraries do just that. The price is the
updates: inserting or deleting a short prefix can change the values of many
ranges, so the table is rebuilt instead. And with a million ranges a lookup
needs about 20 dependent steps, fast in the caches, much slower outside of
them.

## What is needed

A data structure for routing tables and ACLs should

- answer `Lookup` and `Contains` in **nanoseconds**, about as fast as a few
  memory accesses, for IPv4 and IPv6;
- need **little memory**, a few dozen bytes per prefix, also for tables with
  millions of entries;
- support **fast updates**, a BGP feed changes thousands of routes per
  second;
- let **many readers** look up addresses while a writer changes the table,
  without locks on the read path.

The classic answer to the first point is a **trie**, the subject of the next
chapter. The other points are where BART goes beyond the classic designs.

---

Next: [2. From Tries to Multibit Tries](From-Tries-to-Multibit-Tries.md)
