// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"testing"
)

// The tests of Lite.DifferencePersist. The reference is the definition:
// the result contains an address iff l contains it and o doesn't. All
// prefixes lie in a small address range, so every address of it is probed.

// diffSpace is a small address range for one IP version: base and the
// number of host bits below it.
type diffSpace struct {
	base netip.Addr
	bits int // host bits of the range, 2^bits addresses
}

var diffSpaces = []diffSpace{
	{netip.MustParseAddr("10.0.0.0"), 12},   // 10.0.0.0/20
	{netip.MustParseAddr("2001:db8::"), 12}, // 2001:db8::/116
}

// addr returns the address with offset i in the range.
func (s diffSpace) addr(i int) netip.Addr {
	a := s.base.AsSlice()
	for k := len(a) - 1; i > 0; k-- {
		v := int(a[k]) + i&0xff
		a[k] = byte(v)
		i = i>>8 + v>>8
	}
	addr, _ := netip.AddrFromSlice(a)
	return addr
}

// randomPrefix returns a prefix in or around the range: mostly inside,
// with a length from the range length to the full length; sometimes the
// range itself or a short prefix covering it.
func (s diffSpace) randomPrefix(prng *rand.Rand) netip.Prefix {
	full := s.base.BitLen()
	switch prng.IntN(10) {
	case 0:
		return netip.PrefixFrom(s.base, prng.IntN(full-s.bits+1)).Masked()
	default:
		bits := full - s.bits + prng.IntN(s.bits+1)
		return netip.PrefixFrom(s.addr(prng.IntN(1<<s.bits)), bits).Masked()
	}
}

func randomDiffLite(prng *rand.Rand, s diffSpace, n int) *Lite {
	l := new(Lite)
	for range n {
		l.Insert(s.randomPrefix(prng))
	}
	return l
}

func TestLiteDifferencePersist(t *testing.T) {
	t.Parallel()
	prng := rand.New(rand.NewPCG(42, 43))
	for _, s := range diffSpaces {
		for round := range 300 {
			l := randomDiffLite(prng, s, 1+prng.IntN(20))
			o := randomDiffLite(prng, s, prng.IntN(20))
			before := l.Clone()

			d := l.DifferencePersist(o)

			for i := range 1 << s.bits {
				ip := s.addr(i)
				want := l.Contains(ip) && !o.Contains(ip)
				if got := d.Contains(ip); got != want {
					t.Fatalf("%v round %d: Contains(%s) = %v, want %v", s.base, round, ip, got, want)
				}
			}
			// also outside the range, where only short prefixes reach
			for range 50 {
				ip := s.randomPrefix(prng).Addr()
				if got, want := d.Contains(ip), l.Contains(ip) && !o.Contains(ip); got != want {
					t.Fatalf("%v round %d: Contains(%s) = %v, want %v", s.base, round, ip, got, want)
				}
			}
			for pfx := range d.All() {
				if o.OverlapsPrefix(pfx) {
					t.Fatalf("%v round %d: %s in the result overlaps o", s.base, round, pfx)
				}
				if !l.LookupPrefix(pfx) {
					t.Fatalf("%v round %d: %s in the result is not inside l", s.base, round, pfx)
				}
			}
			if !l.Equal(before) {
				t.Fatalf("%v round %d: l changed", s.base, round)
			}
			if !l.Overlaps(o) && d != l {
				t.Fatalf("%v round %d: no overlap, but a new table", s.base, round)
			}
			inPlace := l.Clone()
			inPlace.Difference(o)
			if !inPlace.Equal(d) {
				t.Fatalf("%v round %d: Difference differs from DifferencePersist", s.base, round)
			}
		}
	}
}

func TestLiteDifferencePersistEdges(t *testing.T) {
	t.Parallel()
	mk := func(pfxs ...string) *Lite {
		l := new(Lite)
		for _, s := range pfxs {
			l.Insert(netip.MustParsePrefix(s))
		}
		return l
	}
	tests := []struct {
		name    string
		l, o    *Lite
		wantLen int
	}{
		{"empty l", mk(), mk("10.0.0.0/8"), 0},
		{"empty o", mk("10.0.0.0/8"), mk(), 1},
		{"o covers l", mk("10.1.0.0/16"), mk("10.0.0.0/8"), 0},
		{"equal", mk("10.0.0.0/8", "::/0"), mk("10.0.0.0/8", "::/0"), 0},
		{"one /32 from /0", mk("0.0.0.0/0"), mk("1.2.3.4/32"), 32},
		{"one /128 from ::/0", mk("::/0"), mk("2001:db8::1/128"), 128},
		{"versions apart", mk("10.0.0.0/8"), mk("::/0"), 1},
	}
	for _, tt := range tests {
		d := tt.l.DifferencePersist(tt.o)
		if got := d.Size(); got != tt.wantLen {
			t.Errorf("%s: %d prefixes, want %d", tt.name, got, tt.wantLen)
		}
	}
}
