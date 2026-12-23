// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"math"
	"math/rand/v2"
	"net/netip"
	"strings"
	"testing"
	"unsafe"

	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/lpm"
	"github.com/gaissmai/bart/internal/tests/random"
)

// newFrozen returns a new empty frozen table, for the tests that call
// freeze directly. Table.Freeze and Lite.Freeze build the same literal
// themselves: a call of newFrozen there would push them over the inlining
// budget, and the allocation could no longer move to the caller's stack.
func newFrozen[T any]() *Frozen[T] {
	return &Frozen[T]{root4: noNode, root6: noNode}
}

// The oracle of all tests is the table itself: a frozen table must give
// the same Lookup and Contains for every address. Every table is frozen
// twice, with direct pointing for every IP version (threshold 0) and
// without (threshold max), so both paths of Frozen.Lookup see the same
// tables, independent of frozenDirMin.

// checkFrozen compares tbl with both frozen copies for every probe.
func checkFrozen(t *testing.T, what string, tbl *Table[int], probes []netip.Addr) {
	t.Helper()
	for _, mode := range []struct {
		name   string
		dirMin int
	}{{"direct pointing", 0}, {"from the root", math.MaxInt}} {
		f := newFrozen[int]()
		tbl.freeze(f, mode.dirMin)

		// the whole structure, not only the probes: the tree of the frozen
		// copy, read from its arrays, is the tree of the table
		if got, want := f.dumpString(), tbl.dumpString(); got != want {
			t.Fatalf("%s, %s: the frozen tree differs from the table:\n%s\nwant:\n%s",
				what, mode.name, got, want)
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

// checkLiteFrozen compares l with both frozen copies for every probe.
func checkLiteFrozen(t *testing.T, what string, l *Lite, probes []netip.Addr) {
	t.Helper()
	for _, mode := range []struct {
		name   string
		dirMin int
	}{{"direct pointing", 0}, {"from the root", math.MaxInt}} {
		lf := &LiteFrozen{frozen: *newFrozen[struct{}]()}
		l.tbl.freeze(&lf.frozen, mode.dirMin)
		if got, want := lf.frozen.dumpString(), l.tbl.dumpString(); got != want {
			t.Fatalf("%s, %s: the frozen tree differs from the lite:\n%s\nwant:\n%s",
				what, mode.name, got, want)
		}
		for _, a := range probes {
			if c1, c2 := l.Contains(a), lf.Contains(a); c1 != c2 {
				t.Fatalf("%s, %s: Contains(%v): lite %v, frozen %v", what, mode.name, a, c1, c2)
			}
		}
	}
}

// TestFrozenDump: the dump with notes, arrays and direct pointing of a
// small table, as an example of the format and to keep the notes right:
// the match above a node, the indices into the arrays.
func TestFrozenDump(t *testing.T) {
	t.Parallel()
	tbl := new(Table[int])
	for i, s := range []string{"10.0.0.0/8", "10.1.0.0/16", "10.2.3.0/24", "10.2.3.128/25", "192.168.0.0/16"} {
		tbl.Insert(mpp(s), i)
	}

	var sb strings.Builder
	tbl.Freeze().dump(&sb, frozenDumpOptions[int]{notes: true, arrays: true})
	want := `IPv4  size 5  nodes 3  skips 1  leaves 1  fringes 1
direct pointing: no, fewer than 1024 prefixes
● 0.0.0.0/0  depth 0  n#0
├─[10] node  10.0.0.0/8  depth 1  n#1
│  │     10.0.0.0/8  v#0
│  ├─[1] fringe  10.1.0.0/16  v#1
│  └─[2] skip 3 ⇒ node  10.2.3.0/24  depth 3  s#0 n#2  above v#0
│           10.2.3.0/24  v#2
│           10.2.3.128/25  v#3
└─[192] leaf  192.168.0.0/16  l#0

arrays  nodes 3 × 112 B  entries 4  values 4  leaves 1  skips 1
n#0  slots [10 192]  slotIdx [0 1 1 1]  npfx 0  prefixes []  pfxIdx [0 0 0 0]  IPv4 root
      slot 10  e#0  node n#1
      slot 192  e#1  leaf l#0
n#1  slots [1 2]  slotIdx [2 4 4 4]  npfx 1  prefixes [1]  pfxIdx [0 1 1 1]
      prefix 1  v#0
      slot 1  e#2  fringe v#1
      slot 2  e#3  skip s#0
n#2  slots []  slotIdx [4 4 4 4]  npfx 2  above v#0  prefixes [1 3]  pfxIdx [2 4 4 4]
      prefix 1  v#2
      prefix 3  v#3
l#0  192.168.0.0/16
s#0  n#2  10.2.3.0/24  depth 3

`
	if got := sb.String(); got != want {
		t.Errorf("dump:\n%s\nwant:\n%s", got, want)
	}

	// direct pointing, forced: the summary and the runs
	sb.Reset()
	f := newFrozen[int]()
	tbl.freeze(f, 0)
	f.dump(&sb, frozenDumpOptions[int]{dir: true, dirRuns: true})
	for _, line := range []string{
		"dir  65536 entries  miss 65024 value 255 node 0 leaf 256 skip 1  fallback set 1",
		"  [10.2]  skip s#0  fallback v#0",
		"  [10.3..10.255]  value v#0  (253 entries)",
		"  [192.0..192.255]  leaf l#0  (256 entries)",
	} {
		if !strings.Contains(sb.String(), line) {
			t.Errorf("direct pointing dump without %q:\n%s", line, sb.String())
		}
	}
}

// The layout promises that a level of the descent reads one cache line:
// the groups of 16 bytes at the start of a node of a multiple of 16 bytes,
// in an array the allocator aligns to 16 at least.
func TestFrozenNodeLayout(t *testing.T) {
	t.Parallel()
	var nd frozenNode
	if got := unsafe.Sizeof(frozenWord{}); got != 16 {
		t.Fatalf("frozenWord is %d bytes, want 16", got)
	}
	if got := unsafe.Offsetof(nd.words); got != 0 {
		t.Fatalf("words at offset %d, want 0", got)
	}
	if got := unsafe.Sizeof(nd); got != 112 {
		t.Fatalf("frozenNode is %d bytes, want 112", got)
	}
	tbl := new(Table[int])
	tbl.Insert(mpp("10.0.0.0/8"), 1)
	tbl.Insert(mpp("10.1.0.0/16"), 2)
	if f := tbl.Freeze(); uintptr(unsafe.Pointer(&f.nodes[0]))%16 != 0 {
		t.Fatal("nodes not aligned to 16 bytes")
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
		{"idx(dirMask)", func() { idx(dirMask) }, false},
		{"idx(dirMask+1)", func() { idx(dirMask + 1) }, true},
		{"idx(-1)", func() { idx(-1) }, true},
		{"run(dirMask, 0)", func() { run(dirMask, 0) }, false},
		{"run(dirMask, 1)", func() { run(dirMask, 1) }, false},
		{"run(dirMask-1, 2)", func() { run(dirMask-1, 2) }, false},
		{"run(dirMask, 2)", func() { run(dirMask, 2) }, true},
		{"run(dirMask-10, 256)", func() { run(dirMask-10, 256) }, true},
	} {
		if got := panics(tc.f); got != tc.want {
			t.Errorf("%s: panics %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The match above every node is the longest prefix of the nodes on its
// path covering the octets of that path, computed here by walking down
// from the root again, independently of freezeNode: below slot o of node
// n, the longest prefix of n covering o, else the match above n.
func TestFrozenAbove(t *testing.T) {
	t.Parallel()
	if kindSkip<<kindShift&idxMask != 0 || idxMask < dirMask {
		t.Fatal("kind overlaps the index, or the index is shorter than in dir")
	}
	for seed := range 50 {
		prng := rand.New(rand.NewPCG(uint64(seed), 79))
		tbl := new(Table[int])
		for range 1 + prng.IntN(2000) {
			a := random.ClusterAddr(prng, prng.IntN(2) == 0)
			tbl.Insert(netip.PrefixFrom(a, prng.IntN(a.BitLen()+1)).Masked(), 0)
		}
		f := tbl.Freeze()

		seen := 0
		var walk func(n, above uint32)
		walk = func(n, above uint32) {
			seen++
			if got := f.nodes[n].above; got != above {
				t.Fatalf("seed %d, node %d: above %d, want %d", seed, n, got, above)
			}
			slots := f.nodes[n].slots()
			for octet := range slots.All() {
				e, _ := f.slot(n, octet)
				want := above
				if top, ok := f.nodes[n].prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octet)]); ok {
					want = f.nodes[n].at(top) + 1
				}
				switch e >> kindShift {
				case kindNode:
					walk(e&idxMask, want)
				case kindSkip:
					walk(f.skips[e&idxMask].node, want)
				}
			}
		}
		for _, root := range []uint32{f.root4, f.root6} {
			if root != noNode {
				walk(root, 0)
			}
		}
		if seen != len(f.nodes) {
			t.Fatalf("seed %d: walked %d nodes, there are %d", seed, seen, len(f.nodes))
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
		if e, ok := f.slot(r.root, r.octet); !ok || e>>kindShift != kindSkip {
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
// aggregates them, and compares both frozen copies of each with them: for the first and last address
// of every prefix, their neighbors, and the addresses of the rest of the
// input, with zones and invalid addresses.
func FuzzFrozen(f *testing.F) {
	for _, seed := range fuzzAggregateSeeds() {
		f.Add(seed)
	}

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

func TestLiteFreezeEmptyAllocs(t *testing.T) {
	if a := testing.AllocsPerRun(5, func() {
		var empty Lite
		_ = empty.Freeze()
	}); a > 0 {
		t.Errorf("Lite.Freeze: %v allocations, want 0", a)
	}
}
