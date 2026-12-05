// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart_test

import "net/netip"

// testVal is the payload of the examples, a pointer type: *testVal.
//
// It needs no Clone method for persistent updates, transactions or
// concurrent readers. The versions of a table share their values, the
// only rule is: never change a stored value in place, store a new one.
type testVal struct {
	data int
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
