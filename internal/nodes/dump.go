// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"fmt"
	"io"
	"strings"

	"github.com/gaissmai/bart/internal/value"
)

// DumpOptions control the output of Dump.
type DumpOptions[T any] struct {
	// Indices shows the ART index of each prefix in a prefix table.
	Indices bool

	// Value formats the values, nil shows no values. Characters in the
	// result that aren't printable are escaped, see value.AppendEscaped,
	// so every entry stays on one line.
	// SprintValue is the plain fmt.Sprint formatter.
	Value func(T) string
}

// SprintValue formats a value with fmt.Sprint, for DumpOptions.Value.
func SprintValue[T any](v T) string {
	return fmt.Sprint(v)
}

// Dump writes the trie below the root n as a tree, one entry per line,
// for debugging. is4 selects the address family for the output.
//
// Example, IPv6 with values:
//
//	● ::/0  depth 0
//	├─[0x20] skip 01:0d:b8:00 ⇒ node  2001:db8::/40  depth 5
//	│  ├─[0x00] skip 00:00:00:00:00:00:00:00:00 ⇒ node  2001:db8::/120  depth 15
//	│  │  ├─[0x01] fringe  2001:db8::1/128 → 10
//	│  │  └─[0x02] fringe  2001:db8::2/128 → 11
//	│  └─[0x01] fringe  2001:db8:1::/48 → 12
//	└─[0xfe] leaf  fe80::/10 → 13
//
// A node line shows the base prefix and the depth of the node. Below it,
// indented without connector, follow the prefixes of its prefix table,
// then its occupied slots in octet order: [octet] and the kind of entry.
// A skip shows the skipped octets and its target node on one line, the
// entries of the target node follow one level deeper. Octets are decimal
// for IPv4 and hexadecimal for IPv6.
//
// A nil root writes nothing.
func (n *Node[T]) Dump(w io.Writer, is4 bool, opts DumpOptions[T]) {
	if n == nil {
		return
	}
	fmt.Fprintf(w, "● %s  depth 0\n", basePrefix(U128{}, 0, is4))
	n.dumpRec(w, 0, U128{}, is4, "", opts)
}

// dumpRec writes the prefixes and slots of n at depth d with the given
// base. indent is the tree drawing in front of the entries of n: one
// segment per ancestor, "│  " if that ancestor has more slots below,
// "   " if not.
func (n *Node[T]) dumpRec(w io.Writer, d int, base U128, is4 bool, indent string, opts DumpOptions[T]) {
	// ---- the prefixes of the prefix table ----
	//
	// They have no connector of their own. The vertical line in front of
	// them continues only if slots follow below, otherwise it would end
	// in nothing.
	bar := " "
	if n.Children.Len() != 0 {
		bar = "│"
	}
	for idx := range n.Prefixes.BitSet256.All() {
		var sb strings.Builder
		if opts.Indices {
			fmt.Fprintf(&sb, "[%d] ", idx)
		}
		sb.WriteString(tablePrefix(base, d, idx, is4).String())
		writeValue(&sb, n.Prefixes.MustGet(idx), opts)
		fmt.Fprintf(w, "%s%s     %s\n", indent, bar, sb.String())
	}

	// ---- the slots, in octet order ----
	last := n.Children.Len() - 1
	i := 0
	for octet, anyKid := range n.Children.All() {
		// The last slot gets the corner and no vertical line for its
		// subtree, all others the tee and a continuing line.
		connector, childIndent := "├─", indent+"│  "
		if i == last {
			connector, childIndent = "└─", indent+"   "
		}
		i++

		// common start of the slot line, e.g. "│  ├─[0x20] "
		head := fmt.Sprintf("%s%s[%s] ", indent, connector, fmtSlot(is4, octet))

		switch kid := anyKid.(type) {
		case *Node[T]:
			// plain edge: the kid is at depth d+1, its base is our base
			// plus the slot octet
			kidBase := base.withOctet(d, octet).mask(d + 1)
			fmt.Fprintf(w, "%snode  %s  depth %d\n", head, basePrefix(kidBase, d+1, is4), d+1)
			kid.dumpRec(w, d+1, kidBase, is4, childIndent, opts)

		case *Skip[T]:
			// The skipped octets are those between the slot octet at depth
			// d and the target at kid.depth, taken from the skip base.
			skipped := make([]uint8, 0, kid.depth-d-1)
			for k := d + 1; k < kid.depth; k++ {
				skipped = append(skipped, kid.base.octet(k))
			}
			fmt.Fprintf(w, "%sskip %s ⇒ node  %s  depth %d\n", head, fmtSkipped(is4, skipped),
				basePrefix(kid.base, kid.depth, is4), kid.depth)
			kid.node.dumpRec(w, kid.depth, kid.base, is4, childIndent, opts)

		case *Leaf[T]:
			// a leaf stores its full prefix
			var sb strings.Builder
			sb.WriteString(kid.Prefix().String())
			writeValue(&sb, kid.Value, opts)
			fmt.Fprintf(w, "%sleaf  %s\n", head, sb.String())

		case *Fringe[T]:
			// a fringe stores only the value, the prefix follows from the slot
			var sb strings.Builder
			sb.WriteString(fringePrefix(base, d, octet, is4).String())
			writeValue(&sb, kid.Value, opts)
			fmt.Fprintf(w, "%sfringe  %s\n", head, sb.String())

		default:
			panic("logic error, wrong node type")
		}
	}
}

// writeValue appends " → value" if values are requested.
func writeValue[T any](sb *strings.Builder, val T, opts DumpOptions[T]) {
	if opts.Value == nil {
		return
	}
	sb.WriteString(" → ")
	// as in Table.Fprint: characters that aren't printable are escaped
	sb.Write(value.AppendEscaped(nil, []byte(opts.Value(val))))
}

// fmtSlot formats a slot octet: decimal for IPv4, 0x hex for IPv6.
func fmtSlot(is4 bool, octet uint8) string {
	if is4 {
		return fmt.Sprintf("%d", octet)
	}
	return fmt.Sprintf("0x%02x", octet)
}

// fmtSkipped formats the octets skipped by a jump: decimal and dot
// separated for IPv4, two digit hex and colon separated for IPv6.
func fmtSkipped(is4 bool, octets []uint8) string {
	parts := make([]string, len(octets))
	for i, o := range octets {
		if is4 {
			parts[i] = fmt.Sprintf("%d", o)
		} else {
			parts[i] = fmt.Sprintf("%02x", o)
		}
	}
	if is4 {
		return strings.Join(parts, ".")
	}
	return strings.Join(parts, ":")
}
