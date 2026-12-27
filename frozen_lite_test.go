// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math"
	"math/rand/v2"
	"net/netip"
	"slices"
	"testing"
	"unsafe"

	"github.com/gaissmai/bart/internal/nodes"
	"github.com/gaissmai/bart/internal/tests/random"
)

// checkLiteFrozen compares l with both frozen copies, with and without
// direct pointing: Contains for every probe, and the whole content.
func checkLiteFrozen(t *testing.T, what string, l *Lite, probes []netip.Addr) {
	t.Helper()
	want := slices.Collect(l.AggregatePersist().AllSorted())

	for _, mode := range []struct {
		name   string
		dirMin int
	}{{"direct pointing", 0}, {"from the root", math.MaxInt}} {
		lf := &LiteFrozen{root4: noNode, root6: noNode}
		lf.freeze(&l.tbl, mode.dirMin)

		// not only the probes: the prefixes read back from the arrays are,
		// aggregated, those of the table
		back := lf.thaw(t)
		if got := slices.Collect(back.AggregatePersist().AllSorted()); !slices.Equal(got, want) {
			t.Fatalf("%s, %s: the frozen copy contains\n%v\nwant:\n%v", what, mode.name, got, want)
		}

		for _, a := range probes {
			if c1, c2 := l.Contains(a), lf.Contains(a); c1 != c2 {
				t.Fatalf("%s, %s: Contains(%v): lite %v, frozen %v", what, mode.name, a, c1, c2)
			}
		}
	}
}

// thaw returns a Lite with everything the arrays of lf contain, read from
// the root, without direct pointing. It checks the structure on the way:
// every element of the arrays is used exactly once, but for the two shared
// nodes of direct pointing, an octet is not both decided and undecided, no
// node below the root is decided as a whole, and direct pointing leads to the
// right nodes.
func (lf *LiteFrozen) thaw(t *testing.T) *Lite {
	t.Helper()
	l := new(Lite)
	var nNodes, nChildren, nLeaves, nSkips int

	// the nodes at depth 2 by the key of direct pointing, per IP version
	nodes4, nodes6 := map[int]ref{}, map[int]ref{}

	var walk func(n uint32, base nodes.U128, depth int, is4 bool)
	walk = func(n uint32, base nodes.U128, depth int, is4 bool) {
		nNodes++
		if depth == 2 {
			at := nodes6
			if is4 {
				at = nodes4
			}
			at[int(base.Octet(0))<<8|int(base.Octet(1))] = newRef(kindNode, n)
		}
		set := 0
		for o := range 256 {
			octets := base.Addr(is4).AsSlice()
			octets[depth] = uint8(o)
			addr, _ := netip.AddrFromSlice(octets)
			below := nodes.ToU128(addr)

			wd := &lf.nodes[n].words[o>>6]
			if wd.contained&wd.hasChild != 0 {
				t.Fatalf("node %d: an octet is contained and has a child", n)
			}
			child, hasChild, contained := lf.child(n, uint8(o))
			if contained {
				set++
				l.Insert(netip.PrefixFrom(addr, 8*depth+8))
			}
			if !hasChild {
				continue
			}

			nChildren++
			i := child.idx()
			switch child.kind() {
			case kindNode:
				walk(i, below, depth+1, is4)
			case kindLeaf:
				nLeaves++
				pfx := lf.leaves[i].prefix(is4)
				if pfx != pfx.Masked() || !netip.PrefixFrom(addr, 8*depth+8).Contains(pfx.Addr()) {
					t.Fatalf("leaf %v is not below %v/%d", pfx, addr, 8*depth+8)
				}
				l.Insert(pfx)
			case kindSkip:
				nSkips++
				sk := &lf.skips[i]
				if sk.depth <= depth+1 || !nodes.CoversBase(sk.base, below, depth+1) {
					t.Fatalf("jump to %v, depth %d, is not below %v, depth %d", sk.base.Addr(is4), sk.depth, addr, depth)
				}
				walk(sk.node, sk.base, sk.depth, is4)
			default:
				t.Fatalf("node %d, octet %d: wrong kind of child", n, o)
			}
		}
		if set == 256 && n != lf.root4 && n != lf.root6 {
			t.Fatalf("node %d is contained as a whole, but stored", n)
		}
	}
	if lf.root4 != noNode {
		walk(lf.root4, nodes.ToU128(netip.IPv4Unspecified()), 0, true)
	}
	if lf.root6 != noNode {
		walk(lf.root6, nodes.ToU128(netip.IPv6Unspecified()), 0, false)
	}

	if lf.dir4 != nil {
		nNodes += 2
		none := lf.sharedNone(t)
		checkDir(t, lf.dir4, nodes4, newRef(kindNode, none), newRef(kindNode, none+1))
	}
	if lf.dir6 != nil {
		checkDir(t, lf.dir6, nodes6, noMatch, newRef(kindValue, 0))
	}
	if nNodes != len(lf.nodes) || nChildren != len(lf.children) || nLeaves != len(lf.leaves) || nSkips != len(lf.skips) {
		t.Fatalf("nodes %d of %d, children %d of %d, leaves %d of %d, skips %d of %d reached from the roots",
			nNodes, len(lf.nodes), nChildren, len(lf.children), nLeaves, len(lf.leaves), nSkips, len(lf.skips))
	}
	return l
}

