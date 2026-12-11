// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math/rand/v2"
	"net/netip"
	"testing"
)

// The tests of Table.DifferencePersist. The reference is the definition:
// for an address outside o, Lookup gives the same as on t, for an address
// in o it finds nothing. The helpers diffSpace and randomPrefix are in
// lite_difference_test.go.

func randomDiffTable(prng *rand.Rand, s diffSpace, n int) *Table[int] {
	t := new(Table[int])
	for range n {
		t.Insert(s.randomPrefix(prng), prng.IntN(4)) // few values, many equal ones
	}
	return t
}

// refDifference is the first, simpler algorithm, as the reference: over
// all prefixes of t, each one touched by o is replaced by its halves, its
// halves' halves and so on, as far as o touches them; each part gets the
// value of the longest prefix of t covering it.
func refDifference(t, o *Table[int]) *Table[int] {
	res := new(Table[int])
	var split func(pfx netip.Prefix)
	split = func(pfx netip.Prefix) {
		if !o.OverlapsPrefix(pfx) {
			val, _ := t.LookupPrefix(pfx)
			res.Insert(pfx, val)
			return
		}
		if _, covered := o.LookupPrefix(pfx); covered {
			return
		}
		lo, hi := halves(pfx)
		split(lo)
		split(hi)
	}
	for pfx := range t.All() {
		split(pfx)
	}
	return res
}

func TestTableDifferencePersist(t *testing.T) {
	t.Parallel()
	prng := rand.New(rand.NewPCG(44, 45))
	for _, s := range diffSpaces {
		for round := range 300 {
			tbl := randomDiffTable(prng, s, 1+prng.IntN(20))
			o := randomDiffTable(prng, s, prng.IntN(20))
			before := tbl.Clone()

			d := tbl.DifferencePersist(o)

			// exactly the prefixes and values of the reference
			if ref := refDifference(tbl, o); !d.Equal(ref) {
				t.Fatalf("%v round %d: result differs from the reference:\n%s\nwant:\n%s",
					s.base, round, d.String(), ref.String())
			}

			check := func(ip netip.Addr) {
				t.Helper()
				got, gotOK := d.Lookup(ip)
				want, wantOK := tbl.Lookup(ip)
				if o.Contains(ip) {
					want, wantOK = 0, false
				}
				if got != want || gotOK != wantOK {
					t.Fatalf("%v round %d: Lookup(%s) = %d, %v, want %d, %v",
						s.base, round, ip, got, gotOK, want, wantOK)
				}
			}
			for i := range 1 << s.bits {
				check(s.addr(i))
			}
			for range 50 {
				check(s.randomPrefix(prng).Addr())
			}

			for pfx := range d.All() {
				if o.OverlapsPrefix(pfx) {
					t.Fatalf("%v round %d: %s in the result overlaps o", s.base, round, pfx)
				}
				if _, ok := tbl.LookupPrefix(pfx); !ok {
					t.Fatalf("%v round %d: %s in the result is not inside t", s.base, round, pfx)
				}
			}
			if !tbl.Equal(before) {
				t.Fatalf("%v round %d: t changed", s.base, round)
			}
			if !tbl.Overlaps(o) && d != tbl {
				t.Fatalf("%v round %d: no overlap, but a new table", s.base, round)
			}

			// in place: the same result, o unchanged; a clone, in place
			// updates must not touch nodes shared with other versions
			oBefore := o.Clone()
			inPlace := tbl.Clone()
			inPlace.Difference(o)
			if !inPlace.Equal(d) {
				t.Fatalf("%v round %d: Difference differs from DifferencePersist", s.base, round)
			}
			if !o.Equal(oBefore) {
				t.Fatalf("%v round %d: o changed", s.base, round)
			}
		}
	}
}

// TestTableDifferencePersistNested: a part gets the value of the longest
// prefix of t covering it, not of the prefix that was split. 10.0.0.0/8 and
// 10.1.0.0/16 both yield 10.1.3.0/24, it must get B; splitting the /8 also
// reaches the untouched 10.1.3.128/25, which must keep C.
func TestTableDifferencePersistNested(t *testing.T) {
	t.Parallel()
	tbl := new(Table[string])
	tbl.Insert(mpp("10.0.0.0/8"), "A")
	tbl.Insert(mpp("10.1.0.0/16"), "B")
	tbl.Insert(mpp("10.1.3.128/25"), "C")
	o := new(Table[string])
	o.Insert(mpp("10.1.2.0/24"), "ignored")

	d := tbl.DifferencePersist(o)

	for _, tc := range []struct {
		pfx, want string
	}{
		{"10.1.3.0/24", "B"},
		{"10.1.3.128/25", "C"},
		{"10.1.0.0/23", "B"},
		{"10.0.0.0/16", "A"},
	} {
		if got, ok := d.Get(mpp(tc.pfx)); !ok || got != tc.want {
			t.Errorf("Get(%s) = %q, %v, want %q", tc.pfx, got, ok, tc.want)
		}
	}
	if _, ok := d.Get(mpp("10.1.2.0/24")); ok {
		t.Error("10.1.2.0/24 of o is in the result")
	}
	for _, tc := range []struct {
		ip, want string
	}{
		{"10.1.3.1", "B"}, {"10.1.3.200", "C"}, {"10.2.0.1", "A"}, {"10.1.2.1", ""},
	} {
		if got, _ := d.Lookup(netip.MustParseAddr(tc.ip)); got != tc.want {
			t.Errorf("Lookup(%s) = %q, want %q", tc.ip, got, tc.want)
		}
	}
}
