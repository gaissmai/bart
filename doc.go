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
	// Inlining: the compiler inlines a function only if it has its body,
	// and it reads bodies only from the export data of the packages it
	// imports. A package passes on the body of a foreign function only if
	// it inlined that function itself (exportBody in
	// cmd/compile/internal/noder/linker.go). nodes and sparse call the
	// BitSet256 methods only in generic code, which is compiled here, not
	// there, so they pass no bodies on. Without this import Overlaps in
	// Table.Contains, AndTop in Table.Lookup, Test in nodes.Find and more
	// are real calls, here and in the packages of the users (Table[int]).
	// With it, bart inlines them and passes the bodies on to the users.
	// TestInlinedHotPath fails without it.
	_ "github.com/gaissmai/bart/internal/bitset"
)
