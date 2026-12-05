// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package art

// The canonical order of the prefixes of a stride.
//
// The base index numbers the prefixes of a stride level by level, shorter
// prefixes first: 1 is /0, 2..3 are /1, 4..7 are /2, and so on. That is not
// the canonical CIDR order of Table.AllSorted, which sorts by address and,
// for equal addresses, the shorter prefix first:
//
//	index order:  0/0  0/1  128/1  0/2  64/2  128/2  192/2  0/3  ...
//	CIDR order:   0/0  0/1  0/2  ...  0/7  2/7  4/6  4/7  6/7  8/5  ...
//
// Precisely, for the octets of a stride the CIDR order is:
//
//	for each octet 0, 1, ..., 255 in ascending order:
//	  for each prefix length 0, 1, ..., 7 in ascending order:
//	    octet/len, if the octet is the address of this prefix,
//	    i.e. it has no bits set behind the first len bits
//
// For example the octet 0 is the address of all eight prefixes 0/0 .. 0/7,
// the octet 128 (0b1000_0000) of 128/1 .. 128/7, the octet 160
// (0b1010_0000) of 160/3 .. 160/7, and the octet 1 of none: 1/8 would be a
// child address, not a prefix of the stride.
//
// RankOfIdx and IdxOfRank map between both orders. With them a node yields
// its prefixes in CIDR order without sorting: set the ranks of its indices
// in a bitset, which yields them in ascending order, and map each rank
// back to its index.

// rankOfIdx[idx] is the position of the prefix idx in the CIDR order,
// idxOfRank[rank] the inverse. Index 0 is not a prefix, rankOfIdx[0] and
// idxOfRank[255] are unused.
//
//nolint:gochecknoglobals // read only lookup tables, built once
var rankOfIdx, idxOfRank = canonicalOrder()

// canonicalOrder enumerates the prefixes of a stride in CIDR order, see
// above, and numbers them: 255 prefixes, ranks 0..254.
func canonicalOrder() (rankOf, idxOf [256]uint8) {
	var rank uint8
	for octet := range 256 {
		for pfxLen := range 8 {
			// 0xff >> pfxLen masks the bits behind the prefix, they must
			// be 0 for the octet to be the address of octet/pfxLen; for
			// pfxLen 0 that is the whole octet, only 0/0 exists.
			if octet&(0xff>>pfxLen) != 0 {
				continue
			}
			idx := PfxToIdx(uint8(octet), uint8(pfxLen))
			rankOf[idx] = rank
			idxOf[rank] = idx
			rank++
		}
	}
	return rankOf, idxOf
}

// RankOfIdx returns the position of the prefix with the base index idx
// (1..255) in the canonical CIDR order of the stride, 0..254.
func RankOfIdx(idx uint8) uint8 {
	return rankOfIdx[idx]
}

// IdxOfRank returns the base index of the prefix at the position rank
// (0..254) in the canonical CIDR order of the stride, the inverse of
// RankOfIdx.
func IdxOfRank(rank uint8) uint8 {
	return idxOfRank[rank]
}
