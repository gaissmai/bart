// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"net/netip"
	"testing"
)

func TestPrefixHelpers(t *testing.T) {
	t.Parallel()
	base := ToU128(mpa("10.1.0.0")) // node at depth 2, base 10.1.0.0/16

	if got := basePrefix(base, 2, true); got != mpp("10.1.0.0/16") {
		t.Errorf("basePrefix = %v, want 10.1.0.0/16", got)
	}
	// the example in the doc comment
	if got := tablePrefix(base, 2, 65, true); got != mpp("10.1.4.0/22") {
		t.Errorf("tablePrefix(idx 65) = %v, want 10.1.4.0/22", got)
	}
	if got := fringePrefix(base, 2, 2, true); got != mpp("10.1.2.0/24") {
		t.Errorf("fringePrefix(slot 2) = %v, want 10.1.2.0/24", got)
	}

	// every index gives a canonical prefix inside the base, IPv4 and IPv6
	for _, x := range []struct {
		base netip.Addr
		d    int
	}{{mpa("10.1.0.0"), 2}, {mpa("2001:db8::"), 4}, {mpa("0.0.0.0"), 0}} {
		b := ToU128(x.base)
		is4 := x.base.Is4()
		bp := basePrefix(b, x.d, is4)
		for idx := 1; idx <= 255; idx++ {
			p := tablePrefix(b, x.d, uint8(idx), is4)
			if p != p.Masked() || !bp.Contains(p.Addr()) || p.Bits() < bp.Bits() || p.Bits() > bp.Bits()+7 {
				t.Fatalf("tablePrefix(%v, %d, idx %d) = %v, not canonical or not in the stride", bp, x.d, idx, p)
			}
		}
	}
}
