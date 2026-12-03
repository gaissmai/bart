// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"strings"
	"testing"
)

var (
	mpp = netip.MustParsePrefix
	mpa = netip.MustParseAddr
)

// ---- naive reference model ----

type model map[netip.Prefix]int

func (m model) lookup(ip netip.Addr) (val int, ok bool) {
	best := -1
	for p, v := range m {
		if p.Contains(ip) && p.Bits() > best {
			best, val, ok = p.Bits(), v, true
		}
	}
	return val, ok
}

// ---- structural invariants ----

// checkInvariants verifies placement, skip edges, the node invariant and
// returns the number of stored prefixes.
func checkInvariants[T any](t *testing.T, root *Node[T], is4 bool) int {
	t.Helper()
	maxDepth := 15
	if is4 {
		maxDepth = 3
	}
	count := 0

	var walk func(n *Node[T], d int, base u128, isRoot bool)
	walk = func(n *Node[T], d int, base u128, isRoot bool) {
		where := netip.PrefixFrom(base.addr(is4), d*8)
		if d > maxDepth {
			t.Fatalf("node %v deeper than max depth %d", where, maxDepth)
		}
		if !isRoot && n.entries() < 2 {
			t.Fatalf("node %v has %d entries, invariant needs >= 2", where, n.entries())
		}
		count += n.prefixes.Len()

		for octet, anyKid := range n.children.All() {
			path := base.withOctet(d, octet)
			switch kid := anyKid.(type) {
			case *Node[T]:
				walk(kid, d+1, path.mask(d+1), false)
			case *skip[T]:
				if kid.depth <= d+1 {
					t.Fatalf("skip below %v at %d is no real jump, depth %d", where, octet, kid.depth)
				}
				if kid.base != kid.base.mask(kid.depth) || !kid.base.equalTo(path, d+1) {
					t.Fatalf("skip base %v not on path of %v at %d",
						netip.PrefixFrom(kid.base.addr(is4), kid.depth*8), where, octet)
				}
				walk(kid.node, kid.depth, kid.base, false)
			case *leaf[T]:
				count++
				pfxLen := kid.prefix.Bits()
				if kid.prefix != kid.prefix.Masked() || kid.prefix.Addr().Is4() != is4 ||
					!toU128(kid.prefix.Addr()).equalTo(path, d+1) {
					t.Fatalf("leaf %v misplaced below %v at %d", kid.prefix, where, octet)
				}
				if isFringe(d, pfxLen) || pfxLen>>3 <= d {
					t.Fatalf("leaf %v at depth %d must be a fringe or a table entry", kid.prefix, d)
				}
			case *fringe[T]:
				count++
			default:
				t.Fatalf("unknown child type %T", kid)
			}
		}
	}
	walk(root, 0, u128{}, true)
	return count
}

// dump renders the structure, used to compare shapes.
func dump[T any](root *Node[T], is4 bool) string {
	var sb strings.Builder
	var walk func(n *Node[T], d int, base u128, indent string)
	walk = func(n *Node[T], d int, base u128, indent string) {
		fmt.Fprintf(&sb, "%s%v pfxs=%v", indent, netip.PrefixFrom(base.addr(is4), d*8), n.prefixes.Bits())
		var subs []func()
		for octet, anyKid := range n.children.All() {
			path := base.withOctet(d, octet)
			switch kid := anyKid.(type) {
			case *Node[T]:
				subs = append(subs, func() { walk(kid, d+1, path.mask(d+1), indent+"  ") })
			case *skip[T]:
				subs = append(subs, func() { walk(kid.node, kid.depth, kid.base, indent+"  ~") })
			case *leaf[T]:
				fmt.Fprintf(&sb, " leaf=%v", kid.prefix)
			case *fringe[T]:
				fmt.Fprintf(&sb, " fringe=%v", netip.PrefixFrom(path.addr(is4), (d+1)*8))
			}
		}
		sb.WriteString("\n")
		for _, f := range subs {
			f()
		}
	}
	walk(root, 0, u128{}, "")
	return sb.String()
}

