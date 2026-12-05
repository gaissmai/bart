// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart_test

import (
	"maps"
	"net/netip"
)

// We use *testVal as the generic payload type V (a pointer type).
type testVal struct {
	data int
}

// Clone is used by Table.Clone for a deep copy, detected via structural
// typing. Persistent updates and transactions don't clone, they share the
// values between versions.
func (v *testVal) Clone() *testVal {
	if v == nil {
		return nil
	}
	return &testVal{data: v.data}
}

var (
	mpa = netip.MustParseAddr
	mpp = netip.MustParsePrefix
)

var examplePrefixes = []netip.Prefix{
	mpp("192.168.0.0/16"),
	mpp("192.168.1.0/24"),
	mpp("2001:7c0:3100::/40"),
	mpp("2001:7c0:3100:1::/64"),
	mpp("fc00::/7"),
}

// some example IP addresses for black/whitelist containment
var exampleIPs = []netip.Addr{
	mpa("192.168.1.100"),      // must match
	mpa("192.168.2.1"),        // must match
	mpa("2001:7c0:3100:1::1"), // must match
	mpa("2001:7c0:3100:2::1"), // must match
	mpa("fc00::1"),            // must match
	//
	mpa("172.16.0.1"),        // must NOT match
	mpa("2003:dead:beef::1"), // must NOT match
}

func (r route) Equal(other route) bool {
	return r.ASN == other.ASN && maps.Equal(r.Attrs, other.Attrs)
}

func (r route) Clone() route {
	return route{
		ASN:   r.ASN,
		Attrs: maps.Clone(r.Attrs),
	}
}
