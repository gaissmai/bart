// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"fmt"
	"io"
	"net/netip"
	"strings"

	"github.com/gaissmai/bart/internal/art"
)

// DumpOptions control the output of Dump.
type DumpOptions[T any] struct {
	// Indices shows the ART index of each prefix in a prefix table.
	Indices bool

	// Value formats the values, nil shows no values. Line breaks in the
	// result are written as \n, so every entry stays on one line.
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
	fmt.Fprintf(w, "● %s  depth 0\n", netip.PrefixFrom(U128{}.addr(is4), 0))
	n.dumpRec(w, 0, U128{}, is4, "", opts)
}

// dumpRec writes the prefixes and slots of n at depth d with the given
// base. indent is the tree drawing in front of the entries of n.
func (n *Node[T]) dumpRec(w io.Writer, d int, base U128, is4 bool, indent string, opts DumpOptions[T]) {
	// prefix lines: the vertical line continues if slots follow
	bar := " "
	if n.Children.Len() != 0 {
		bar = "│"
	}
	for _, idx := range n.Prefixes.Bits() {
		octet, relLen := art.IdxToPfx(idx)
		pfx := netip.PrefixFrom(base.withOctet(d, octet).addr(is4), d*8+int(relLen)).Masked()

		var sb strings.Builder
		if opts.Indices {
			fmt.Fprintf(&sb, "[%d] ", idx)
		}
		sb.WriteString(pfx.String())
		writeValue(&sb, n.Prefixes.MustGet(idx), opts)
		fmt.Fprintf(w, "%s%s     %s\n", indent, bar, sb.String())
	}

	// slot lines
	last := n.Children.Len() - 1
	i := 0
	for octet, anyKid := range n.Children.All() {
		connector, childIndent := "├─", indent+"│  "
		if i == last {
			connector, childIndent = "└─", indent+"   "
		}
		i++

		head := fmt.Sprintf("%s%s[%s] ", indent, connector, fmtSlot(is4, octet))
		path := base.withOctet(d, octet)

		switch kid := anyKid.(type) {
		case *Node[T]:
			kidBase := path.mask(d + 1)
			fmt.Fprintf(w, "%snode  %s  depth %d\n", head, netip.PrefixFrom(kidBase.addr(is4), (d+1)*8), d+1)
			kid.dumpRec(w, d+1, kidBase, is4, childIndent, opts)

		case *Skip[T]:
			skipped := make([]uint8, 0, kid.depth-d-1)
			for k := d + 1; k < kid.depth; k++ {
				skipped = append(skipped, kid.base.octet(k))
			}
			fmt.Fprintf(w, "%sskip %s ⇒ node  %s  depth %d\n", head, fmtSkipped(is4, skipped),
				netip.PrefixFrom(kid.base.addr(is4), kid.depth*8), kid.depth)
			kid.node.dumpRec(w, kid.depth, kid.base, is4, childIndent, opts)

		case *Leaf[T]:
			var sb strings.Builder
			sb.WriteString(kid.Prefix.String())
			writeValue(&sb, kid.Value, opts)
			fmt.Fprintf(w, "%sleaf  %s\n", head, sb.String())

		case *Fringe[T]:
			var sb strings.Builder
			sb.WriteString(netip.PrefixFrom(path.addr(is4), (d+1)*8).String())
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
	sb.WriteString(strings.ReplaceAll(opts.Value(val), "\n", `\n`))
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