// sharedNone returns the index of the first of the two shared nodes, the one
// without any address contained; the one with all of them must be the next.
func (lf *LiteFrozen) sharedNone(t *testing.T) uint32 {
	t.Helper()
	const full = ^bitset64(0)
	none, all := liteNode{}, liteNode{words: [4]liteWord{{contained: full}, {contained: full}, {contained: full}, {contained: full}}}

	for i, nd := range lf.nodes[1:] { // not only all: the root may be the same
		if lf.nodes[i] == none && nd == all {
			return idx(i)
		}
	}
	t.Fatal("the shared nodes are missing")
	return 0
}

// checkDir checks that every key with a node at depth 2 leads to this node,
// and every other key to a leaf, a jump or what decides it, miss or hit.
func checkDir(t *testing.T, dir []ref, nodes map[int]ref, miss, hit ref) {
	t.Helper()
	for key, r := range dir {
		want, ok := nodes[key]
		if !ok && (r == miss || r == hit || r.kind() == kindLeaf || r.kind() == kindSkip) {
			continue
		}
		if r != want {
			t.Fatalf("dir[%#04x] = kind %d, index %d, the node at depth 2 is %d", key, r.kind(), r.idx(), want.idx())
		}
	}
}

// The two bits of an octet must lie in one cache line, see liteNode.
func TestLiteFrozenNodeLayout(t *testing.T) {
	t.Parallel()
	if s := unsafe.Sizeof(liteNode{}); s != 80 {
		t.Errorf("sizeof(liteNode) = %d, want 80", s)
	}
	if s := unsafe.Sizeof(liteWord{}); s != 16 {
		t.Errorf("sizeof(liteWord) = %d, want 16", s)
	}
}

// Prefixes that change nothing for Contains are not stored.
func TestLiteFrozenDecided(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                          string
		pfxs                          []string
		nodes, children, leaves, jump int
	}{
		{"below a prefix", []string{"10.0.0.0/7", "10.1.0.0/16", "10.1.2.0/24", "11.1.2.3/32"}, 1, 0, 0, 0},
		{"below a fringe", []string{"10.0.0.0/8", "10.1.0.0/16", "10.2.3.0/24"}, 1, 0, 0, 0},
		{"two halves of a fringe", []string{"10.0.0.0/9", "10.128.0.0/9"}, 1, 0, 0, 0},
		{"two halves below a jump", []string{"10.1.2.0/25", "10.1.2.128/25"}, 1, 1, 1, 0},
		{"a node", []string{"10.1.0.0/16", "10.2.0.0/16"}, 2, 1, 0, 0},
		{"a jump", []string{"10.1.2.0/24", "10.1.3.0/24"}, 2, 1, 0, 1},
		{"default route", []string{"0.0.0.0/0", "10.1.2.0/24", "10.1.3.0/24"}, 1, 0, 0, 0},
	} {
		l := new(Lite)
		for _, s := range tc.pfxs {
			l.Insert(netip.MustParsePrefix(s))
		}
		lf := l.Freeze()
		if len(lf.nodes) != tc.nodes || len(lf.children) != tc.children || len(lf.leaves) != tc.leaves || len(lf.skips) != tc.jump {
			t.Errorf("%s: %d nodes, %d children, %d leaves, %d jumps, want %d, %d, %d, %d", tc.name,
				len(lf.nodes), len(lf.children), len(lf.leaves), len(lf.skips), tc.nodes, tc.children, tc.leaves, tc.jump)
		}
	}
}

