// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/gaissmai/bart/internal/tests/random"
)

// newFrozen returns a new empty frozen table, for the tests that call
// freeze directly. Table.Freeze builds the same literal itself: a call of
// newFrozen there would push it over the inlining budget, and the allocation
// could no longer move to the caller's stack.
func newFrozen[T any]() *Frozen[T] {
	return &Frozen[T]{root4: noNode, root6: noNode}
}

// The oracle of all tests is the table itself: a frozen table must give
// the same Lookup and Contains for every address. Every table is frozen
// twice, with direct pointing for every IP version (threshold 0) and
// without (threshold max), so both paths of Frozen.Lookup see the same
// tables, independent of frozenDirMin.

// checkFrozen compares tbl with both frozen copies: Lookup and Contains for
// every probe, and what the arrays contain for the whole address space.
func checkFrozen(t *testing.T, what string, tbl *Table[int], probes []netip.Addr) {
	t.Helper()
	want := lookupRanges(tbl)

	for _, mode := range []struct {
		name   string
		dirMin int
	}{{"direct pointing", 0}, {"from the root", math.MaxInt}} {
		f := newFrozen[int]()
		tbl.freeze(f, mode.dirMin)

		// not only the probes: a table made from the arrays has the longest
		// matches of tbl for every address
		if got := lookupRanges(thaw(t, f)); !slices.Equal(got, want) {
			t.Fatalf("%s, %s: the frozen copy has the longest matches\n%v\nwant:\n%v", what, mode.name, got, want)
		}
		checkFrozenDir(t, tbl, f, f.dir4, f.fallback4, true)
		checkFrozenDir(t, tbl, f, f.dir6, f.fallback6, false)

		// a value per range and leaf, but never more than three per prefix
		if n := len(f.values) + len(f.leaves); n > 3*tbl.Size() {
			t.Fatalf("%s, %s: %d values for %d prefixes", what, mode.name, n, tbl.Size())
		}

		// and Lookup finds them, for the first address of every range
		for _, r := range want {
			if v, ok := f.Lookup(r.first); v != r.val || ok != r.ok || f.Contains(r.first) != r.ok {
				t.Fatalf("%s, %s: %v: Lookup %d,%v, Contains %v, want %d,%v",
					what, mode.name, r.first, v, ok, f.Contains(r.first), r.val, r.ok)
			}
		}

		for _, a := range probes {
			v1, ok1 := tbl.Lookup(a)
			v2, ok2 := f.Lookup(a)
			if v1 != v2 || ok1 != ok2 {
				t.Fatalf("%s, %s: Lookup(%v): table %d,%v, frozen %d,%v",
					what, mode.name, a, v1, ok1, v2, ok2)
			}
			if c1, c2 := tbl.Contains(a), f.Contains(a); c1 != c2 {
				t.Fatalf("%s, %s: Contains(%v): table %v, frozen %v", what, mode.name, a, c1, c2)
			}
		}
	}
}

// lookupRange is a range of addresses with the same result of Lookup, up to
// the first address of the next one.
type lookupRange struct {
	first netip.Addr
	val   int
	ok    bool
}

// lookupRanges returns the results of Lookup for all addresses of both IP
// versions. Between the first address of a prefix and the first one behind
// it no result changes, so these are enough; neighbors with the same result
// are one range. Two tables with the same ranges have the same longest match
// for every address, whatever their prefixes are.
func lookupRanges(tbl *Table[int]) []lookupRange {
	starts := []netip.Addr{netip.IPv4Unspecified(), netip.IPv6Unspecified()}
	for pfx := range tbl.All() {
		starts = append(starts, pfx.Addr())
		if next := lastAddr(pfx).Next(); next.IsValid() {
			starts = append(starts, next)
		}
	}
	slices.SortFunc(starts, netip.Addr.Compare)

	var all []lookupRange
	for _, a := range slices.Compact(starts) {
		val, ok := tbl.Lookup(a)
		if n := len(all); n > 0 && all[n-1].val == val && all[n-1].ok == ok && a != netip.IPv6Unspecified() {
			continue
		}
		all = append(all, lookupRange{a, val, ok})
	}
	return all
}

