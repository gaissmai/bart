// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"errors"
	"fmt"
	"io"
	"iter"
	"net/netip"
	"strings"

	"github.com/gaissmai/bart/internal/value"
)

// errNilWriter is returned by Fprint for a nil writer.
var errNilWriter = errors.New("bart: Fprint: nil writer")

// Fprint writes a hierarchical tree of the prefixes to w: every prefix
// below its closest supernet, siblings in canonical CIDR order. IPv4 and
// IPv6 each get a header with the prefix count, an empty IP version is left
// out. Values are written after an arrow, unless T is an empty struct.
// Characters in a value that aren't printable are escaped as in a Go
// string literal, e.g. \r, \n, \t, \x1b, so that a value stays on its line
// and can't send escape sequences to a terminal; printable characters,
// also outside ASCII, are written as they are.
//
//	IPv4 (10 prefixes)
//	└─ 0.0.0.0/0 → 0
//	   ├─ 10.0.0.0/8 → 1
//	   │  ├─ 10.1.0.0/16 → 2
//	   │  │  ├─ 10.1.2.0/24 → 3
//	   │  │  ├─ 10.1.3.0/24 → 4
//	   │  │  └─ 10.1.4.0/22 → 5
//	   │  └─ 10.2.0.0/16 → 6
//	   │     └─ 10.2.3.0/24 → 7
//	   └─ 192.168.0.0/16 → 8
//	      └─ 192.168.1.128/25 → 9
//
//	IPv6 (2 prefixes)
//	├─ 2001:db8::/32 → 10
//	└─ fe80::/10 → 11
//
// Fprint returns the first error of w, and an error for a nil w.
//
// The table must not be modified while Fprint runs, as during any
// iteration: neither by another goroutine nor from w or from the
// formatting of a value, e.g. its String method. The header counts and
// the trees are read one after the other, an in place update in between
// would make them disagree or break the walk. Persistent updates, which
// leave t unchanged, are fine.
func (t *Table[T]) Fprint(w io.Writer) error {
	if w == nil {
		return errNilWriter
	}
	ew := &errWriter{w: w}
	sep := ""
	for _, x := range []struct {
		name string
		size int
		seq  iter.Seq2[netip.Prefix, T]
	}{{"IPv4", t.size4, t.AllSorted4()}, {"IPv6", t.size6, t.AllSorted6()}} {
		if x.size == 0 {
			continue
		}
		if ew.err != nil {
			break // w failed, don't build the next tree
		}
		noun := "prefixes"
		if x.size == 1 {
			noun = "prefix"
		}
		fmt.Fprintf(ew, "%s%s (%d %s)\n", sep, x.name, x.size, noun)
		if ew.err != nil {
			break // the header failed, don't build the tree
		}
		fprintTree(ew, x.seq, x.size)
		sep = "\n"
	}
	return ew.err
}

// String returns the output of Fprint, see there, also for the rule that
// the table must not be modified meanwhile.
func (t *Table[T]) String() string {
	var sb strings.Builder
	_ = t.Fprint(&sb) // a strings.Builder never fails
	return sb.String()
}

// treeLine is one prefix of the hierarchical tree.
type treeLine[T any] struct {
	pfx   netip.Prefix
	val   T
	depth int  // number of supernets
	last  bool // last child of its supernet
}

// fprintTree writes the prefixes of seq, which must be in canonical CIDR
// order, as hierarchical tree to w. size is a capacity hint.
func fprintTree[T any](w io.Writer, seq iter.Seq2[netip.Prefix, T], size int) {
	lines := treeLines(seq, size)

	printValues := !value.IsEmptyStruct[T]()

	// Lines are appended to buf, which is written to w in blocks. The
	// padding is built from the last flags of the supernets, one segment
	// per level; padEnd[d] is the length of the padding in front of a
	// prefix at depth d.
	const flushSize = 64 << 10
	buf := make([]byte, 0, flushSize+1024)
	var pad []byte
	padEnd := []int{0}

	for _, ln := range lines {
		pad = pad[:padEnd[ln.depth]]
		padEnd = padEnd[:ln.depth+1]

		buf = append(buf, pad...)
		if ln.last {
			buf = append(buf, "└─ "...)
		} else {
			buf = append(buf, "├─ "...)
		}
		buf = ln.pfx.AppendTo(buf)

		if printValues {
			buf = append(buf, " → "...)
			start := len(buf)
			buf = fmt.Append(buf, ln.val)
			// characters that aren't printable are escaped: a line break
			// would break the tree, a terminal escape sequence change the
			// terminal, see value.AppendEscaped
			if !value.IsPrintable(buf[start:]) {
				escaped := value.AppendEscaped(nil, buf[start:])
				buf = append(buf[:start], escaped...)
			}
		}
		buf = append(buf, '\n')

		if len(buf) >= flushSize {
			if _, err := w.Write(buf); err != nil {
				return // the errWriter keeps the error for Fprint
			}
			buf = buf[:0]
		}

		// the segment for the subnets of this prefix
		if ln.last {
			pad = append(pad, "   "...)
		} else {
			pad = append(pad, "│  "...)
		}
		padEnd = append(padEnd, len(pad))
	}
	_, _ = w.Write(buf)
}

// treeLines returns the prefixes of seq, which must be in canonical CIDR
// order, with their depth and last flag in the hierarchical tree. size is a
// capacity hint.
//
// In canonical order every supernet comes before its subnets, so one pass
// with a stack of the open supernets gives each prefix its depth: pop what
// doesn't contain the current prefix, the stack height is the depth.
//
// Whether a prefix is the last child of its supernet, and gets the glyph
// └─ instead of ├─, is only known after its whole subtree. A backward pass
// fills it in: walking backwards, a prefix is last if no sibling at its
// depth followed; every prefix ends the sibling runs of all deeper levels.
func treeLines[T any](seq iter.Seq2[netip.Prefix, T], size int) []treeLine[T] {
	lines := make([]treeLine[T], 0, size)
	var stack []netip.Prefix

	for pfx, val := range seq {
		for len(stack) > 0 && !covers(stack[len(stack)-1], pfx) {
			stack = stack[:len(stack)-1]
		}
		lines = append(lines, treeLine[T]{pfx: pfx, val: val, depth: len(stack)})
		stack = append(stack, pfx)
	}

	// backward pass for the last flags, depth is at most 128;
	// maxDepth is the deepest level that may still be marked
	var siblingFollows [129]bool
	maxDepth := 0
	for i := len(lines) - 1; i >= 0; i-- {
		d := lines[i].depth
		lines[i].last = !siblingFollows[d]
		for j := d + 1; j <= maxDepth; j++ {
			siblingFollows[j] = false
		}
		siblingFollows[d] = true
		maxDepth = d
	}

	return lines
}

// covers reports whether the supernet super contains pfx.
func covers(super, pfx netip.Prefix) bool {
	return super.Bits() <= pfx.Bits() && super.Contains(pfx.Addr())
}

// errWriter remembers the first write error and drops all later writes.
type errWriter struct {
	w   io.Writer
	err error
}

func (ew *errWriter) Write(p []byte) (int, error) {
	if ew.err != nil {
		return 0, ew.err
	}
	n, err := ew.w.Write(p)
	ew.err = err
	return n, err
}