// ---- random generators, clustered to provoke splits and merges ----

func clusterAddr(r *rand.Rand, is4 bool) netip.Addr {
	alpha := []byte{0, 1, 2, 0x80, 0xff}
	if is4 {
		var a [4]byte
		for i := range a {
			a[i] = alpha[r.IntN(len(alpha))]
		}
		return netip.AddrFrom4(a)
	}
	var a [16]byte
	a[0], a[1] = 0x20, 0x01
	for i := 2; i < 16; i++ {
		if r.IntN(4) != 0 {
			a[i] = 0 // mostly zeros: long common paths
		} else {
			a[i] = alpha[r.IntN(len(alpha))]
		}
	}
	return netip.AddrFrom16(a)
}

func randPfx(r *rand.Rand, is4 bool) netip.Prefix {
	a := clusterAddr(r, is4)
	bits := r.IntN(a.BitLen() + 1)
	if r.IntN(3) == 0 { // favor stride aligned and host routes
		bits = min([]int{0, 8, 16, 24, 32, 64, 120, 127, 128}[r.IntN(9)], a.BitLen())
	}
	return netip.PrefixFrom(a, bits).Masked()
}

// ---- tests ----

func TestRandomAgainstModel(t *testing.T) {
	t.Parallel()
	seeds, steps := uint64(40), 3000
	if testing.Short() {
		seeds = 5
	}

	for seed := range seeds {
		r := rand.New(rand.NewPCG(seed, 42))
		roots := [2]*Node[int]{new(Node[int]), new(Node[int])}
		models := [2]model{{}, {}}
		var inserted [2][]netip.Prefix

		for step := range steps {
			v := r.IntN(2)
			is4 := v == 0
			root, m := roots[v], models[v]

			switch {
			case len(inserted[v]) > 0 && r.IntN(3) == 0: // delete existing
				i := r.IntN(len(inserted[v]))
				p := inserted[v][i]
				inserted[v][i] = inserted[v][len(inserted[v])-1]
				inserted[v] = inserted[v][:len(inserted[v])-1]
				if !root.Delete(p) {
					t.Fatalf("seed %d step %d: Delete(%v) not found", seed, step, p)
				}
				delete(m, p)
			case r.IntN(10) == 0: // delete, probably missing
				p := randPfx(r, is4)
				_, want := m[p]
				if got := root.Delete(p); got != want {
					t.Fatalf("seed %d step %d: Delete(%v) = %v, want %v", seed, step, p, got, want)
				}
				delete(m, p)
				if want { // keep the list of inserted prefixes in sync
					for i, q := range inserted[v] {
						if q == p {
							inserted[v] = append(inserted[v][:i], inserted[v][i+1:]...)
							break
						}
					}
				}
			default:
				p := randPfx(r, is4)
				_, want := m[p]
				if !want {
					inserted[v] = append(inserted[v], p)
				}
				if got := root.Insert(p, step); got != want {
					t.Fatalf("seed %d step %d: Insert(%v) exists = %v, want %v", seed, step, p, got, want)
				}
				m[p] = step
			}

			if step%50 != 0 {
				continue
			}
			for i, is4 := range []bool{true, false} {
				if got := checkInvariants(t, roots[i], is4); got != len(models[i]) {
					t.Fatalf("seed %d step %d: counted %d prefixes, want %d", seed, step, got, len(models[i]))
				}
			}
			for range 200 {
				v := r.IntN(2)
				ip := clusterAddr(r, v == 0)
				wantV, wantOK := models[v].lookup(ip)
				gotV, gotOK := roots[v].Lookup(ip)
				if gotOK != wantOK || gotV != wantV {
					t.Fatalf("seed %d step %d: Lookup(%v) = %d,%v, want %d,%v", seed, step, ip, gotV, gotOK, wantV, wantOK)
				}
				if got := roots[v].Contains(ip); got != wantOK {
					t.Fatalf("seed %d step %d: Contains(%v) = %v, want %v", seed, step, ip, got, wantOK)
				}
			}
		}

		// delete everything, the roots must be empty again
		for v := range 2 {
			for p := range models[v] {
				roots[v].Delete(p)
			}
			if !roots[v].IsEmpty() {
				t.Fatalf("seed %d: root not empty after deleting all prefixes", seed)
			}
		}
	}
}

