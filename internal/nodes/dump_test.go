// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"strings"
	"testing"
)

func dumpToString[T any](n *Node[T], is4 bool, opts DumpOptions[T]) string {
	var sb strings.Builder
	n.Dump(&sb, is4, opts)
	return sb.String()
}

func TestDumpIPv6(t *testing.T) {
	t.Parallel()
	n := new(Node[int])
	n.Insert(mpp("2001:db8::1/128"), 10)
	n.Insert(mpp("2001:db8::2/128"), 11)
	n.Insert(mpp("2001:db8:1::/48"), 12)
	n.Insert(mpp("fe80::/10"), 13)

	want := `● ::/0  depth 0
├─[0x20] skip 01:0d:b8:00 ⇒ node  2001:db8::/40  depth 5
│  ├─[0x00] skip 00:00:00:00:00:00:00:00:00 ⇒ node  2001:db8::/120  depth 15
│  │  ├─[0x01] fringe  2001:db8::1/128
│  │  └─[0x02] fringe  2001:db8::2/128
│  └─[0x01] fringe  2001:db8:1::/48
└─[0xfe] leaf  fe80::/10
`
	if got := dumpToString(n, false, DumpOptions[int]{}); got != want {
		t.Errorf("default options, got:\n%s\nwant:\n%s", got, want)
	}

	want = `● ::/0  depth 0
├─[0x20] skip 01:0d:b8:00 ⇒ node  2001:db8::/40  depth 5
│  ├─[0x00] skip 00:00:00:00:00:00:00:00:00 ⇒ node  2001:db8::/120  depth 15
│  │  ├─[0x01] fringe  2001:db8::1/128 → 10
│  │  └─[0x02] fringe  2001:db8::2/128 → 11
│  └─[0x01] fringe  2001:db8:1::/48 → 12
└─[0xfe] leaf  fe80::/10 → 13
`
	if got := dumpToString(n, false, DumpOptions[int]{Value: SprintValue[int]}); got != want {
		t.Errorf("with values, got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDumpIPv4(t *testing.T) {
	t.Parallel()
	n := new(Node[int])
	for i, s := range []string{
		"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/24", "10.1.3.0/24", "10.1.4.0/22",
		"10.2.0.0/16", "10.2.3.0/24", "192.168.0.0/16", "192.168.1.128/25",
	} {
		n.Insert(mpp(s), i)
	}

	want := `● 0.0.0.0/0  depth 0
│     [1] 0.0.0.0/0 → 0
├─[10] node  10.0.0.0/8  depth 1
│  │     [1] 10.0.0.0/8 → 1
│  ├─[1] node  10.1.0.0/16  depth 2
│  │  │     [1] 10.1.0.0/16 → 2
│  │  │     [65] 10.1.4.0/22 → 5
│  │  ├─[2] fringe  10.1.2.0/24 → 3
│  │  └─[3] fringe  10.1.3.0/24 → 4
│  └─[2] node  10.2.0.0/16  depth 2
│     │     [1] 10.2.0.0/16 → 6
│     └─[3] fringe  10.2.3.0/24 → 7
└─[192] skip 168 ⇒ node  192.168.0.0/16  depth 2
   │     [1] 192.168.0.0/16 → 8
   └─[1] leaf  192.168.1.128/25 → 9
`
	if got := dumpToString(n, true, DumpOptions[int]{Indices: true, Value: SprintValue[int]}); got != want {
		t.Errorf("indices and values, got:\n%s\nwant:\n%s", got, want)
	}
}

// TestDumpDetails covers a jump over a single IPv6 octet, a prefix table
// without slots below, characters in values that aren't printable and a
// nil root.
func TestDumpDetails(t *testing.T) {
	t.Parallel()

	n := new(Node[string])
	n.Insert(mpp("2001:db8::/32"), "a\r\n\x1bb") // node at depth 2 with a fringe ...
	n.Insert(mpp("2001:c00::/24"), "c")          // ... reached by a jump over one octet
	n.Insert(mpp("2001:db9::/33"), "d")          // leaf beside the fringe

	want := `● ::/0  depth 0
└─[0x20] skip 01 ⇒ node  2001::/16  depth 2
   ├─[0x0c] fringe  2001:c00::/24 → c
   └─[0x0d] node  2001:d00::/24  depth 3
      ├─[0xb8] fringe  2001:db8::/32 → a\r\n\x1bb
      └─[0xb9] leaf  2001:db9::/33 → d
`
	if got := dumpToString(n, false, DumpOptions[string]{Value: SprintValue[string]}); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// a node with prefixes only: no vertical line in front of them
	n4 := new(Node[int])
	n4.Insert(mpp("10.1.4.0/22"), 1)
	n4.Insert(mpp("10.1.8.0/22"), 2)
	want = `● 0.0.0.0/0  depth 0
└─[10] skip 1 ⇒ node  10.1.0.0/16  depth 2
         10.1.4.0/22
         10.1.8.0/22
`
	if got := dumpToString(n4, true, DumpOptions[int]{}); got != want {
		t.Errorf("prefixes only, got:\n%s\nwant:\n%s", got, want)
	}

	var nilRoot *Node[int]
	if got := dumpToString(nilRoot, true, DumpOptions[int]{}); got != "" {
		t.Errorf("nil root, got %q, want empty", got)
	}
}
