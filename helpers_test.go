// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"cmp"
	"fmt"
	"iter"
	"math/rand/v2"
	"net/netip"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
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

// cmpCIDR is the canonical CIDR order of AllSorted and Subnets: IPv4
// before IPv6, then by address, for equal addresses the shorter first.
func cmpCIDR(a, b netip.Prefix) int {
	if c := a.Addr().Compare(b.Addr()); c != 0 {
		return c
	}
	return cmp.Compare(a.Bits(), b.Bits())
}

// pv is a prefix with its value, for comparing iterator results.
type pv struct {
	pfx netip.Prefix
	val int
}

func collect(seq func(func(netip.Prefix, int) bool)) []pv {
	var out []pv
	for p, v := range seq {
		out = append(out, pv{p, v})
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

// clusterAddr draws octets from a tiny alphabet, so that paths share long
// runs and collide often. IPv6 addresses are mostly zero after 2001:.
func clusterAddr(prng *rand.Rand, is4 bool) netip.Addr {
	alpha := []byte{0, 1, 2, 0x80, 0xff}
	if is4 {
		var a [4]byte
		for i := range a {
			a[i] = alpha[prng.IntN(len(alpha))]
		}
		return netip.AddrFrom4(a)
	}
	var a [16]byte
	a[0], a[1] = 0x20, 0x01
	for i := 2; i < 16; i++ {
		if prng.IntN(4) == 0 {
			a[i] = alpha[prng.IntN(len(alpha))]
		}
	}
	return netip.AddrFrom16(a)
}

// clusterPfx returns a random masked prefix on a clustered address,
// favoring stride aligned lengths and host routes.
func clusterPfx(prng *rand.Rand) netip.Prefix {
	a := clusterAddr(prng, prng.IntN(2) == 0)
	bits := prng.IntN(a.BitLen() + 1)
	if prng.IntN(3) == 0 {
		bits = min([]int{0, 8, 16, 24, 32, 64, 120, 127, 128}[prng.IntN(9)], a.BitLen())
	}
	return netip.PrefixFrom(a, bits).Masked()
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
		out = append(out, pv{p, model[p]})
	}
	return out
}