// thaw returns a table with everything the arrays of f contain, read from
// the root, without direct pointing: a prefix for each leaf and one or more
// for each range with a match. It checks the structure on the way: every
// element of the arrays is used exactly once, the ranges of a node end with
// octet 255, leaves and jumps are below their slot.
func thaw(t *testing.T, f *Frozen[int]) *Table[int] {
	t.Helper()
	tbl := new(Table[int])

	usedNodes, usedChildren := make([]bool, len(f.nodes)), make([]bool, len(f.children))
	usedLeaves, usedSkips := make([]bool, len(f.leaves)), make([]bool, len(f.skips))
	usedValues := make([]bool, len(f.values))
	use := func(what string, used []bool, i uint32) {
		if used[i] {
			t.Fatalf("%s %d is used twice", what, i)
		}
		used[i] = true
	}

	var walk func(n uint32, pfx netip.Prefix)
	walk = func(n uint32, pfx netip.Prefix) {
		use("node", usedNodes, n)
		nd, is4 := &f.nodes[n], pfx.Addr().Is4()

		// the ranges first, a node below overwrites the prefix of its octet
		first := 0
		for octet := range 256 {
			wd := &nd.words[octet>>6]
			if !wd.valueBounds.test(uint8(octet)) {
				continue
			}
			i := wd.valueOffset + wd.valueBounds.rank(uint8(octet))
			use("value", usedValues, i)
			if f.isMatch(i) {
				insertOctets(tbl, pfx, first, octet, f.values[i])
			} else if f.values[i] != 0 {
				t.Fatalf("value %d is %d, but no match", i, f.values[i])
			}
			first = octet + 1
		}
		if first != 256 {
			t.Fatalf("node %d: no value for the octets %d..255", n, first)
		}

		for octet := range 256 {
			wd := &nd.words[octet>>6]
			if !wd.hasChild.test(uint8(octet)) {
				continue
			}
			use("child", usedChildren, wd.childOffset+wd.hasChild.rank(uint8(octet)))
			slot := octetPrefix(pfx, uint8(octet))
			switch child := f.child(n, uint8(octet)); child.kind() {
			case kindNode:
				walk(child.idx(), slot)
			case kindLeaf:
				use("leaf", usedLeaves, child.idx())
				lf := &f.leaves[child.idx()]
				p := lf.prefix(is4)
				if p != p.Masked() || p.Bits() <= slot.Bits() || !slot.Contains(p.Addr()) {
					t.Fatalf("node %d: leaf %v is not below %v", n, p, slot)
				}
				tbl.Insert(p, lf.value)
			case kindSkip:
				use("skip", usedSkips, child.idx())
				sk := &f.skips[child.idx()]
				p := sk.prefix(is4)
				if p != p.Masked() || p.Bits() <= slot.Bits() || !slot.Contains(p.Addr()) {
					t.Fatalf("node %d: jump to %v is not below %v", n, p, slot)
				}
				walk(sk.node, p)
			default:
				t.Fatalf("node %d, octet %d: a child of kind %d", n, octet, child.kind())
			}
		}
	}
	if f.root4 != noNode {
		walk(f.root4, mpp("0.0.0.0/0"))
	}
	if f.root6 != noNode {
		walk(f.root6, mpp("::/0"))
	}

	for _, x := range []struct {
		what string
		used []bool
	}{
		{"node", usedNodes}, {"child", usedChildren}, {"leaf", usedLeaves}, {"skip", usedSkips}, {"value", usedValues},
	} {
		if i := slices.Index(x.used, false); i >= 0 {
			t.Fatalf("%s %d of %d is not used", x.what, i, len(x.used))
		}
	}
	if got, want := len(f.matches), (len(f.values)+63)/64; got != want {
		t.Fatalf("%d words of matches for %d values, want %d", got, len(f.values), want)
	}
	return tbl
}

// insertOctets inserts prefixes for the octets first..last of the node with
// the prefix pfx, as few as possible.
func insertOctets(tbl *Table[int], pfx netip.Prefix, first, last, val int) {
	for first <= last {
		// the largest aligned block of 1<<k octets that starts at first
		k := 0
		for k < 8 && first&(1<<(k+1)-1) == 0 && first+1<<(k+1)-1 <= last {
			k++
		}
		p := octetPrefix(pfx, uint8(first))
		tbl.Insert(netip.PrefixFrom(p.Addr(), p.Bits()-k), val)
		first += 1 << k
	}
}

