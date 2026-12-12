// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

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
func masks(depth int) (hi, lo uint64) {
	return masksBits(uint(depth) * 8)
}

// masksBits returns the masks for the leading b bits, 0..128.
// Shifts by >= 64 yield 0 in Go, this makes it branch free.
func masksBits(b uint) (hi, lo uint64) {
	// hi gets min(b, 64) ones: shift all ones left by the rest. For b = 0
	// the shift is 64 and gives 0.
	hi = ^uint64(0) << (64 - min(b, 64))

	// lo gets the ones beyond the first 64: b-64 of them, or none for
	// b <= 64, where the shift is 64 and gives 0.
	lo = ^uint64(0) << (128 - max(b, 64))

	// e.g. depth 9: b = 72, hi = all ones, lo = 0xff00_0000_0000_0000
	return hi, lo
}

// mask keeps the leading depth*8 bits.
func (a U128) mask(depth int) U128 {
	hi, lo := masks(depth)
	return U128{hi: a.hi & hi, lo: a.lo & lo}
}

// CoversBits reports whether a is inside the prefix of the leading bits of
// base, for a leaf of a frozen table: like netip.Prefix.Contains, without
// netip.Addr and therefore without its zone.
func CoversBits(a, base U128, bits uint8) bool {
	hi, lo := masksBits(uint(bits))
	return (a.hi^base.hi)&hi|(a.lo^base.lo)&lo == 0
}

// Addr converts back to netip.Addr, for a frozen table.
func (a U128) Addr(is4 bool) netip.Addr {
	return a.addr(is4)
}

// equalTo reports whether the leading depth*8 bits of a and b are equal.
func (a U128) equalTo(b U128, depth int) bool {
	hi, lo := masks(depth)
	return (a.hi^b.hi)&hi|(a.lo^b.lo)&lo == 0
}

// commonOctets returns the number of equal leading octets.
func commonOctets(a, b U128) int {
	// XOR has a one at every differing bit, the leading zeros are the
	// common leading bits; divided by 8 (>> 3) the complete common octets.
	if x := a.hi ^ b.hi; x != 0 {
		return bits.LeadingZeros64(x) >> 3
	}
	// the first 8 octets are equal, continue in lo
	return 8 + bits.LeadingZeros64(a.lo^b.lo)>>3 // 16 if equal
}

// octet returns the octet at depth i.
//
//nolint:gosec // G115: int -> uint, i is in range 0..15
func (a U128) octet(i int) uint8 {
	// Octet 0 is the top byte of hi (bits 63..56), octet 7 the bottom one;
	// octets 8..15 likewise in lo. Shift the octet down to the bottom
	// byte, the conversion to uint8 cuts off the rest.
	if i < 8 {
		return uint8(a.hi >> (56 - 8*uint(i)))
	}
	return uint8(a.lo >> (56 - 8*uint(i-8)))
}

// withOctet returns a with the octet at depth i replaced by o.
func (a U128) withOctet(i int, o uint8) U128 {
	// sh is the bit position of octet i in its half, see octet. Clear the
	// 8 bits there (&^ 0xff<<sh) and set o in their place.
	if i < 8 {
		sh := 56 - 8*uint(i)
		a.hi = a.hi&^(0xff<<sh) | uint64(o)<<sh
		return a
	}
	sh := 56 - 8*uint(i-8)
	a.lo = a.lo&^(0xff<<sh) | uint64(o)<<sh
	return a
}
