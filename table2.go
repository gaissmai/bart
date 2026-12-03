// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"net/netip"
	"sync"

	"github.com/gaissmai/bart/internal/nodes2"
)

// Table2 is an IPv4 and IPv6 routing table with payload T.
//
// Table2 is the successor candidate of [Table]. It keeps the BART multibit
// trie with leaf and fringe compression and adds internal path compression:
// a node may hang directly below an ancestor several levels up, the skipped
// octets are stored on the edge. Long common paths, e.g. IPv6 host routes
// that differ only in the last octets, no longer create chains of nodes.
// The number of nodes is bounded by about 2N for N prefixes, independent of
// the prefix distribution.
//
// The zero value is ready to use.
//
// A Table2 must not be copied by value; always pass by pointer.
// Nil pointers as receivers are forbidden and will panic.
//
// The Table2 is safe for concurrent reads, but concurrent reads and writes
// must be externally synchronized.
//
// Work in progress: only Insert, Delete, Contains, Lookup and Size are
// implemented so far.
type Table2[T any] struct {
	// used by -copylocks checker from `go vet`.
	_ [0]sync.Mutex

	// the root nodes, nil while empty
	root4 *nodes2.Node[T]
	root6 *nodes2.Node[T]

	// the number of prefixes in the routing table
	size4 int
	size6 int
}

// rootPtr returns a pointer to the root field for the IP version.
func (t *Table2[T]) rootPtr(is4 bool) **nodes2.Node[T] {
	if is4 {
		return &t.root4
	}
	return &t.root6
}

// Insert adds a pfx to the table, with given value val.
// If the prefix already exists, its value is updated.
// Invalid prefixes are silently ignored.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table2[T]) Insert(pfx netip.Prefix, val T) {
	if !pfx.IsValid() {
		return
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	rp := t.rootPtr(is4)
	if *rp == nil {
		*rp = new(nodes2.Node[T])
	}

	if (*rp).Insert(pfx, val) {
		return
	}

	if is4 {
		t.size4++
	} else {
		t.size6++
	}
}

// Delete removes the exact prefix pfx from the table.
// If pfx does not exist or is invalid, the table is left unchanged.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table2[T]) Delete(pfx netip.Prefix) {
	if !pfx.IsValid() {
		return
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	rp := t.rootPtr(is4)
	if *rp == nil || !(*rp).Delete(pfx) {
		return
	}

	if is4 {
		t.size4--
	} else {
		t.size6--
	}

	// release an empty root
	if (*rp).IsEmpty() {
		*rp = nil
	}
}

// Contains reports whether any stored prefix covers the given IP address.
// It returns false for invalid IP addresses.
//
// Any IPv6 zone identifier is ignored.
func (t *Table2[T]) Contains(ip netip.Addr) bool {
	n := t.root6
	if ip.Is4() {
		n = t.root4
	}
	if n == nil {
		return false
	}
	return n.Contains(ip)
}

// Lookup performs a longest-prefix match (LPM) lookup for the given address.
// It returns the associated value and true if a matching prefix is found.
// It returns the zero value and false for invalid IP addresses or if no
// prefix contains the address.
//
// Any IPv6 zone identifier is ignored.
func (t *Table2[T]) Lookup(ip netip.Addr) (val T, ok bool) {
	n := t.root6
	if ip.Is4() {
		n = t.root4
	}
	if n == nil {
		return val, false
	}
	return n.Lookup(ip)
}

// Size returns the prefix count.
func (t *Table2[T]) Size() int {
	return t.size4 + t.size6
}

// Size4 returns the IPv4 prefix count.
func (t *Table2[T]) Size4() int {
	return t.size4
}

// Size6 returns the IPv6 prefix count.
func (t *Table2[T]) Size6() int {
	return t.size6
}
