// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"iter"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/oracle"
	"github.com/gaissmai/bart/internal/tests/random"
)

// Helpers shared by the tests and benchmarks of the package: short forms,
// panic checks, generators for random and clustered prefixes and the
// collection of iterator results.

// workLoadN to adjust loops for tests with -short
func workLoadN() int {
	if testing.Short() {
		return 100
	}
	return 1_000
}

// abbreviation
var mpa = netip.MustParseAddr

// abbreviation and panic on non masked input
var mpp = func(s string) netip.Prefix {
	pfx := netip.MustParsePrefix(s)
	if pfx == pfx.Masked() {
		return pfx
	}
	panic(fmt.Sprintf("%s is not canonicalized as %s", s, pfx.Masked()))
}

func mustPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatalf("%s must panic", name)
		}
	}()
	fn()
}

func noPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("%s panicked: %v", name, r)
		}
	}()
	fn()
}

func mustPanicRangeOverFunc[T any](t *testing.T, name string, fn any) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatalf("%s must panic", name)
		}
	}()

	switch iterFunc := fn.(type) {
	case func() iter.Seq[netip.Prefix]:
		for range iterFunc() {
		}
	case func() iter.Seq2[netip.Prefix, T]:
		for range iterFunc() {
		}
	case func(netip.Prefix) iter.Seq[netip.Prefix]:
		pfx := mpp("1.2.3.4/32")
		for range iterFunc(pfx) {
		}
	case func(netip.Prefix) iter.Seq2[netip.Prefix, T]:
		pfx := mpp("1.2.3.4/32")
		for range iterFunc(pfx) {
		}
	default:
		t.Fatalf("%s unknown iter function: %T", name, iterFunc)
	}
}

// pv is a prefix with its value, for comparing iterator results with the
// results of the oracle.
type pv = oracle.PV

func collect(seq func(func(netip.Prefix, int) bool)) []pv {
	var out []pv
	for p, v := range seq {
		out = append(out, pv{Pfx: p, Val: v})
	}
	return out
}

// mapRoutes4in6 maps IPv4 prefixes into IPv6: a.b.c.d/n -> ::ffff:a.b.c.d/96+n.
func mapRoutes4in6(routes []netip.Prefix) []netip.Prefix {
	out := make([]netip.Prefix, len(routes))
	for i, pfx := range routes {
		out[i] = netip.PrefixFrom(netip.AddrFrom16(pfx.Addr().As16()), pfx.Bits()+96)
	}
	return out
}

// mapAddrs4in6 maps IPv4 addresses into IPv6: a.b.c.d -> ::ffff:a.b.c.d.
func mapAddrs4in6(ips []netip.Addr) []netip.Addr {
	out := make([]netip.Addr, len(ips))
	for i, ip := range ips {
		out[i] = netip.AddrFrom16(ip.As16())
	}
	return out
}

// randomAddrIn returns a random address in pfx.
func randomAddrIn(prng *rand.Rand, pfx netip.Prefix) netip.Addr {
	a := pfx.Addr().As16()
	offset := 0
	if pfx.Addr().Is4() {
		offset = 96
	}
	for bit := offset + pfx.Bits(); bit < 128; bit++ {
		if prng.IntN(2) == 1 {
			a[bit/8] |= 0x80 >> (bit % 8)
		}
	}
	addr := netip.AddrFrom16(a)
	if pfx.Addr().Is4() {
		return addr.Unmap()
	}
	return addr
}

// withValues pairs the prefixes with their values in model, to compare the
// prefix lists of golden.Table with collected iterator results.
func withValues(model golden.Table[int], pfxs []netip.Prefix) []pv {
	out := make([]pv, 0, len(pfxs))
	for _, p := range pfxs {
		out = append(out, pv{Pfx: p, Val: model[p]})
	}
	return out
}

// clusterPfx returns a random.ClusterPrefix of a random IP version.
func clusterPfx(prng *rand.Rand) netip.Prefix {
	return random.ClusterPrefix(prng, prng.IntN(2) == 0)
}

// tableSnapshot is the structure and the content with values of a table,
// to check later that it hasn't changed. The dump alone shows no values,
// a mutated value would go unnoticed.
type tableSnapshot[T comparable] struct {
	dump string
	flat golden.TableSlice[T]
}

// snapshotOf takes a tableSnapshot of tbl.
func snapshotOf[T comparable](tbl *Table[T]) tableSnapshot[T] {
	return tableSnapshot[T]{tbl.dumpString(), tbl.flatSorted()}
}

// check fails if tbl differs from the snapshot in structure or content.
func (s tableSnapshot[T]) check(t *testing.T, what string, tbl *Table[T]) {
	t.Helper()
	if got := tbl.dumpString(); got != s.dump {
		t.Fatalf("%s: structure changed\n got:\n%s\nwant:\n%s", what, got, s.dump)
	}
	if got := tbl.flatSorted(); !slices.Equal(got, s.flat) {
		t.Fatalf("%s: content changed\n got %v\nwant %v", what, got, s.flat)
	}
}