// TestCanonical: the structure depends only on the prefix set.
func TestCanonical(t *testing.T) {
	t.Parallel()
	for seed := range uint64(100) {
		r := rand.New(rand.NewPCG(seed, 99))
		is4 := seed%2 == 0

		var set []netip.Prefix
		seen := map[netip.Prefix]bool{}
		for len(set) < 300 {
			if p := randPfx(r, is4); !seen[p] {
				seen[p] = true
				set = append(set, p)
			}
		}

		ref := new(Node[int])
		for _, p := range set {
			ref.Insert(p, 1)
		}
		want := dump(ref, is4)

		for range 5 {
			// shuffled order plus noise prefixes, deleted again afterwards
			n := new(Node[int])
			var noise []netip.Prefix
			for i, j := range r.Perm(len(set)) {
				n.Insert(set[j], 1)
				if i%3 == 0 {
					if p := randPfx(r, is4); !seen[p] {
						n.Insert(p, 1)
						noise = append(noise, p)
					}
				}
			}
			for _, p := range noise {
				n.Delete(p)
			}
			if got := dump(n, is4); got != want {
				t.Fatalf("seed %d: structure depends on history\nwant:\n%s\ngot:\n%s", seed, want, got)
			}
		}
	}
}

// TestNoChains: the motivating case, two IPv6 host routes that differ only
// in the last octet need a single node, not a chain of 16.
func TestNoChains(t *testing.T) {
	t.Parallel()
	n := new(Node[int])
	n.Insert(mpp("2001:db8::1/128"), 1)
	n.Insert(mpp("2001:db8::2/128"), 2)

	want := "::/0 pfxs=[]\n  ~2001:db8::/120 pfxs=[] fringe=2001:db8::1/128 fringe=2001:db8::2/128\n"
	if got := dump(n, false); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	n.Delete(mpp("2001:db8::2/128"))
	want = "::/0 pfxs=[] leaf=2001:db8::1/128\n"
	if got := dump(n, false); got != want {
		t.Fatalf("after delete got:\n%s\nwant:\n%s", got, want)
	}
}

// TestDocJumpSplit keeps the jump split example in doc.go honest.
func TestDocJumpSplit(t *testing.T) {
	t.Parallel()
	n := new(Node[int])
	n.Insert(mpp("2001:c00::/24"), 1)         // forces a node at depth 2, base 2001::/16
	n.Insert(mpp("2001:db8:1:0:100::/72"), 2) // two prefixes below 2001:db8:1::/64,
	n.Insert(mpp("2001:db8:1:0:200::/72"), 3) // a node at depth 8 behind a jump

	want := "::/0 pfxs=[]\n" +
		"  ~2001::/16 pfxs=[] fringe=2001:c00::/24\n" +
		"  ~  ~2001:db8:1::/64 pfxs=[] fringe=2001:db8:1:0:100::/72 fringe=2001:db8:1:0:200::/72\n"
	if got := dump(n, false); got != want {
		t.Fatalf("before split, got:\n%s\nwant:\n%s", got, want)
	}

	// the jump from depth 2 to depth 8 is split at depth 5, the old skip
	// object hangs below the new node mid
	n.Insert(mpp("2001:db8:9::/64"), 4)
	want = "::/0 pfxs=[]\n" +
		"  ~2001::/16 pfxs=[] fringe=2001:c00::/24\n" +
		"  ~  ~2001:db8::/40 pfxs=[] leaf=2001:db8:9::/64\n" +
		"  ~  ~  ~2001:db8:1::/64 pfxs=[] fringe=2001:db8:1:0:100::/72 fringe=2001:db8:1:0:200::/72\n"
	if got := dump(n, false); got != want {
		t.Fatalf("after split, got:\n%s\nwant:\n%s", got, want)
	}

	// and back: deleting the new prefix merges mid away again
	n.Delete(mpp("2001:db8:9::/64"))
	want = "::/0 pfxs=[]\n" +
		"  ~2001::/16 pfxs=[] fringe=2001:c00::/24\n" +
		"  ~  ~2001:db8:1::/64 pfxs=[] fringe=2001:db8:1:0:100::/72 fringe=2001:db8:1:0:200::/72\n"
	if got := dump(n, false); got != want {
		t.Fatalf("after merge, got:\n%s\nwant:\n%s", got, want)
	}
}