// checkFrozenDir checks direct pointing of one IP version for every key: where
// a walk from the root through depth 0 and 1 leads to a node, leaf or jump, dir
// has exactly this one, and fallback the longest match of the key; else dir has
// the longest match itself.
func checkFrozenDir(t *testing.T, tbl *Table[int], f *Frozen[int], dir, fallback []ref, is4 bool) {
	t.Helper()
	root, pfx := f.root4, mpp("0.0.0.0/0")
	if !is4 {
		root, pfx = f.root6, mpp("::/0")
	}

	// The longest match of a key changes only at the first key of a prefix and
	// at the first one behind it. Not to look up all keys saves most of the time
	// for the many small tables.
	var changes [1<<16 + 1]bool
	for p := range tbl.All() {
		if p.Bits() <= 16 && p.Addr().Is4() == is4 {
			octets := p.Addr().AsSlice()
			first := int(octets[0])<<8 | int(octets[1])
			changes[first], changes[first+1<<(16-p.Bits())] = true, true
		}
	}

	for key, start := range dir {
		o0, o1 := uint8(key>>8), uint8(key)

		// where the walk leads to, noMatch if it ends
		want := f.child(root, o0)
		switch want.kind() {
		case kindNode:
			want = f.child(want.idx(), o1)
		case kindSkip:
			if sk := &f.skips[want.idx()]; sk.base.Octet(1) != o1 {
				want = noMatch
			} else if sk.depth == 2 {
				want = newRef(kindNode, sk.node)
			}
		}
		if want != noMatch && start != want {
			t.Fatalf("dir[%#04x] is kind %d, index %d, want kind %d, index %d",
				key, start.kind(), start.idx(), want.kind(), want.idx())
		}
		if want == noMatch && start.kind() > kindValue {
			t.Fatalf("dir[%#04x] is kind %d, index %d, but the walk ends", key, start.kind(), start.idx())
		}
		if want.kind() == kindNode {
			continue // the node has the longest match of the key in its values
		}
		if key > 0 && !changes[key] && start == dir[key-1] && fallback[key] == fallback[key-1] {
			continue // the same as for the key before
		}

		match, p := fallback[key], octetPrefix(octetPrefix(pfx, o0), o1)
		if want == noMatch {
			if match != noMatch {
				t.Fatalf("dir[%#04x] is final, but has a fallback", key)
			}
			match = start
		} else if want.kind() == kindLeaf {
			// a leaf up to /16 covers the key itself, the fallback is shorter
			if lf := f.leaves[want.idx()].prefix(is4); lf.Bits() <= 16 && lf.Contains(p.Addr()) {
				p = netip.PrefixFrom(p.Addr(), lf.Bits()-1).Masked()
			}
		}
		v1, ok1 := tbl.LookupPrefix(p)
		if v2, ok2 := f.value(match); v1 != v2 || ok1 != ok2 {
			t.Fatalf("dir[%#04x]: longest match %d,%v, want %d,%v", key, v2, ok2, v1, ok1)
		}
	}
}

