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

How BART works, from multibit tries to frozen tables, is explained step by step in the [BART guide](https://gaissmai.github.io/bart/).

## Overview

BART offers two table variants for different use cases, and a frozen copy of each:
- **`bart.Table[T]`**: stores a payload of type `T` with each prefix.
- **`bart.Lite`**: a payload-free variant for ACLs and other prefix sets, a thin wrapper around `Table[struct{}]`.
- **`bart.Frozen[T]`** and **`bart.LiteFrozen`**: optional immutable copies made by `Table.Freeze` and `Lite.Freeze`, faster and smaller: `Frozen[T]` has only `Lookup` and `Contains`, `LiteFrozen` only `Contains`, for the full Internet table in 3 MiB. Worth it for large tables that are read far more often than they change, e.g. a forwarding table (FIB) frozen from the routing table (RIB) after a batch of updates.

BART is a multibit trie with a stride of 8 bits, built on Donald E. Knuth’s **Allotment Routing Table** (ART). [Popcount compression](https://gaissmai.github.io/bart/Popcount-Compression/), [leaves and fringes](https://gaissmai.github.io/bart/Leaves-and-Fringes/) and [internal path compression](https://gaissmai.github.io/bart/Path-Compression/) cut the memory to a fraction of that of ART, with comparable lookup times. There are never more nodes than prefixes, and the structure depends only on the stored prefixes, not on the order of the updates. A [frozen table](https://gaissmai.github.io/bart/Frozen-Tables/) compiles the trie into flat arrays, with the longest match of every octet ready in each node and direct pointing over the first 16 bits for an IP version with at least 1,024 prefixes (below, a lookup starts at the root): on the full Internet table, lookups with a match are about 60% faster for IPv4 and 40% for IPv6 in the caches, four times as fast over the whole IPv4 table, with less than half the memory for IPv4 and less than 60% for IPv6, see [Benchmarks](#benchmarks).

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

- **Prefix aggregation**: fast compaction of ACLs with `Lite.AggregatePersist`, and of routing tables with `Table.AggregatePersist`, which merges only prefixes with the same value, so that every lookup stays the same, up to values equal by an `Equal` method of `T`.
- **Containment queries**: fast membership tests for ACLs with `Contains`.
- **Lookups**: fast longest-prefix matching for routing tables with `Lookup` and related methods.
- **Modification**: in-place updates (`Insert`, `Delete`, `Modify`, ...), persistent copy-on-write variants (`InsertPersist`, `DeletePersist`, ...), and transactions for batches of updates (`Table.Txn`, `Lite.Txn`).
- **Overlap detection**: fast checks with `Overlaps` and related methods.
- **Iteration**: iterators over all entries, sorted or unsorted (`All`, `AllSorted`, ...).
- **Subnets and supernets**: iterators over the subnets in CIDR order (`Subnets`) and over the supernets from the most to the least specific (`Supernets`).
- **Comparison, union and difference**: `Equal` of two tables, `Union` and `Difference`, a table without the addresses of another, e.g. a routing table minus bogons or allowed minus denied networks; with `UnionPersist` and `DifferencePersist` as persistent variants.
- **Serialization**: a hierarchical tree diagram (`Fprint`).

## Concurrency Model

Readers use immutable snapshots without any locking. A writer builds the next snapshot with the `Persist` methods or, for a batch of updates, with a transaction (`Table.Txn`, `Lite.Txn`), and publishes it through an atomic pointer. For a forwarding table, the writer publishes a frozen copy instead, made with `Freeze` after a batch of updates. In-place updates such as `Insert` and `Delete` require a lock shared by readers and writers. Details and costs: [Persistence and Transactions](https://gaissmai.github.io/bart/Persistence-and-Transactions/) and [Using BART](https://gaissmai.github.io/bart/Using-BART/).

The snapshots of a `Table` share their values. If the value type is or contains a pointer, a slice or a map, never change a stored value in place; store a new value instead.

See the concurrent examples:
- [ExampleLite](example_lite_test.go)
- [ExampleTable](example_table_test.go)

## Build for your CPU

A lookup consists mainly of bitmask operations on 256-bit bitsets, which the CPU executes with instructions like `POPCNT`, `LZCNT`, and `TZCNT`. Tell the compiler the feature level at build time, the highest one that every CPU running the program supports:

```bash
# Example for AMD64, choose v2/v3/v4 to match your CPUs, on an older one the program does not start.
GOAMD64=v3 go build

# On ARM64, the default target is v8.0. Set GOARM64 for newer targets, for example:
GOARM64=v8.2,lse go build
```

Why this matters, and more on the performance: [Performance Engineering in Go](https://gaissmai.github.io/bart/Performance-Engineering-in-Go/).

## Benchmarks

The [benchmarks](https://github.com/gaissmai/iprbench) compare `bart` extensively with other IP routing table implementations.

Lookups against the full Internet routing table, probed with 1,024 random IP addresses that match or miss, in a random order: the touched part of the table stays in the caches. First `Table.Lookup` against the same table frozen with `Table.Freeze`; the payload is a pointer to a shared route, `Table[*T]`, the usual case:

```text
$ GOAMD64=v4 go test -run='^$' -bench='^BenchmarkLookup$/^ip=v[46]$/^data=tier1$//op=Lookup/^impl=(Table|Frozen)$' -count=10 | tee lookup.bm
$ benchstat -row /op,/ip,/probe -col /impl lookup.bm
goos: linux
goarch: amd64
pkg: github.com/gaissmai/bart
cpu: AMD EPYC 9275F 24-Core Processor
                │    Table     │               Frozen                │
                │    sec/op    │   sec/op     vs base                │
Lookup v4 match   17.695n ± 1%   6.877n ± 2%  -61.14% (p=0.000 n=10)
Lookup v4 miss     8.017n ± 1%   6.252n ± 1%  -22.02% (p=0.000 n=10)
Lookup v6 match    37.05n ± 1%   21.13n ± 1%  -42.97% (p=0.000 n=10)
Lookup v6 miss     25.87n ± 0%   21.04n ± 0%  -18.69% (p=0.000 n=10)
geomean            19.20n        11.76n       -38.77%
```

An address without a match gains less: it goes about as deep as one with a match, but its walk mostly ends at an empty slot, without loading an item or a value, and that is cheap in the table too. The frozen copy gains most once the lookups spread over the table, as the traffic of a router does. Over the whole IPv4 table, 1M probes (`go test -run='^$' -bench='^BenchmarkCacheSweep$/^probes=1048576$/' -cpu=1`), ns per lookup:

|                                  | Table | Frozen |      |
|----------------------------------|------:|-------:|-----:|
| independent lookups (throughput) |  46.3 |   11.3 | −76% |
| dependent lookups (latency)      |    96 |     33 | −66% |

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
Contains v4 match   15.155n ± 0%   4.159n ± 1%  -72.55% (p=0.000 n=10)
Contains v4 miss     7.682n ± 1%   4.301n ± 0%  -44.01% (p=0.000 n=10)
Contains v6 match    27.14n ± 1%   17.65n ± 1%  -34.97% (p=0.000 n=10)
Contains v6 miss     25.20n ± 1%   20.37n ± 1%  -19.15% (p=0.000 n=10)
geomean              16.80n        8.956n       -46.68%
```

`Lite.Freeze` keeps only what `Contains` needs: prefixes covered by others are not stored, neighbors that fill an octet are merged. An `AggregatePersist` before it is not necessary.

The frozen copies also need less memory, in bytes per prefix of the same table (`go test -run='^$' -bench='^BenchmarkMem$/^data=tier1-[46]$/'`):

|      | Table | Frozen | Lite | LiteFrozen |
|------|------:|-------:|-----:|-----------:|
| IPv4 |  28.6 |   12.0 | 19.4 |        1.1 |
| IPv6 |  49.4 |   28.5 | 40.6 |        7.7 |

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