func TestEdgeCases(t *testing.T) {
	t.Parallel()
	n4, n6 := new(Node[int]), new(Node[int])

	n6.Insert(mpp("2001:db8::1/128"), 1)
	n6.Insert(mpp("2001:db8::2/128"), 2)
	if v, _ := n6.Lookup(mpa("2001:db8::2")); v != 2 {
		t.Error("host route")
	}
	if n6.Contains(mpa("2001:db8::3")) {
		t.Error("false positive")
	}

	n4.Insert(mpp("0.0.0.0/0"), 9)
	n6.Insert(mpp("::/0"), 10)
	if v, _ := n6.Lookup(mpa("2001:db8::3")); v != 10 {
		t.Error("default route v6")
	}
	if v, _ := n4.Lookup(mpa("1.2.3.4")); v != 9 {
		t.Error("default route v4")
	}

	// zones are ignored, also on leaf and skip paths
	n6.Insert(mpp("fe80::/10"), 11)
	if v, _ := n6.Lookup(mpa("fe80::1%eth0")); v != 11 {
		t.Error("zone with leaf")
	}
	if !n6.Contains(mpa("2001:db8::2%eth0")) {
		t.Error("zone with skip")
	}

	// invalid ip
	if _, ok := n4.Lookup(netip.Addr{}); ok {
		t.Error("invalid ip lookup")
	}
	if n4.Contains(netip.Addr{}) {
		t.Error("invalid ip contains")
	}

	// /31 and /32
	n4.Insert(mpp("10.0.0.0/32"), 12)
	n4.Insert(mpp("10.0.0.0/31"), 13)
	if v, _ := n4.Lookup(mpa("10.0.0.1")); v != 13 {
		t.Error("/31")
	}
	if v, _ := n4.Lookup(mpa("10.0.0.0")); v != 12 {
		t.Error("/32")
	}

	// update keeps the size
	if !n4.Insert(mpp("10.0.0.0/31"), 14) {
		t.Error("update reported as new")
	}
	if v, _ := n4.Lookup(mpa("10.0.0.1")); v != 14 {
		t.Error("update value")
	}

	checkInvariants(t, n4, true)
	checkInvariants(t, n6, false)
}

func TestU128(t *testing.T) {
	t.Parallel()
	a := toU128(mpa("2001:db8:1:2:3:4:5:6"))
	for d := range 17 {
		hi, lo := masks(d)
		ones := 0
		for _, w := range []uint64{hi, lo} {
			for i := range 64 {
				if w>>i&1 == 1 {
					ones++
				}
			}
		}
		if ones != d*8 {
			t.Fatalf("masks(%d) has %d ones", d, ones)
		}
	}
	if got := a.addr(false); got != mpa("2001:db8:1:2:3:4:5:6") {
		t.Fatalf("roundtrip v6: %v", got)
	}
	if got := toU128(mpa("192.0.2.1")).addr(true); got != mpa("192.0.2.1") {
		t.Fatalf("roundtrip v4: %v", got)
	}
	if got := a.octet(1); got != 0x01 {
		t.Fatalf("octet(1) = %#x", got)
	}
	if got := a.withOctet(15, 0xff).octet(15); got != 0xff {
		t.Fatalf("withOctet = %#x", got)
	}
	if got := commonOctets(a, a); got != 16 {
		t.Fatalf("commonOctets equal = %d", got)
	}
	if got := commonOctets(a, a.withOctet(9, 0xaa)); got != 9 {
		t.Fatalf("commonOctets = %d", got)
	}
}