func TestLiteFrozenRandom(t *testing.T) {
	t.Parallel()
	for seed := range 300 {
		prng := rand.New(rand.NewPCG(uint64(seed), 78))
		l, tbl := new(Lite), new(Table[int])
		for range 1 + prng.IntN(500) {
			a := random.ClusterAddr(prng, prng.IntN(2) == 0)
			pfx := netip.PrefixFrom(a, prng.IntN(a.BitLen()+1)).Masked()
			l.Insert(pfx)
			tbl.Insert(pfx, 0) // only for probeAddrs
		}
		probes := probeAddrs(prng, tbl, 300)
		checkLiteFrozen(t, "random", l, probes)
		checkLiteFrozen(t, "random, aggregated", l.AggregatePersist(), probes)
	}

	// the public constructor, with the default threshold
	l := new(Lite)
	l.Insert(netip.MustParsePrefix("10.0.0.0/8"))
	lf := l.Freeze()
	if !lf.Contains(netip.MustParseAddr("10.1.2.3")) || lf.Contains(netip.MustParseAddr("11.0.0.0")) {
		t.Fatal("Lite.Freeze: wrong Contains")
	}
}

// Small tables, for the special cases of directPointing, as
// TestFrozenSmall.
func TestLiteFrozenSmall(t *testing.T) {
	t.Parallel()
	n := 5_000
	if testing.Short() {
		n = 500
	}
	for seed := range n {
		prng := rand.New(rand.NewPCG(uint64(seed), 98))
		l, tbl := new(Lite), new(Table[int])
		is4 := prng.IntN(2) == 0
		for range 1 + prng.IntN(6) {
			a := random.ClusterAddr(prng, is4)
			pfx := netip.PrefixFrom(a, prng.IntN(a.BitLen()+1)).Masked()
			l.Insert(pfx)
			tbl.Insert(pfx, 0) // only for probeAddrs
		}
		checkLiteFrozen(t, "small", l, probeAddrs(prng, tbl, 64))
	}
}

// A node is contained as a whole with all 256 octets, not with 255.
func TestLiteFrozenFullNode(t *testing.T) {
	t.Parallel()
	l := new(Lite)
	for o := range 255 {
		l.Insert(netip.PrefixFrom(netip.AddrFrom4([4]byte{10, uint8(o)}), 16))
	}
	last := netip.MustParseAddr("10.255.1.2")

	if lf := l.Freeze(); len(lf.nodes) != 2 || lf.Contains(last) {
		t.Errorf("255 octets: %d nodes, want 2, Contains(%v) %v, want false", len(lf.nodes), last, lf.Contains(last))
	}
	l.Insert(netip.MustParsePrefix("10.255.0.0/16"))
	if lf := l.Freeze(); len(lf.nodes) != 1 || !lf.Contains(last) {
		t.Errorf("256 octets: %d nodes, want 1, Contains(%v) %v, want true", len(lf.nodes), last, lf.Contains(last))
	}
}

func TestLiteFrozenEmpty(t *testing.T) {
	t.Parallel()
	l := new(Lite)
	lf := l.Freeze()
	for _, s := range []string{"0.0.0.0", "10.0.0.1", "::", "2001:db8::1"} {
		if lf.Contains(netip.MustParseAddr(s)) {
			t.Errorf("empty: Contains(%s)", s)
		}
	}

	// one IP version only, and invalid addresses
	l.Insert(netip.MustParsePrefix("0.0.0.0/0"))
	lf = l.Freeze()
	if !lf.Contains(netip.MustParseAddr("1.2.3.4")) {
		t.Error("0.0.0.0/0 does not contain 1.2.3.4")
	}
	for _, a := range []netip.Addr{{}, netip.MustParseAddr("::1"), netip.MustParseAddr("::ffff:1.2.3.4")} {
		if lf.Contains(a) {
			t.Errorf("0.0.0.0/0: Contains(%v)", a)
		}
	}
}

func TestLiteFreezeEmptyAllocs(t *testing.T) {
	if a := testing.AllocsPerRun(5, func() {
		var empty Lite
		_ = empty.Freeze()
	}); a > 0 {
		t.Errorf("Lite.Freeze: %v allocations, want 0", a)
	}
}
