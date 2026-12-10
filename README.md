![GitHub release (latest SemVer)](https://img.shields.io/github/v/release/gaissmai/bart)
[![Go Reference](https://pkg.go.dev/badge/github.com/gaissmai/bart.svg)](https://pkg.go.dev/github.com/gaissmai/bart#section-documentation)
[![CodeRabbit Pull Request Reviews](https://img.shields.io/coderabbit/prs/github/gaissmai/bart)](https://coderabbit.ai)
[![Mentioned in Awesome Go](https://awesome.re/mentioned-badge-flat.svg)](https://github.com/avelino/awesome-go#networking)
[![CI](https://github.com/gaissmai/bart/actions/workflows/go.yml/badge.svg)](https://github.com/gaissmai/bart/actions/workflows/go.yml)
[![Coverage Status](https://coveralls.io/repos/github/gaissmai/bart/badge.svg)](https://coveralls.io/github/gaissmai/bart)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](https://opensource.org/licenses/MIT)
[![Stand With Ukraine](https://raw.githubusercontent.com/vshymanskyy/StandWithUkraine/main/badges/StandWithUkraine.svg)](https://stand-with-ukraine.pp.ua)

# package bart

The `bart` package provides **Balanced Routing Tables (BART)** for high-performance IP-to-CIDR lookups and prefix management:

- **ACL** (access control lists): quickly decide whether an IP address matches any of millions of CIDR rules.
- **RIB** (routing information bases): handle very large routing tables with low memory overhead and fast lookups.
- **FIB** (forwarding information bases): freeze a routing table into an immutable copy with even faster lookups and less memory.

BART is designed for workloads where speed and memory efficiency matter most, which makes it well suited for firewalls, routers, and network telemetry systems.

How BART works, from multibit tries to frozen tables, is explained step by step in the [BART wiki](https://github.com/gaissmai/bart/wiki).

## Overview

BART is a multibit trie with a fixed stride of 8 bits. A fast mapping function, derived from Donald E. Knuth’s **Allotment Routing Table** (ART) algorithm, maps the prefixes of each trie level into a complete binary tree.

BART offers two table variants for different use cases, and a frozen copy of each:
- **`bart.Table[T]`**: stores a payload of type `T` with each prefix.
- **`bart.Lite`**: a payload-free variant for ACLs and other prefix sets, a thin wrapper around `Table[struct{}]`.
- **`bart.Frozen[T]`** and **`bart.LiteFrozen`**: immutable copies made by `Table.Freeze` and `Lite.Freeze`, with only `Lookup` and `Contains`. The table is the RIB, updated as routes change; the frozen copy is the FIB, compiled from it for lookups and replaced as a whole.

Popcount-compressed sparse arrays provide **level compression**, and a **novel leaf and fringe compression** reduces the memory consumption further. Compared to classical ART, the memory consumption drops by nearly two orders of magnitude, while the lookup times remain comparable.

On top of that, BART uses **internal path compression**: a node may hang directly below an ancestor several levels up, the skipped octets are stored on the edge. Long common paths, such as IPv6 host routes or IPv4-mapped IPv6 prefixes, no longer create chains of nodes. There are never more nodes than prefixes, whatever their distribution, and the structure depends only on the stored prefixes, not on the order of the updates.

A frozen table holds the same trie, compiled into flat arrays without pointers. **Direct pointing** resolves the first 16 bits of an address with one array access, and a bit in each slot tells whether the node holds a match, so a lookup never backtracks. On the full Internet table, a frozen lookup is 15 to 40% faster, and the frozen copy needs half the memory for IPv4 and two thirds for IPv6, see [Benchmarks](#benchmarks).

## Getting Started

### Example: Simple ACL with `bart.Lite`

```go
package main

import (
  "fmt"
  "net/netip"

  "github.com/gaissmai/bart"
)

var a = netip.MustParseAddr
var p = netip.MustParsePrefix

func main() {
  allowList := new(bart.Lite)

  // Add allowed networks
  allowList.Insert(p("192.168.0.0/16"))
  allowList.Insert(p("2001:db8::/32"))
  allowList.Insert(p("10.0.0.0/24"))

  // Check some IPs: Contains reports whether any prefix covers the address
  testIPs := []netip.Addr{
    a("192.168.1.100"), // allowed (matches 192.168.0.0/16)
    a("2001:db8::1"),   // allowed (matches 2001:db8::/32)
    a("172.16.0.1"),    // denied (no match)
  }

  for _, ip := range testIPs {
    if allowList.Contains(ip) {
      fmt.Printf("%s is allowed\n", ip)
    } else {
      fmt.Printf("%s is denied\n", ip)
    }
  }
}
```

## API

BART offers a rich API for `Table[T]` and `Lite`:

- **Prefix aggregation**: fast compaction of ACLs with `Lite.AggregatePersist`, and of routing tables with `Table.AggregatePersist`, which merges only prefixes with the same value, so that every lookup stays the same.
- **Containment queries**: fast membership tests for ACLs with `Contains`.
- **Lookups**: fast longest-prefix matching for routing tables with `Lookup` and related methods.
- **Frozen tables**: `Table.Freeze` and `Lite.Freeze` make an immutable copy with only `Lookup` and `Contains`, faster and smaller, for large tables that rarely change.
- **Modification**: in-place updates (`Insert`, `Delete`, `Modify`, ...), persistent copy-on-write variants (`InsertPersist`, `DeletePersist`, ...), and transactions for batches of updates (`Table.Txn`, `Lite.Txn`).
- **Overlap detection**: fast checks with `Overlaps` and related methods.
- **Iteration**: iterators over all entries, sorted or unsorted (`All`, `AllSorted`, ...).
- **Subnets and supernets**: iterators over the subnets in CIDR order (`Subnets`) and over the supernets from the most to the least specific (`Supernets`).
- **Comparison**: `Equal` and `Union` of two tables.
- **Serialization**: a hierarchical tree diagram (`Fprint`).

## Concurrency Model

Readers can use immutable table snapshots without any locking. Writers serialize their updates with a mutex: a writer loads the current snapshot, builds a modified copy with the `Persist` methods, and publishes the returned table through an atomic pointer. For a batch of updates, a transaction (`Table.Txn`, `Lite.Txn`) builds the next snapshot much cheaper than one `Persist` call per update: it copies each node at most once. In-place updates such as `Insert` and `Delete` require a lock that is shared by readers and writers.

For a forwarding table, the writer can publish a frozen copy instead: it keeps the `Table` for its updates, calls `Freeze` after a batch and stores the result in the atomic pointer; the readers use `Frozen.Lookup` without any lock. Freezing the full IPv4 Internet table takes about 50 ms, so freeze after a batch of updates, not after each one.

The snapshots of a `Table` share their values. If the value type is or contains a pointer, a slice or a map, never change a stored value in place; store a new value instead.

See the concurrent examples:
- [ExampleLite](example_lite_test.go)
- [ExampleTable](example_table_test.go)

## Bitset Efficiency

BART is built on fixed-size (256-bit) bit vectors and precomputed lookup tables. A lookup consists mainly of bitmask operations, which the CPU executes with instructions like `POPCNT`, `LZCNT`, and `TZCNT`.

For best performance, tell the compiler the feature level of your CPU at build time:

```bash
# Example for AMD64, choose v2/v3/v4 to match your CPU features.
GOAMD64=v3 go build

# On ARM64, the default target is v8.0. Set GOARM64 for newer targets, for example:
GOARM64=v8.2,lse go build
```

In hot-path operations on these fixed-size bitsets (`[4]uint64`), loops are unrolled by hand where this still allows the functions to be inlined, which keeps the CPU pipeline busy.

## Benchmarks

The [benchmarks](https://github.com/gaissmai/iprbench) compare `bart` extensively with other IP routing table implementations.

Lookups against the full Internet routing table, probed with random IP addresses that match or miss. First `Table.Lookup` against the same table frozen with `Table.Freeze`; the payload is a pointer to a shared route, `Table[*T]`, the usual case:

```text
$ GOAMD64=v4 go test -run='^$' -bench='^BenchmarkLookup$/^ip=v[46]$/^data=tier1$//op=Lookup/^impl=(Table|Frozen)$' -count=10 | tee lookup.bm
$ benchstat -row /op,/ip,/probe -col /impl lookup.bm
goos: linux
goarch: amd64
pkg: github.com/gaissmai/bart
cpu: AMD EPYC 9275F 24-Core Processor
                │    Table     │               Frozen                │
                │    sec/op    │   sec/op     vs base                │
Lookup v4 match   13.740n ± 2%   8.743n ± 2%  -36.37% (p=0.000 n=10)
Lookup v4 miss    13.335n ± 2%   7.941n ± 1%  -40.45% (p=0.000 n=10)
Lookup v6 match    25.16n ± 1%   19.29n ± 1%  -23.35% (p=0.000 n=10)
Lookup v6 miss     18.66n ± 1%   12.58n ± 1%  -32.56% (p=0.000 n=10)
geomean            17.13n        11.39n       -33.47%
```

The same for ACLs, `Lite.Contains` against the frozen copy of `Lite.Freeze`:

```text
$ GOAMD64=v4 go test -run='^$' -bench='^BenchmarkLookup$/^ip=v[46]$/^data=tier1$//op=Contains/^impl=(Lite|LiteFrozen)$' -count=10 | tee contains.bm
$ benchstat -row /op,/ip,/probe -col /impl contains.bm
goos: linux
goarch: amd64
pkg: github.com/gaissmai/bart
cpu: AMD EPYC 9275F 24-Core Processor
                  │     Lite     │             LiteFrozen              │
                  │    sec/op    │   sec/op     vs base                │
Contains v4 match    9.147n ± 1%   6.892n ± 2%  -24.65% (p=0.000 n=10)
Contains v4 miss    10.020n ± 1%   7.611n ± 2%  -24.04% (p=0.000 n=10)
Contains v6 match    15.73n ± 1%   13.19n ± 1%  -16.12% (p=0.000 n=10)
Contains v6 miss     14.13n ± 2%   11.79n ± 1%  -16.53% (p=0.000 n=10)
geomean              11.95n        9.505n       -20.44%
```

The frozen copies also need less memory, in bytes per prefix of the same table (`go test -run='^$' -bench='^BenchmarkMem$/^data=tier1-[46]$/'`):

|      | Table | Frozen | Lite | LiteFrozen |
|------|------:|-------:|-----:|-----------:|
| IPv4 |  27.8 |   13.9 | 18.6 |        5.9 |
| IPv6 |  45.9 |   30.7 | 36.7 |       23.1 |

The table holds 1,079,475 IPv4 and 263,049 IPv6 prefixes, a snapshot of [bgp.tools](https://bgp.tools), see [Credit](#credit).

## Compatibility Guarantees

The package is pre-v1. Breaking changes are possible if they improve the API, but they are rare. The new `Table` with internal path compression brings such changes, see the [Changelog](Changelog.md).

### Deprecated: `bart.Fast`

`bart.Fast` is deprecated and is now a type alias for `bart.Table`:

```go
// Deprecated: use Table.
type Fast[T any] = Table[T]
```

With Go 1.26 or later, `go fix` migrates your code automatically:

```text
go get github.com/gaissmai/bart@latest
go fix -diff ./...    # preview changes
go fix ./...          # apply changes
```

The alias will be removed in a future release.

## Contribution

Please open an issue to discuss your idea before sending a pull request.

## Credit

Standing on the shoulders of giants. Credits go to:
- the engineering team at Tailscale,
- Daniel Lemire for his inspiring blog,
- Donald E. Knuth for the Allotment Routing Table ([ART](https://github.com/hariguchi/art/tree/master/orig)) algorithm, and
- Yoichi Hariguchi, who [deciphered it](https://github.com/hariguchi/art/blob/master/docs/art.pdf).

The full Internet routing table used by the tests and benchmarks is a
snapshot of the table of [bgp.tools](https://bgp.tools), used with their
permission.

Claude, the AI assistant by [Anthropic](https://www.anthropic.com), helped
with proofs of concept, benchmarks, and the documentation, since the author
is not a native English speaker. Without Claude, the many proofs of
concept and the benchmarks they needed would not have been possible in
this time.

## License

MIT
