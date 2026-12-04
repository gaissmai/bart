// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"encoding/binary"
	"math/bits"
	"net/netip"
)

// U128 is an IP address as 128 bits. IPv4 is left aligned in hi, so the
// octet at depth d is at the same bit position for both IP versions.
type U128 struct{ hi, lo uint64 }

// ToU128 converts ip of either version, an IPv6 zone is ignored.
//
// It is not inlinable. On hot paths where the IP version is known, use
// ToU128v4 or ToU128v6, both are.
func ToU128(ip netip.Addr) U128 {
	if ip.Is4() {
		return ToU128v4(ip)
	}
	return ToU128v6(ip)
}

// ToU128v4 converts an IPv4 address, left aligned in hi.
// ip must be IPv4.
func ToU128v4(ip netip.Addr) U128 {
	b := ip.As4()
	return U128{hi: uint64(binary.BigEndian.Uint32(b[:])) << 32}
}

// ToU128v6 converts an IPv6 address, the zone is ignored.
// ip must be IPv6.
func ToU128v6(ip netip.Addr) U128 {
	b := ip.As16()
	return U128{hi: binary.BigEndian.Uint64(b[:8]), lo: binary.BigEndian.Uint64(b[8:])}
}

// OctetsToU128 converts the octets of an IP address, as returned by
// netip.Addr.AsSlice: 4 octets for IPv4, 16 for IPv6.
//
// On hot paths that already hold the octets this saves the copy of
// netip.Addr.As4/As16 in ToU128v4/ToU128v6, and it is inlinable for both
// versions, unlike ToU128.
func OctetsToU128(octets []byte) U128 {
	if len(octets) == 4 {
		// no BCE hint needed, the length is known here
		return U128{hi: uint64(binary.BigEndian.Uint32(octets[:4])) << 32}
	}
	// lo first, on purpose: the bounds check of octets[8:16] also covers
	// octets[:8], so one check remains instead of two
	return U128{lo: binary.BigEndian.Uint64(octets[8:16]), hi: binary.BigEndian.Uint64(octets[:8])}
}

// addr converts back to netip.Addr.
func (a U128) addr(is4 bool) netip.Addr {
	if is4 {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(a.hi>>32))
		return netip.AddrFrom4(b)
	}
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], a.hi)
	binary.BigEndian.PutUint64(b[8:], a.lo)
	return netip.AddrFrom16(b)
}

// masks returns the masks for the leading depth*8 bits.
// Shifts by >= 64 yield 0 in Go, this makes it branch free.
func masks(depth int) (hi, lo uint64) {
	b := uint(depth) * 8
	hi = ^uint64(0) << (64 - min(b, 64))
	lo = ^uint64(0) << (128 - max(b, 64))
	return hi, lo
}

// mask keeps the leading depth*8 bits.
func (a U128) mask(depth int) U128 {
	hi, lo := masks(depth)
	return U128{hi: a.hi & hi, lo: a.lo & lo}
}

// equalTo reports whether the leading depth*8 bits of a and b are equal.
func (a U128) equalTo(b U128, depth int) bool {
	hi, lo := masks(depth)
	return (a.hi^b.hi)&hi|(a.lo^b.lo)&lo == 0
}

// commonOctets returns the number of equal leading octets.
func commonOctets(a, b U128) int {
	if x := a.hi ^ b.hi; x != 0 {
		return bits.LeadingZeros64(x) >> 3
	}
	return 8 + bits.LeadingZeros64(a.lo^b.lo)>>3 // 16 if equal
}

// octet returns the octet at depth i.
//
//nolint:gosec // G115: int -> uint, i is in range 0..15
func (a U128) octet(i int) uint8 {
	if i < 8 {
		return uint8(a.hi >> (56 - 8*uint(i)))
	}
	return uint8(a.lo >> (56 - 8*uint(i-8)))
}

// withOctet returns a with the octet at depth i replaced by o.
func (a U128) withOctet(i int, o uint8) U128 {
	if i < 8 {
		sh := 56 - 8*uint(i)
		a.hi = a.hi&^(0xff<<sh) | uint64(o)<<sh
		return a
	}
	sh := 56 - 8*uint(i-8)
	a.lo = a.lo&^(0xff<<sh) | uint64(o)<<sh
	return a
}
