// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"fmt"
	"net/netip"
)

// CheckInvariants walks the trie below the root n and verifies the
// invariants of the structure, see Invariants in doc.go: placement of
// leaves and fringes, skip edges, at least two entries per node except the
// root, and the bound of at most one node per prefix. It returns the number
// of stored prefixes, or the first violation.
//
// For tests only, it is not used on any production path.
func (n *Node[T]) CheckInvariants(is4 bool) (prefixes int, err error) {
	if n == nil {
		return 0, nil
	}
	maxDepth := 15
	if is4 {
		maxDepth = 3
	}
	nodes := 0

	var walk func(n *Node[T], d int, base U128, isRoot bool) error
	walk = func(n *Node[T], d int, base U128, isRoot bool) error {
		nodes++
		where := netip.PrefixFrom(base.addr(is4), d*8)
		if d > maxDepth {
			return fmt.Errorf("node %v deeper than max depth %d", where, maxDepth)
		}
		if !isRoot && n.entries() < 2 {
			return fmt.Errorf("node %v has %d entries, invariant needs >= 2", where, n.entries())
		}
		prefixes += n.Prefixes.Len()
		if n.Prefixes.covered != coveredOf(&n.Prefixes.BitSet256) {
			return fmt.Errorf("node %v: covered octets differ from its prefixes", where)
		}

		for octet, anyKid := range n.Children.All() {
			path := base.withOctet(d, octet)
			switch kid := anyKid.(type) {
			case *Node[T]:
				if err := walk(kid, d+1, path.mask(d+1), false); err != nil {
					return err
				}
			case *Skip[T]:
				if kid.depth <= d+1 {
					return fmt.Errorf("skip below %v at %d is no real jump, depth %d", where, octet, kid.depth)
				}
				if kid.base != kid.base.mask(kid.depth) || !kid.base.equalTo(path, d+1) {
					return fmt.Errorf("skip base %v not on path of %v at %d",
						netip.PrefixFrom(kid.base.addr(is4), kid.depth*8), where, octet)
				}
				if err := walk(kid.node, kid.depth, kid.base, false); err != nil {
					return err
				}
			case *Leaf[T]:
				prefixes++
				pfxLen := kid.Prefix().Bits()
				if kid.Prefix() != kid.Prefix().Masked() || kid.Prefix().Addr().Is4() != is4 ||
					!ToU128(kid.Prefix().Addr()).equalTo(path, d+1) {
					return fmt.Errorf("leaf %v misplaced below %v at %d", kid.Prefix(), where, octet)
				}
				if isFringe(d, pfxLen) || pfxLen>>3 <= d {
					return fmt.Errorf("leaf %v at depth %d must be a fringe or a table entry", kid.Prefix(), d)
				}
			case *Fringe[T]:
				prefixes++
			default:
				return fmt.Errorf("unknown child type %T", kid)
			}
		}
		return nil
	}
	if err := walk(n, 0, U128{}, true); err != nil {
		return 0, err
	}

	// the bound that follows from invariant 1, see Invariants in doc.go
	if prefixes > 0 && nodes > prefixes {
		return 0, fmt.Errorf("%d nodes for %d prefixes, at most one node per prefix", nodes, prefixes)
	}
	return prefixes, nil
}
