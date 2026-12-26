# 10. Persistence and Transactions

> **In short:** a router looks up millions of addresses per second while
> its routing table changes. BART lets readers work without any lock: an
> update never changes the table that readers see, it builds a new
> version that shares all unchanged nodes with the old one, and a writer
> publishes it through an atomic pointer. A single persistent update copies
> one path; a **transaction** batches many updates and copies each node at
> most once, which makes bursts of updates much cheaper.

## Readers and writers

A routing table is read far more often than it is written: every packet is
a lookup, a route change is rare in comparison. But changes do happen,
sometimes in bursts, for example when a BGP session resets and thousands
of routes are withdrawn and announced again.

The classic answer is a lock, a read-write mutex around the table. It works,
but every lookup pays for taking and releasing the lock, and on many CPU
cores the shared lock word itself becomes a bottleneck. A lookup of 10
nanoseconds can easily cost more for its lock than for the lookup.

BART takes another route: **readers never wait and never take a lock.**

## Persistent updates

The methods `InsertPersist`, `DeletePersist` and `ModifyPersist` don't
change the table they are called on. They return a **new table**, and the
old one stays exactly as it was. That is called a *persistent* update, the
old version persists.

Copying the whole table for every update would be far too expensive. It
isn't necessary either: an update only changes the nodes on the path to its
prefix. So a persistent update copies **only that path**, from the root to
the node it changes, and the new nodes point to all the old, unchanged
nodes beside the path. This is called *copy-on-write*, or *path copying*:

![Copy-on-write: a persistent update copies one path](images/path-copy.svg)

Version 1 and version 2 share the nodes B and D, and everything below them.
Nobody can tell from outside: both are complete tables, each with its own
content.

The cost is one path: at most 4 nodes for IPv4, 16 for IPv6, with their
items. In the full IPv4 table the root and the nodes at depth 1 have many
occupied slots, their copies are about four fifths of the memory. Measured in
the Tier-1 tables on an AMD EPYC 9275F, one core:

| one persistent update | time | memory | allocations |
|---|---:|---:|---:|
| IPv4 `InsertPersist` | 5.0 µs | 9.5 KB | 9 |
| IPv4 `DeletePersist` | 5.1 µs | 9.5 KB | 8 |
| IPv6 `InsertPersist` | 3.0 µs | 5.6 KB | 14 |
| IPv6 `DeletePersist` | 3.1 µs | 5.6 KB | 13 |