// TestFrozenDump: the dump of the example of the guide, without and with
// direct pointing: the nodes with their ranges, the offsets and what the
// entries of dir say.
func TestFrozenDump(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
	for i, s := range []string{
		"10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/23", "10.1.7.0/24",
		"10.5.6.64/26", "10.5.6.128/26", "10.20.30.0/24",
	} {
		tbl.Insert(mpp(s), i+1)
	}

	var sb strings.Builder
	tbl.Freeze().dump(&sb, false)
	want := `nodes 4 × 96 B  children 4  values 11  leaves 1  skips 1

IPv4
n#0  0.0.0.0/0  hasChild [10]  childOffset [0 1 1 1]
     valueBounds [255]  valueOffset [0 0 0 0]
     10       c#0  node n#1
     0-255    v#0  no match
n#1  10.0.0.0/8  hasChild [1 5 20]  childOffset [1 4 4 4]
     valueBounds [255]  valueOffset [1 1 1 1]
     1        c#1  node n#2
     5        c#2  skip s#0  node n#3  10.5.6.0/24
     20       c#3  leaf l#0  10.20.30.0/24  7
     0-255    v#1  1
n#2  10.1.0.0/16  hasChild []  childOffset [4 4 4 4]
     valueBounds [1 3 6 7 255]  valueOffset [2 6 6 6]
     0-1      v#2  2
     2-3      v#3  3
     4-6      v#4  2
     7        v#5  4
     8-255    v#6  2
n#3  10.5.6.0/24  hasChild []  childOffset [4 4 4 4]
     valueBounds [63 127 191 255]  valueOffset [7 8 9 10]
     0-63     v#7  1
     64-127   v#8  5
     128-191  v#9  6
     192-255  v#10  1
`
	if got := sb.String(); got != want {
		t.Errorf("dump:\n%s\nwant:\n%s", got, want)
	}

	sb.Reset()
	f := newFrozen[int]()
	tbl.freeze(f, 0)
	f.dump(&sb, true)
	for _, line := range []string{
		"dir  65536 entries  miss 65280 value 253 node 1 leaf 1 skip 1  fallback set 3",
		"  [10.1]  node n#2  fallback v#1",
		"  [10.2..10.4]  value v#1  (3 entries)",
		"  [10.5]  skip s#0  fallback v#1",
		"  [10.20]  leaf l#0  fallback v#1",
		"  [11.0..255.255]  miss  (62720 entries)",
	} {
		if !strings.Contains(sb.String(), line) {
			t.Errorf("direct pointing dump without %q:\n%s", line, sb.String())
		}
	}
}

// The size of a node is part of the layout: what does not fit into the caches
// is slow, see frozenDirMin and frozenNode.
func TestFrozenNodeLayout(t *testing.T) {
	t.Parallel()
	if got := unsafe.Sizeof(frozenWord{}); got != 24 {
		t.Errorf("frozenWord is %d bytes, want 24", got)
	}
	if got := unsafe.Sizeof(frozenNode{}); got != 96 {
		t.Errorf("frozenNode is %d bytes, want 96", got)
	}
}

// The index checks of Freeze at their limit: a real table of 2^29
// elements in one array is out of reach for a test.
func TestFrozenIdx(t *testing.T) {
	t.Parallel()
	panics := func(f func()) (p bool) {
		defer func() { p = recover() != nil }()
		f()
		return false
	}
	for _, tc := range []struct {
		name string
		f    func()
		want bool
	}{
		{"idx(0)", func() { idx(0) }, false},
		{"idx(idxMask)", func() { idx(idxMask) }, false},
		{"idx(idxMask+1)", func() { idx(idxMask + 1) }, true},
		{"idx(-1)", func() { idx(-1) }, true},
		{"run(idxMask, 0)", func() { run(idxMask, 0) }, false},
		{"run(idxMask, 1)", func() { run(idxMask, 1) }, false},
		{"run(idxMask-1, 2)", func() { run(idxMask-1, 2) }, false},
		{"run(idxMask, 2)", func() { run(idxMask, 2) }, true},
		{"run(idxMask-10, 256)", func() { run(idxMask-10, 256) }, true},
	} {
		if got := panics(tc.f); got != tc.want {
			t.Errorf("%s: panics %v, want %v", tc.name, got, tc.want)
		}
	}

	// kind and index of a ref do not overlap
	for k := kindMiss; k <= kindSkip; k++ {
		if r := newRef(k, idxMask); r.kind() != k || r.idx() != idxMask {
			t.Errorf("newRef(%d, idxMask): kind %d, index %d", k, r.kind(), r.idx())
		}
	}
}

// The synthetic chains of the benchmarks: deep paths, prefixes beside the
// path on every level but none covering it, a match only at the end or
// none.
func TestFrozenChain(t *testing.T) {
	t.Parallel()
	for _, is4 := range []bool{true, false} {
		for _, match := range []bool{true, false} {
			routes, probe := chain(is4, match)
			tbl := new(Table[int])
			for i, pfx := range routes {
				tbl.Insert(pfx, i)
			}
			prng := rand.New(rand.NewPCG(1, 80))
			checkFrozen(t, "chain", tbl, append(probeAddrs(prng, tbl, 300), probe))
		}
	}
}

