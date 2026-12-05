// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

// Package bart provides high-performance Balanced Routing Tables (BART)
// for fast IP-to-CIDR lookups on IPv4 and IPv6 addresses.
//
// BART offers two table types:
//
//   - Table: a routing table with a payload of type T per prefix
//   - Lite:  a table without payload, for ACLs and other prefix sets; a
//     thin wrapper around Table[struct{}]
//
// The implementation is based on Knuth's ART algorithm with novel
// optimizations for memory efficiency and lookup speed: a multibit trie
// with leaf and fringe compression and internal path compression, see
// [Table].
//
// BART excels also for efficient set operations on routing tables including Union,
// Overlaps, Equal, Subnets, and Supernets with optimal complexity, making it
// ideal for large-scale IP prefix matching in ACLs, RIBs, FIBs, firewalls,
// and routers.
//
// Both support copy-on-write persistence and transactions for batches of
// updates, see [Table.Txn] and [Lite.Txn].
//
// The versions of a Table share their values, Table never clones them
// implicitly. If the value type is or contains a pointer, a slice or a
// map, never change a stored value in place; store a new value instead.
// Only [Table.Clone] makes a deep copy, with the following method of your
// value type V, if present:
//
//	func (v V) Clone() V
//
// For custom equality in [Table.Equal] implement the following method on
// your value type V:
//
//	func (v V) Equal(other V) bool
//
// The bart package detects these methods automatically at runtime using
// type assertions.
//
// Input Preconditions:
//
// Zoned IP addresses have no effect on lookup results; zone identifiers
// are unconditionally stripped during lookup.
package bart

import (
	// Inlining: without the direct import of bitset the compiler does not
	// inline the BitSet256 methods that bart reaches through the sparse
	// arrays and internal/nodes: Overlaps in Table.Contains, AndTop in
	// Table.Lookup, Test in nodes.Find and more. That holds for the code
	// compiled here and for the generic code compiled in the packages of
	// the users, e.g. for Table[int] (Go 1.24). TestInlinedHotPath fails
	// without it.
	_ "github.com/gaissmai/bart/internal/bitset"
)
