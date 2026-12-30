# 14. Using BART

> **In short:** `bart.Table[T]` for routing tables with a payload,
> `bart.Lite` for ACLs and prefix sets. The zero value is ready to use.
> For large tables that are read much more often than they change,
> `Freeze` makes an immutable copy with faster lookups and less memory.
> Readers that run while the table changes get a lock-free design, either
> with persistent updates and transactions or with frozen copies. This
> chapter shows which type and method answer which question, how to choose
> the payload, how to update a table that is read concurrently, the rules
> that keep this safe, and what to expect in memory and time.

## Getting started

```text
go get github.com/gaissmai/bart
```

BART needs Go 1.24 or later and has no dependencies outside the standard
library. A small routing table:

```go
package main

import (
	"fmt"
	"net/netip"

	"github.com/gaissmai/bart"
)

var p = netip.MustParsePrefix

func main() {
	rt := new(bart.Table[string])
	rt.Insert(p("0.0.0.0/0"), "upstream")
	rt.Insert(p("10.0.0.0/8"), "core")
	rt.Insert(p("10.1.0.0/16"), "site A")
	rt.Insert(p("2001:db8::/32"), "lab")

	nh, ok := rt.Lookup(netip.MustParseAddr("10.1.2.3"))
	fmt.Println(nh, ok) // site A true

	lpm, nh, ok := rt.LookupPrefixLPM(p("10.1.2.0/24"))
	fmt.Println(lpm, nh, ok) // 10.1.0.0/16 site A true

	for super, nh := range rt.Supernets(p("10.1.2.0/24")) {
		fmt.Println(super, nh)
	}
	// 10.1.0.0/16 site A
	// 10.0.0.0/8 core
	// 0.0.0.0/0 upstream
}
```

One table holds IPv4 and IPv6. Prefixes with host bits set are masked on
insert, invalid prefixes are ignored. A table is always used through its
pointer: never copy a `Table` or a `Lite` by value.

## Table, Lite or frozen

| you need | use |
|---|---|
| a value per prefix: next hop, route, policy | `Table[T]` |
| only yes or no: ACLs, block lists, sets of networks | `Lite` |
| fast lookups in a large table that rarely changes | `Table.Freeze`, `Lite.Freeze` |
| fewer prefixes with the same lookups, the smallest set for a `Lite` | `AggregatePersist` |
| a table without the addresses of another, e.g. minus bogons | `Difference`, `DifferencePersist` |

`Lite` is a thin wrapper around `Table[struct{}]`. It has the same trie and
the same speed, with an API without values.

`Freeze` turns a `Table` into a `Frozen` and a `Lite` into a `LiteFrozen`:
an immutable copy that answers only `Lookup` and `Contains` (`LiteFrozen`
only `Contains`). A frozen `Table` takes less than half the memory for IPv4 and
is about 60% faster for lookups with a match in the caches, four times as fast
over the whole table. A frozen `Lite` keeps only what `Contains` needs: for the
full IPv4 table about a twentieth of the memory, and little more than a
quarter of the time for a match. Freezing is optional, a `Table` or `Lite`
does everything on its own; a frozen copy pays off for large tables that
are read far more often than they change. Then think of the `Table` as the
RIB of a router, complete and updatable, and of the frozen copy as its FIB,
compiled for lookups and replaced as a whole. Freezing the full IPv4
table takes about 60 ms with pointer values, 7 ms for a `Lite`.
How it works is in [11. Frozen Tables](Frozen-Tables.md).

