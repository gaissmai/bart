// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"bytes"
	"errors"
	"io"
	"iter"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/gaissmai/bart/internal/tests/oracle"
)

// TestTableAllSorted checks the sorted iteration against the oracle, which
// sorts the prefixes in canonical CIDR order.
// TestTableIteratorsReadRootLate: an iterator made before the table
// changes yields the content at the time it runs, for all iterators of
// Table and Lite.
func TestTableIteratorsReadRootLate(t *testing.T) {
	t.Parallel()
	tbl, lite := new(Table[int]), new(Lite)
	seqs := map[string]iter.Seq2[netip.Prefix, int]{
		"All": tbl.All(), "All4": tbl.All4(), "All6": tbl.All6(),
		"AllSorted": tbl.AllSorted(), "AllSorted4": tbl.AllSorted4(), "AllSorted6": tbl.AllSorted6(),
	}
	liteSeqs := map[string]iter.Seq[netip.Prefix]{
		"All": lite.All(), "All4": lite.All4(), "All6": lite.All6(),
		"AllSorted": lite.AllSorted(), "AllSorted4": lite.AllSorted4(), "AllSorted6": lite.AllSorted6(),
	}

	for _, s := range []string{"10.0.0.0/8", "2001:db8::/32"} {
		tbl.Insert(mpp(s), 1)
		lite.Insert(mpp(s))
	}

	want := map[string]int{"All": 2, "All4": 1, "All6": 1, "AllSorted": 2, "AllSorted4": 1, "AllSorted6": 1}
	for name, seq := range seqs {
		n := 0
		for range seq {
			n++
		}
		if n != want[name] {
			t.Errorf("Table.%s made before the inserts yields %d prefixes, want %d", name, n, want[name])
		}
	}
	for name, seq := range liteSeqs {
		n := 0
		for range seq {
			n++
		}
		if n != want[name] {
			t.Errorf("Lite.%s made before the inserts yields %d prefixes, want %d", name, n, want[name])
		}
	}
}

func TestTableAllSorted(t *testing.T) {
	t.Parallel()
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"tier1", append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)},
		{"tier1-4in6", mapRoutes4in6(tier1.routes4())},
		{"hostpairs-6", hostPairs6()},
	} {
		want, got := oracle.New(nil), new(Table[int])
		for i, pfx := range ds.routes {
			want.Insert(pfx, i)
			got.Insert(pfx, i)
		}

		wantItems, gotItems := want.All(), collect(got.AllSorted())
		if len(gotItems) != len(wantItems) {
			t.Fatalf("%s: %d items, want %d", ds.name, len(gotItems), len(wantItems))
		}
		for i := range wantItems {
			if gotItems[i] != wantItems[i] {
				t.Fatalf("%s: item %d is %v, want %v", ds.name, i, gotItems[i], wantItems[i])
			}
		}
	}

	// early break
	tbl := new(Table[int])
	for i, pfx := range tier1.routes4()[:100] {
		tbl.Insert(pfx, i)
	}
	n := 0
	for range tbl.AllSorted() {
		n++
		if n == 10 {
			break
		}
	}
	if n != 10 {
		t.Fatalf("early break: %d items, want 10", n)
	}
}

func TestTableFprint(t *testing.T) {
	t.Parallel()

	tbl := new(Table[int])
	if got := tbl.String(); got != "" {
		t.Errorf("empty table, got %q, want empty", got)
	}

	for i, s := range []string{
		"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/24", "10.1.3.0/24", "10.1.4.0/22",
		"10.2.0.0/16", "10.2.3.0/24", "192.168.0.0/16", "192.168.1.128/25",
		"2001:db8::1/128", "2001:db8::2/128", "2001:db8:1::/48", "fe80::/10", "2001:db8::/32",
	} {
		tbl.Insert(mpp(s), i)
	}
	want := `IPv4 (10 prefixes)
└─ 0.0.0.0/0 → 0
   ├─ 10.0.0.0/8 → 1
   │  ├─ 10.1.0.0/16 → 2
   │  │  ├─ 10.1.2.0/24 → 3
   │  │  ├─ 10.1.3.0/24 → 4
   │  │  └─ 10.1.4.0/22 → 5
   │  └─ 10.2.0.0/16 → 6
   │     └─ 10.2.3.0/24 → 7
   └─ 192.168.0.0/16 → 8
      └─ 192.168.1.128/25 → 9

IPv6 (5 prefixes)
├─ 2001:db8::/32 → 14
│  ├─ 2001:db8::1/128 → 10
│  ├─ 2001:db8::2/128 → 11
│  └─ 2001:db8:1::/48 → 12
└─ fe80::/10 → 13
`
	if got := tbl.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// no values for an empty struct, singular header, IPv6 only
	e := new(Table[struct{}])
	e.Insert(mpp("2001:db8::/32"), struct{}{})
	want = "IPv6 (1 prefix)\n└─ 2001:db8::/32\n"
	if got := e.String(); got != want {
		t.Errorf("struct{} values, got:\n%s\nwant:\n%s", got, want)
	}

	// line breaks, other control characters and invalid UTF-8 in values
	s := new(Table[string])
	s.Insert(mpp("10.0.0.0/8"), "a\nb")
	want = "IPv4 (1 prefix)\n└─ 10.0.0.0/8 → a\\nb\n"
	if got := s.String(); got != want {
		t.Errorf("line break in value, got:\n%s\nwant:\n%s", got, want)
	}
	s.Insert(mpp("10.0.0.0/8"), "a\r\nb\rc\t\x1b[2Jd\xff")
	want = "IPv4 (1 prefix)\n└─ 10.0.0.0/8 → a\\r\\nb\\rc\\t\\x1b[2Jd\\xff\n"
	if got := s.String(); got != want {
		t.Errorf("control characters and invalid UTF-8 in value, got:\n%s\nwant:\n%s", got, want)
	}

	// the first write error is returned
	errFail := errors.New("write failed")
	if err := tbl.Fprint(failWriter{errFail}); !errors.Is(err, errFail) {
		t.Errorf("Fprint error = %v, want %v", err, errFail)
	}
}

