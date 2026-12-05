// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package oracle

import (
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
	"github.com/gaissmai/bart/internal/tests/random"
)

// TestOracleAgainstGolden checks the oracle against the golden model, which
// answers by scanning all prefixes: random clustered prefixes, random
// queries and every length of the stored prefixes.
func TestOracleAgainstGolden(t *testing.T) {
	t.Parallel()
	for seed := range uint64(10) {
		prng := rand.New(rand.NewPCG(seed, 151))
		gold := new(golden.Table[int])
		model := map[netip.Prefix]int{}
		for i := range 200 {
			pfx := random.ClusterPrefix(prng, prng.IntN(2) == 0)
			gold.Insert(pfx, i)
			model[pfx] = i
		}
		o := New(model)

		check := func(q netip.Prefix) {
			t.Helper()
			wp, wv, wok := gold.LookupPrefixLPM(q)
			if gp, gv, gok := o.LookupPrefix(q); gp != wp || gv != wv || gok != wok {
				t.Fatalf("seed %d: LookupPrefix(%v) = %v,%d,%v, golden %v,%d,%v", seed, q, gp, gv, gok, wp, wv, wok)
			}

			var gotSuper, gotSub []netip.Prefix
			for _, e := range o.Supernets(q) {
				gotSuper = append(gotSuper, e.Pfx)
			}
			for _, e := range o.Subnets(q) {
				gotSub = append(gotSub, e.Pfx)
			}
			// golden returns them unordered
			wantSuper := gold.Supernets(q)
			slices.SortFunc(wantSuper, func(a, b netip.Prefix) int { return b.Bits() - a.Bits() })
			wantSub := gold.Subnets(q)
			slices.SortFunc(wantSub, golden.CmpPrefix)
			if !slices.Equal(gotSuper, wantSuper) {
				t.Fatalf("seed %d: Supernets(%v) = %v, golden %v", seed, q, gotSuper, wantSuper)
			}
			if !slices.Equal(gotSub, wantSub) {
				t.Fatalf("seed %d: Subnets(%v) = %v, golden %v", seed, q, gotSub, wantSub)
			}
			if got, want := o.OverlapsPrefix(q), gold.OverlapsPrefix(q); got != want {
				t.Fatalf("seed %d: OverlapsPrefix(%v) = %v, golden %v", seed, q, got, want)
			}

			ip := q.Addr()
			wv2, wok2 := gold.Lookup(ip)
			if _, gv, gok := o.Lookup(ip); gv != wv2 || gok != wok2 {
				t.Fatalf("seed %d: Lookup(%v) = %d,%v, golden %d,%v", seed, ip, gv, gok, wv2, wok2)
			}
		}

		for range 500 {
			check(random.ClusterPrefix(prng, prng.IntN(2) == 0))
		}
		for pfx := range model {
			for bits := range pfx.Addr().BitLen() + 1 {
				q, _ := pfx.Addr().Prefix(bits)
				check(q)
			}
		}

		// parent: the longest strict supernet
		for pfx := range model {
			var want netip.Prefix // invalid, Bits() is -1
			for _, s := range gold.Supernets(pfx) {
				if s != pfx && s.Bits() > want.Bits() {
					want = s
				}
			}
			if got, ok := o.Parent(pfx); got != want || ok != want.IsValid() {
				t.Fatalf("seed %d: Parent(%v) = %v,%v, want %v", seed, pfx, got, ok, want)
			}
		}
	}
}