IPv6 paths are longer, hence more allocations, but their nodes are less
crowded, above all the root, so less is copied. A persistent update
costs as much as a few hundred lookups, and **one core still manages about
200,000 of them per second**. For larger batches there is a cheaper way,
see [Transactions](#transactions) below.

## Lock-free readers

With persistent updates, the concurrency pattern is simple. The current
version of the table lives behind an atomic pointer:

![Snapshots behind an atomic pointer](images/snapshots.svg)

```go
var current atomic.Pointer[bart.Table[*Route]]
current.Store(new(bart.Table[*Route])) // start with an empty table

// readers, any number of goroutines, no locks
route, ok := current.Load().Lookup(ip)

// a writer, one at a time
mu.Lock()
next := current.Load().InsertPersist(pfx, route)
current.Store(next)
mu.Unlock()
```

- **Readers** load the pointer and look up in the version they got. That
  version never changes while they use it, there is nothing to lock.
- **Writers** serialize among themselves with an ordinary mutex, build the
  next version and publish it with one atomic store.
- A reader that still holds the old version keeps a complete, consistent
  table. When no reader holds it anymore, the garbage collector frees the
  nodes that only the old version used.

The repository has complete examples with concurrent readers and writers
that run clean under the race detector, `ExampleTable_concurrent` and
`ExampleLite_concurrent`; their writers update in batches, each as one
transaction, see below.

### Values are shared

The versions share their nodes, and with them the stored values. BART never
copies a value implicitly. That is cheap and correct, as long as one rule
holds: **never change a stored value in place, store a new one.** If the
value type is a pointer to a route structure, build a new structure for the
change, and keep the old one as it is: readers of the old version may still
be looking at it.

Values without pointers, an `int` or a plain struct, are copied anyway and
need no care.

## Transactions

A persistent update copies its whole path, also when the previous update
just copied the same nodes and nobody will ever see that intermediate
version. For a burst of updates that is wasteful: a thousand persistent
updates copy the root a thousand times.

A **transaction** fixes that. It starts from a table, collects any number
of updates, and returns the new table at the end:

```go
tx := current.Load().Txn()
for _, u := range updates {
	if u.withdraw {
		tx.Delete(u.pfx)
	} else {
		tx.Insert(u.pfx, u.route)
	}
}
current.Store(tx.Commit())
```

The difference: **a transaction copies each node at most once.** The first
update that touches a node copies it, as a persistent update would. But the
copy belongs to the transaction, nobody else can see it yet, so every
later update in the same transaction changes it in place.

<div class="bart-demo" data-demo="txn" markdown>

![A transaction copies each node at most once](images/txn-copies.svg)

</div>

How much that saves depends on how close the updates are to each other.
Measured with batches of 1,000 updates of existing routes in the Tier-1
tables on an AMD EPYC 9275F, one core, time and memory allocated per batch:

| batch of 1,000 updates | as persistent updates | as one transaction | in place, for reference |
|---|---:|---:|---:|
| IPv4, random routes | 5.3 ms, 9.6 MB | 1.5 ms, 2.3 MB | 27 µs |
| IPv4, neighboring routes | 4.5 ms, 9.0 MB | 58 µs, 33 KB | 18 µs |
| IPv6, random routes | 3.0 ms, 5.4 MB | 0.97 ms, 1.4 MB | 55 µs |
| IPv6, neighboring routes | 1.9 ms, 3.7 MB | 114 µs, 60 KB | 33 µs |

Random routes still spread over many paths, the transaction saves a
factor of about four in memory and is three to four times faster.
Neighboring routes, as they come from one peer, share almost all of their
path: the transaction needs about 60 times (IPv6) to 270 times (IPv4) less
memory, is 16 to 77 times faster, and most updates cost only the change
itself. **For neighboring routes a transaction comes within a factor of
three to four of updating in place**, and readers never see a half-done
batch.

What matters is that the routes are neighbors, not their order: the same
1,000 neighboring routes in shuffled order allocate exactly the same, and
take about the same time.

A few rules:

- The table the transaction started from stays unchanged, during and after
  the transaction. Readers keep using it.
- The reads of the transaction, `Get`, `Lookup`, `LookupPrefix`,
  `LookupPrefixLPM`, `Contains` and `Size`, see its current state,
  including its own updates. Iteration and the other queries are on the
  committed table.
- A transaction belongs to one goroutine. `Commit` ends it, any further
  use panics: its nodes now belong to the committed table. To throw a
  transaction away, just drop it.
- `bart.Lite` has the same with `LiteTxn`, with `Insert`, `Delete`,
  `Contains`, `Get`, `Size` and `Commit`, without `Modify` and `Union`.

## In-place updates and decoupling

The in-place methods `Insert`, `Delete` and `Modify` change the table they
are called on. They are the fastest way to build a table and fine as long
as nobody else reads it at the same time, or everybody uses a lock.

They must not be mixed with persistent updates on versions that share
nodes: an in-place update would change a shared node, and with it the other
versions. If a table from `InsertPersist` or a transaction shall be
changed in place again, `Clone` gives a copy that shares no nodes. The
values are copied by assignment: what they point to is still shared, unless
`T` has a method `Clone() T`. Then this method copies them, and how deep the
copy goes is up to it. For an interface type `T`, e.g. `Table[any]`, the
values are always assigned, even if they implement `Clone`.

---

Previous: [9. Beyond Lookups: What the Bitsets Give](Beyond-Lookups.md) ·
Next: [11. Frozen Tables](Frozen-Tables.md)