`AggregatePersist` returns a table with fewer prefixes and the same result
for every lookup, up to values equal by an `Equal` method of `T`: it
removes prefixes covered by a prefix with the same value and merges
neighbors with the same value. Such an `Equal` must be symmetric and
transitive, and a `T` that is not comparable with `==`, e.g. a slice, must
have one, otherwise `AggregatePersist` panics, see
[9. Beyond Lookups](Beyond-Lookups.md#aggregation). For a
`Lite` that is the classic compaction of a prefix list; for a `Table` it
compacts a forwarding table with few next hops. Before `Table.Freeze`, it
makes the frozen copy smaller again; `Lite.Freeze` does not need it.

## Choosing the payload

The value `T` is stored in every leaf and every fringe (see
[6. Leaves and Fringes](Leaves-and-Fringes.md)). Its size counts once per
prefix. Measured with the heap after building the Tier-1 tables:

| `T` | IPv4, bytes per prefix | IPv6, bytes per prefix |
|---|---:|---:|
| `struct{}`, i.e. `Lite` | 19 | 41 |
| `int` | 29 | 50 |
| `*Route`, one shared route | 29 | 49 |
| `Route`, a struct of 40 bytes | 70 | 89 |

So:

- **Small values** (`int`, `netip.Addr`, an index into a slice) cost
  little and need no care: they are copied on every store.
- **Large values** cost in every leaf and fringe. If many prefixes share
  the same few routes, as in practice with next hops, **store a pointer**
  or an index: the table holds 8 bytes per prefix, the routes exist once.
- **Values with pointers are shared** between versions of the table, and
  between a table and its frozen copies. Never change a stored value in
  place; store a new one instead, see [the rules](#rules).

A frozen `Table` stores a value for each range of addresses with the same
longest match, not for each prefix. In the full Internet table that is 12%
more values than prefixes for IPv4 and 32% for IPv6, in any table at most
three times as many. But the overhead is much smaller: 12 instead of 29
bytes per IPv4 prefix with `*Route`. So for a frozen copy a large struct is
better stored as a pointer or an index. A frozen `Lite` takes 1 byte
instead of 19.

## Which method answers which question

| question | method |
|---|---|
| Is this address covered by any prefix? | `Contains` |
| Which route does this address take? | `Lookup` |
| Which route covers this prefix, and which prefix is it? | `LookupPrefix`, `LookupPrefixLPM` |
| Is exactly this prefix stored? | `Get` |
| Which prefixes are inside this one? | `Subnets`, in CIDR order |
| Which prefixes cover this one? | `Supernets`, most specific first |
| Does anything overlap this prefix, or that table? | `OverlapsPrefix`, `Overlaps` |
| All prefixes, e.g. to export them | `All` (fast), `AllSorted` (in CIDR order) |
| A readable dump | `Fprint`, `String` |

A frozen copy has only the first two rows, `Contains` and `Lookup`, and
`LiteFrozen` only `Contains`. Everything else, iteration, subnets,
supernets, overlaps, stays with the table it was frozen from.

`Contains` is faster than `Lookup`: any covering prefix will do, the first
one found ends the search, see
[8. A Lookup, Step by Step](A-Lookup-Step-by-Step.md#contains-the-first-match-will-do). If
the value is not needed, use `Contains`. That holds for frozen copies too.

Addresses with an IPv6 zone are looked up without it. IPv4-mapped IPv6
addresses like `::ffff:192.0.2.1` are IPv6 for the table and don't match
IPv4 prefixes; call `Unmap` first if they should.

## Combining tables

Two tables are combined in place or persistently, as all updates:

| you need | in place | persistent |
|---|---|---|
| all prefixes of both | `Union` | `UnionPersist` |
| a table without the addresses of another | `Difference` | `DifferencePersist` |

`Union` inserts the prefixes of the other table; for a prefix in both, the
value of the other table wins.

`Difference` removes addresses, not stored prefixes: afterwards, for every
address outside the other table, `Lookup` gives the same value as before,
for every address in it nothing. The values of the other table don't
matter, only its prefixes. To remove the addresses, prefixes are split:

- a prefix that the other table doesn't touch stays as it is;
- a prefix that it covers completely is removed;
- a prefix that covers some of its prefixes is replaced by the largest
  prefixes around them, `10.0.0.0/8` minus `10.1.0.0/16` gives 8 prefixes
  from `10.0.0.0/16` to `10.128.0.0/9`.

Each new prefix gets the value its addresses had before, the value of the
longest prefix covering it: with `10.0.0.0/8` → A and `10.1.0.0/16` → B,
minus `10.1.2.0/24`, the new `10.1.3.0/24` gets B, not A. The result can
have more prefixes than the table: one /32 removed from `0.0.0.0/0` leaves
32. It is not aggregated; call `AggregatePersist` afterwards for fewer
prefixes with the same lookups, the fewest for a `Lite`.

The cost grows with the other table and the prefixes of the table inside
it, not with the size of the table: removing a list of bogons from a full
routing table takes a few milliseconds. As for every update in place, the
other table must not share nodes with the table that is changed, e.g. be
a persistent version of it: the result would be wrong, the other table
corrupted, a panic possible. The persistent variants have no such
restriction; `DifferencePersist` returns the table itself if nothing
overlaps.

Typical uses are a routing table without bogons, and an access list of
allowed networks without the denied ones. For the forwarding table of the
next section, a frozen copy of the `rib` published in `fib`:

```go
// bogons has the same type as rib, its values don't matter
bogons := new(bart.Table[*Route])
for _, s := range []string{"0.0.0.0/8", "10.0.0.0/8", "127.0.0.0/8",
	"169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3"} {
	bogons.Insert(netip.MustParsePrefix(s), nil)
}

d.fib.Store(d.rib.DifferencePersist(bogons).AggregatePersist().Freeze())
```

`d.rib` stays as it is, the frozen copy has no route into a bogon, fewer
prefixes with the same lookups, and the faster frozen layout. For an access list
the same works with `Lite`, without values.

## Updating a table that is read

As long as nobody reads while the table changes, the in-place methods
`Insert`, `Delete`, `Modify`, `Union` and `Difference` are all you need. With concurrent
readers, the question is how they should see the changes:

![Choosing the kind of update](images/update-modes.svg)

The usual design for a routing daemon: **readers never lock**, one writer
at a time builds the next version and publishes it through an
`atomic.Pointer`. For single updates the writer uses the persistent
methods, for batches a transaction, see
[10. Persistence and Transactions](Persistence-and-Transactions.md):

```go
type daemon struct {
	mu      sync.Mutex // serializes the writers
	current atomic.Pointer[bart.Table[*Route]]
}

func newDaemon() *daemon {
	d := new(daemon)
	d.current.Store(new(bart.Table[*Route]))
	return d
}

// lookup runs in any number of goroutines, without locks.
func (d *daemon) lookup(ip netip.Addr) (*Route, bool) {
	return d.current.Load().Lookup(ip)
}

// apply publishes a batch of updates as one new version.
func (d *daemon) apply(updates []update) {
	d.mu.Lock()
	defer d.mu.Unlock()

	tx := d.current.Load().Txn()
	for _, u := range updates {
		if u.withdraw {
			tx.Delete(u.pfx)
		} else {
			tx.Insert(u.pfx, u.route)
		}
	}
	d.current.Store(tx.Commit())
}
```

A reader that loaded a version keeps using it, even while newer versions
are published. Old versions stay valid as long as someone holds them, the
garbage collector frees them afterwards. Readers see either the whole batch
or none of it.

The package examples `ExampleTable_concurrent` and `ExampleLite_concurrent`
show the same pattern as complete programs.

### Publishing frozen copies

For a large table that is read much more often than it changes, the
writer can publish a frozen copy instead, the RIB and FIB of a router.
That is even simpler: the readers only see frozen copies, and `Freeze`
shares no nodes with the table. So the table belongs to the writer alone,
and the writer may change it **in place**, without persistent updates or
transactions:

```go
type daemon struct {
	mu  sync.Mutex          // serializes the writers
	rib *bart.Table[*Route] // the writer's own table, never read concurrently
	fib atomic.Pointer[bart.Frozen[*Route]]
}

func newDaemon() *daemon {
	d := &daemon{rib: new(bart.Table[*Route])}
	d.fib.Store(d.rib.Freeze())
	return d
}

// lookup runs in any number of goroutines, without locks.
func (d *daemon) lookup(ip netip.Addr) (*Route, bool) {
	return d.fib.Load().Lookup(ip)
}

// apply changes the table in place and publishes a new frozen copy.
func (d *daemon) apply(updates []update) {
	d.mu.Lock()
	defer d.mu.Unlock()

	for _, u := range updates {
		if u.withdraw {
			d.rib.Delete(u.pfx)
		} else {
			d.rib.Insert(u.pfx, u.route)
		}
	}
	d.fib.Store(d.rib.Freeze())
}
```

The price: readers see the changes only with the next frozen copy, and
every `Freeze` builds the whole copy, about 60 ms for the full IPv4
table. That is nothing after a batch, but too much after every single
route change in a busy BGP session: collect the changes and freeze at most
a few times per second. With `d.rib.AggregatePersist().Freeze()` the
frozen copy gets smaller again. For ACLs there is `Lite.Freeze`, without
the aggregation.

## Rules

Most of these follow from the design, and all of them are in the API
documentation. Collected in one place:

1. **Pass tables by pointer.** A copied `Table` shares its nodes with the
   original, and the next in-place update of one damages the other.
2. **Don't change shared versions in place.** Versions from persistent
   updates and transactions share nodes. An in-place `Insert` on one of
   them changes the others too. To work in place on a version, decouple it
   with `Clone` first.
3. **Never change a stored value in place** if `T` is or contains a
   pointer, slice or map: not one returned by `Get` or `Lookup`, not the
   old value in a `Modify` callback. All versions and frozen copies share
   the value. Store a new one instead.
4. **Don't change a table while iterating over it,** with `All`,
   `AllSorted`, `Subnets` or `Supernets`. Collect first, change afterwards,
   or iterate over a version and change the next one.
5. **One goroutine per transaction.** After `Commit`, the transaction is
   finished, any further use panics. To discard a transaction, just drop
   it.
6. **Serialize the writers.** Persistent updates make readers safe, not
   concurrent writers: two writers that load the same version and publish
   their results lose one of the updates. A mutex around load, update and
   store is enough.
7. **A frozen copy is independent of its table, except for the values.**
   `Freeze` shares no nodes, so the table may be changed in place right
   after it, and the frozen copy never changes. The values are copied by
   assignment: rule 3 holds for frozen copies too.

## What to expect

From the measurements in this guide, for the full Tier-1 tables:

| | IPv4 | IPv6 |
|---|---:|---:|
| prefixes | 1,079,475 | 263,049 |
| memory, `Lite` / `Table[*T]` | 20 / 29 MiB | 10 / 12 MiB |
| memory, frozen: `LiteFrozen` / `Frozen[*T]` | 1.1 / 12 MiB | 1.9 / 7 MiB |
| `Contains`, warm, `Lite` / `LiteFrozen` | 15 / 4 ns | 27 / 18 ns |
| `Lookup`, warm, `Table` / `Frozen` | 18 / 7 ns | 37 / 21 ns |
| `Lookup`, random addresses over the whole table, `Table` / `Frozen` | about 45 / 11 ns | |
| one persistent update | 5.0 µs | 3.0 µs |
| 1,000 neighboring updates in one transaction | 58 µs | 114 µs |
| `Freeze` of the whole table, `Lite` / `Table[*T]` | 7 / 59 ms | 6 / 21 ms |

The times are from an AMD EPYC 9275F, see [Home](index.md) and
[12. Performance Engineering in Go](Performance-Engineering-in-Go.md#what-the-numbers-mean-caches)
for what "warm" means. The whole IPv4 table fits into the L3 cache of a
server CPU. On a laptop with a small L3, lookups over the whole table take
three to four times as long.

On amd64, build with `GOAMD64=v3` or higher if every CPU that runs the
program supports that level: the rank computation then uses the `POPCNT`
instruction directly. On an older CPU such a binary does not start, see
[12. Performance Engineering in Go](Performance-Engineering-in-Go.md#popcnt-and-goamd64).

### In packets per second

The lookups per second are 10⁹ divided by the nanoseconds per lookup. On
one core of the EPYC that gives, roughly, for `Lookup` on `Table` and
`Frozen`:

| lookups per second, one core | IPv4 | IPv6 |
|---|---:|---:|
| warm, `Table` / `Frozen` | 55–125 / 145–160 million | 27–39 / 47 million |
| random addresses over the whole table, `Table` / `Frozen` | about 22 / 88 million | not measured |

For comparison, 10 Gbit/s Ethernet with the smallest packets is 14.9
million packets per second. These numbers are for the lookup alone, in a
benchmark loop: a real data path also receives, parses and forwards each
packet, and that usually costs more than the lookup. Real traffic, with
many packets to the same few destinations, lies somewhere between the
warm and the random case. Read-only lookups need no lock, so more cores add
up: 4 CPUs did 3.8 to 4 times the lookups of one, for `Table` and `Frozen`,
in [iprbench](https://github.com/gaissmai/iprbench).

## Where to go from here

- The API documentation on [pkg.go.dev](https://pkg.go.dev/github.com/gaissmai/bart)
  describes every method, with examples.
- The [Changelog](https://github.com/gaissmai/bart/blob/main/Changelog.md)
  lists the changes between versions.
- Questions, ideas and bugs: [issues](https://github.com/gaissmai/bart/issues).
  Please open an issue before sending a pull request.

And if you want to know what happens in these few nanoseconds, start at
[1. Longest Prefix Match](Longest-Prefix-Match.md).

---

Previous: [13. Testing a Trie](Testing-a-Trie.md) · Back to [Home](index.md)
