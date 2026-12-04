// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"net/netip"

	"github.com/gaissmai/bart/internal/art"
)

// Nodes don't store the prefixes of their prefix table and fringes, only
// their positions. The helpers below rebuild the prefixes from a position:
// the base of the node, its depth d and the ART index or slot octet.
//
// All three need the base masked to d octets, i.e. all octets from depth d
// on are zero. Then setting octet d gives the address without any further
// masking.

// basePrefix returns the base of a node at depth d as prefix: the leading
// d octets of base, length 8d. Example: depth 2 → 10.1.0.0/16.
func basePrefix(base U128, d int, is4 bool) netip.Prefix {
	return netip.PrefixFrom(base.addr(is4), d*8)
}

// tablePrefix returns the prefix stored at ART index idx in the prefix
// table of a node at depth d.
//
// The index encodes the prefix relative to the stride of the node: the
// first octet of its range and a relative length 0..7, see art.IdxToPfx.
// The prefix is the base with that octet at depth d, and its length is the
// 8d bits above the stride plus the relative length.
//
// Example: base 10.1.0.0/16 (depth 2), idx 65 → octet 4, relative length 6
// → address 10.1.4.0, length 16+6 → 10.1.4.0/22.
//
// art.IdxToPfx returns the octet with its host bits cleared, so the address
// is canonical.
func tablePrefix(base U128, d int, idx uint8, is4 bool) netip.Prefix {
	octet, relLen := art.IdxToPfx(idx)
	addr := base.withOctet(d, octet).addr(is4)
	return netip.PrefixFrom(addr, d*8+int(relLen))
}

// fringePrefix returns the prefix of a fringe in slot octet of a node at
// depth d: the base with the slot octet at depth d, length 8(d+1), i.e. the
// prefix ends exactly with the slot octet.
//
// Example: base 10.1.0.0/16 (depth 2), slot 2 → 10.1.2.0/24.
func fringePrefix(base U128, d int, octet uint8, is4 bool) netip.Prefix {
	addr := base.withOctet(d, octet).addr(is4)
	return netip.PrefixFrom(addr, (d+1)*8)
}
