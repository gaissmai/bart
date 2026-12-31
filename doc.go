// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

// Package bart provides Balanced Routing Tables (BART) for fast IP-to-CIDR
// lookups, for IPv4 and IPv6.
//
// BART has two table types:
//
//   - Table: a routing table with a payload of type T per prefix
//   - Lite:  a table without payload, for ACLs and other prefix sets; a
//     thin wrapper around Table[struct{}]
//
// A table is a multibit trie, based on Knuth's ART algorithm. Leaf and
// fringe compression and internal path compression save memory and keep
// the lookups fast, see [Table].
//
// BART is made for programs that need fast lookups and little memory, such
// as firewalls, routers and network telemetry systems.
//
// Besides lookups, both can compare and combine two tables, e.g. with
// Overlaps, Equal, Union and Difference, and find the Subnets and Supernets
// of a prefix.
//
// Both support persistent updates (copy-on-write) and transactions for
// batches of updates, see [Table.Txn] and [Lite.Txn].
//
// Both can be frozen into an immutable copy for faster lookups, see
// [Table.Freeze] and [Lite.Freeze].
//
// All versions of a Table share their values. If the value type is or
// contains a pointer, a slice or a map, never change a stored value in
// place; store a new value instead. Only [Table.Clone] makes a deep copy,
// if your value type V has this method:
//
//	func (v V) Clone() V
//
// [Table.Equal] and [Table.AggregatePersist] compare values with ==, or
// with this method, if V has it:
//
//	func (v V) Equal(other V) bool
//
// The package finds both methods by itself, at run time.
//
// Lookups ignore the zone of an IPv6 address.
//
// The guide explains how BART works and how to use it:
// https://gaissmai.github.io/bart/
package bart