// A default route and a jump from the root: a lookup that finds nothing
// below the jump, or whose address is not below it, must end with the
// default route. With direct pointing it comes from fallback[key] or a
// final dir entry, without from the match above the target of the jump.
func TestFrozenDefaultRootSkip(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
	for i, s := range []string{
		"0.0.0.0/0", "::/0",
		// below 10.1.2.0/24 and 2001:db8:1:2::/64: a jump from the root
		"10.1.2.0/28", "10.1.2.128/25",
		"2001:db8:1:2:3::/80", "2001:db8:1:2:4::/80",
	} {
		tbl.Insert(netip.MustParsePrefix(s), i)
	}
	// the value expected, the index of the prefix above: 0 and 1 are the
	// default routes
	cases := []struct {
		addr string
		want int
	}{
		{"10.1.2.5", 2}, {"10.1.2.200", 3}, // below the jump, a match there
		{"10.1.2.64", 0},                 // below the jump, no match there
		{"10.1.3.1", 0}, {"10.1.9.9", 0}, // first two octets fit, the jump not
		{"10.2.0.1", 0}, // second octet differs from the jump base
		{"11.0.0.1", 0}, // no jump at all
		{"2001:db8:1:2:3::1", 4}, {"2001:db8:1:2:5::1", 1},
		{"2001:db8:1:3::1", 1}, {"2001:db9::1", 1},
	}
	// the test is only meaningful with the jumps in the root slots 10 and
	// 0x20, assert them
	f := tbl.Freeze()
	for _, r := range []struct {
		root  uint32
		octet uint8
	}{{f.root4, 10}, {f.root6, 0x20}} {
		if f.child(r.root, r.octet).kind() != kindSkip {
			t.Fatalf("root slot %d: no jump", r.octet)
		}
	}

	var probes []netip.Addr
	for _, mode := range []int{0, math.MaxInt} {
		f := newFrozen[int]()
		tbl.freeze(f, mode)
		for _, tc := range cases {
			a := netip.MustParseAddr(tc.addr)
			if got, ok := f.Lookup(a); !ok || got != tc.want {
				t.Errorf("dirMin %d, Lookup(%s) = %d, %v, want %d", mode, tc.addr, got, ok, tc.want)
			}
		}
	}
	for _, tc := range cases {
		probes = append(probes, netip.MustParseAddr(tc.addr))
	}
	checkFrozen(t, "default route and root jump", tbl, probes)
}

func TestFrozenEmpty(t *testing.T) {
	t.Parallel()
	var empty Table[int]
	f := empty.Freeze()
	for _, s := range []string{"1.2.3.4", "::1", "fe80::1%eth0"} {
		if _, ok := f.Lookup(netip.MustParseAddr(s)); ok {
			t.Fatalf("empty frozen table: Lookup(%s) matches", s)
		}
	}
	if f.Contains(netip.Addr{}) {
		t.Fatal("empty frozen table: the invalid address matches")
	}

	// only one IP version: the other one is empty
	tbl := new(Table[int])
	tbl.Insert(netip.MustParsePrefix("0.0.0.0/0"), 1)
	checkFrozen(t, "IPv4 only", tbl, []netip.Addr{
		netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("::"), {},
	})
}

// The frozen table shares nothing with the table: changing the table later
// must not change it.
func TestFrozenIndependent(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
	tbl.Insert(netip.MustParsePrefix("10.0.0.0/8"), 1)
	f := tbl.Freeze()

	tbl.Insert(netip.MustParsePrefix("10.1.0.0/16"), 2)
	tbl.Delete(netip.MustParsePrefix("10.0.0.0/8"))

	if v, ok := f.Lookup(netip.MustParseAddr("10.1.2.3")); v != 1 || !ok {
		t.Fatalf("frozen table changed with the table: %d,%v, want 1,true", v, ok)
	}
}

func TestFrozenRandom(t *testing.T) {
	t.Parallel()
	for seed := range 300 {
		prng := rand.New(rand.NewPCG(uint64(seed), 77))
		tbl := new(Table[int])
		for range 1 + prng.IntN(500) {
			a := random.ClusterAddr(prng, prng.IntN(2) == 0)
			tbl.Insert(netip.PrefixFrom(a, prng.IntN(a.BitLen()+1)).Masked(), prng.IntN(1000))
		}
		checkFrozen(t, "random", tbl, probeAddrs(prng, tbl, 300))
		checkFrozen(t, "random, aggregated", tbl.AggregatePersist(), probeAddrs(prng, tbl, 300))
	}
}