// TestTableFprintStopsAfterError: after a failed write Fprint formats no
// more values and builds no further tree. The values count their String
// calls; the table is large enough for several blocks of output.
func TestTableFprintStopsAfterError(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	tbl := new(Table[countingStringer])
	routes := tier1.routes4()[:20_000] // a few 64 KiB blocks of output
	for _, pfx := range routes {
		tbl.Insert(pfx, countingStringer{&calls})
	}
	tbl.Insert(mpp("2001:db8::/32"), countingStringer{&calls})

	// the header write fails: no value is formatted at all
	if err := tbl.Fprint(failWriter{errors.New("write failed")}); err == nil {
		t.Fatal("header fails: Fprint returned no error")
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("header fails: %d values formatted, want 0", n)
	}

	// the header is written, the first block of the body fails: exactly the
	// values of that block are formatted, not those of the next block and
	// not the IPv6 tree
	calls.Store(0)
	bw := &blockFailWriter{}
	if err := tbl.Fprint(bw); err == nil {
		t.Fatal("body fails: Fprint returned no error")
	}
	if bw.writes != 2 {
		t.Fatalf("body fails: %d writes, want 2: header and first block", bw.writes)
	}
	lines := int64(bytes.Count(bw.rejected, []byte("\n")))
	if n := calls.Load(); n != lines {
		t.Errorf("body fails: %d values formatted, want %d, the lines of the rejected block", n, lines)
	}
	if lines >= int64(len(routes)) {
		t.Fatalf("body fails: the first block has all %d lines, the test needs more blocks", lines)
	}
}

// blockFailWriter accepts the first write, the header, and rejects all
// later ones; it keeps the first rejected block.
type blockFailWriter struct {
	writes   int
	rejected []byte
}

func (b *blockFailWriter) Write(p []byte) (int, error) {
	b.writes++
	if b.writes == 1 {
		return len(p), nil
	}
	if b.rejected == nil {
		b.rejected = bytes.Clone(p)
	}
	return 0, errors.New("write failed")
}

// countingStringer counts how often it is formatted.
type countingStringer struct{ calls *atomic.Int64 }

func (c countingStringer) String() string {
	c.calls.Add(1)
	return "x"
}

type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

var _ io.Writer = failWriter{}

// TestTableTreeLines checks the hierarchy of the tree diagram (depth and
// last child) on the tier1 routing table against the oracle.
//
// In the diagram a prefix hangs below its parent, the longest stored strict
// supernet. So its depth is the number of its stored strict supernets, they
// form the chain of parents up to the top. It is the last child if no later
// prefix in CIDR order has the same parent.
func TestTableTreeLines(t *testing.T) {
	t.Parallel()
	ref, tbl := oracle.New(nil), new(Table[int])
	for i, pfx := range tier1.routes4() {
		ref.Insert(pfx, i)
		tbl.Insert(pfx, i)
	}
	for i, pfx := range tier1.routes6() {
		ref.Insert(pfx, i)
		tbl.Insert(pfx, i)
	}

	type pos struct {
		depth int
		last  bool
	}

	// expected positions of the prefixes of one IP version
	expect := func(is4 bool) map[netip.Prefix]pos {
		m := map[netip.Prefix]pos{}
		lastChild := map[netip.Prefix]netip.Prefix{} // parent -> its last child so far
		for _, e := range ref.All() {
			pfx := e.Pfx
			if pfx.Addr().Is4() != is4 {
				continue
			}
			parent, _ := ref.Parent(pfx)                     // the invalid prefix for the top level
			lastChild[parent] = pfx                          // CIDR order: a later child overwrites
			m[pfx] = pos{depth: len(ref.Supernets(pfx)) - 1} // without pfx itself
		}
		for _, child := range lastChild {
			p := m[child]
			p.last = true
			m[child] = p
		}
		return m
	}

	for _, x := range []struct {
		name string
		want map[netip.Prefix]pos
		got  []treeLine[int]
	}{
		{"IPv4", expect(true), treeLines(tbl.AllSorted4(), tbl.Size4())},
		{"IPv6", expect(false), treeLines(tbl.AllSorted6(), tbl.Size6())},
	} {
		if len(x.got) != len(x.want) {
			t.Fatalf("%s: %d lines, want %d", x.name, len(x.got), len(x.want))
		}
		for _, ln := range x.got {
			if w := x.want[ln.pfx]; w != (pos{ln.depth, ln.last}) {
				t.Fatalf("%s: %v at depth %d last %v, want depth %d last %v",
					x.name, ln.pfx, ln.depth, ln.last, w.depth, w.last)
			}
		}
	}
}