// TestFrozenSmall: tables of 1 to 6 prefixes of any length. There the
// direct pointing meets leaves, fringes and jumps in the root and at depth
// 1, the special cases of directPointing.
func TestFrozenSmall(t *testing.T) {
	t.Parallel()
	n := 5_000
	if testing.Short() {
		n = 500
	}
	for seed := range n {
		prng := rand.New(rand.NewPCG(uint64(seed), 99))
		tbl := new(Table[int])
		is4 := prng.IntN(2) == 0
		for range 1 + prng.IntN(6) {
			a := random.ClusterAddr(prng, is4)
			tbl.Insert(netip.PrefixFrom(a, prng.IntN(a.BitLen()+1)).Masked(), prng.IntN(3))
		}
		checkFrozen(t, "small", tbl, probeAddrs(prng, tbl, 64))
	}
}

func TestFrozenTier1(t *testing.T) {
	if testing.Short() {
		t.Skip("the full table is slow")
	}
	t.Parallel()
	tbl := new(Table[int])
	for i, pfx := range append(tier1.routes4(), tier1.routes6()...) {
		tbl.Insert(pfx, i%251)
	}
	prng := rand.New(rand.NewPCG(1, 1))
	probes := probeAddrs(prng, tbl, 100_000)
	probes = append(probes, netip.MustParseAddr("fe80::1%eth0"), netip.Addr{})
	checkFrozen(t, "tier1", tbl, probes)

	l := new(Lite)
	for pfx := range tbl.All() {
		l.Insert(pfx)
	}
	checkLiteFrozen(t, "tier1", l, probes)
}

// FuzzFrozen builds a table and a Lite from the fuzz input, optionally
// aggregates them, and compares both frozen copies of each with them: for
// the first and last address of every prefix, their neighbors, the first
// address with another first or second octet, for direct pointing, and the
// addresses of the rest of the input, with zones and invalid addresses.
func FuzzFrozen(f *testing.F) {
	for _, seed := range fuzzAggregateSeeds() {
		f.Add(seed)
	}
	b := func(v ...byte) []byte { return v }
	f.Add(seed(b(1), b(9), // raw: jumps from the root and from below, leaves
		encPfx("10.1.2.0/24"), b(0), // jump to depth 2
		encPfx("10.1.3.0/24"), b(1),
		encPfx("20.1.2.0/25"), b(0), // jump to depth 3, two halves
		encPfx("20.1.2.128/25"), b(1),
		encPfx("30.1.2.3/32"), b(0), // leaf
		encPfx("2001:db8:1::/48"), b(0),
		encPfx("2001:db8:2::/48"), b(1),
		encPfx("2001:db8:1:1::/64"), b(2),
		encPfx("2001:db8:2:2::1/128"), b(2),
	))

	f.Fuzz(func(t *testing.T, data []byte) {
		in := newFuzzInput(data)

		cnt, ok := in.next()
		if !ok {
			return
		}
		tbl, l := new(Table[int]), new(Lite)
		for range int(cnt % 64) {
			pfx, ok := in.prefix()
			if !ok {
				return
			}
			vb, ok := in.next()
			if !ok {
				return
			}
			tbl.Insert(pfx, int(vb%3))
			l.Insert(pfx)
		}
		if cnt&0x80 != 0 {
			tbl = tbl.AggregatePersist()
			l = l.AggregatePersist()
		}

		var probes []netip.Addr
		for pfx := range tbl.All() {
			first, last := pfx.Masked().Addr(), lastAddr(pfx)
			probes = append(probes, first, last, first.Prev(), last.Next())
			for i := range 2 {
				octets := first.AsSlice()
				octets[i]++
				other, _ := netip.AddrFromSlice(octets)
				probes = append(probes, other)
			}
		}
		for {
			a, ok := in.addr()
			if !ok {
				break
			}
			probes = append(probes, a)
		}
		checkFrozen(t, "fuzz", tbl, probes)
		checkLiteFrozen(t, "fuzz", l, probes)
	})
}

func TestTableFreezeEmptyAllocs(t *testing.T) {
	if a := testing.AllocsPerRun(5, func() {
		var empty Table[int]
		_ = empty.Freeze()
	}); a > 0 {
		t.Errorf("Table.Freeze: %v allocations, want 0", a)
	}
}
