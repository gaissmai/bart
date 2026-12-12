// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"fmt"
	"io"
	"net/netip"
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
	DumpTree[T](w, nodeView[T]{n}, "", is4, opts)
}

// DumpView is a node of a trie in another layout, for DumpTree: the
// frozen table dumps its flat arrays in the format of Dump, with a note at
// the end of each line, e.g. the index of the entry in its array.
type DumpView[T any] interface {
	// DumpPrefixes yields the prefix table of the node, by ART index in
	// ascending order.
	DumpPrefixes(yield func(DumpPrefix[T]) bool)

	// DumpSlots yields the occupied slots of the node in octet order.
	DumpSlots(yield func(DumpSlot[T]) bool)
}

// DumpPrefix is a prefix of the prefix table of a DumpView.
type DumpPrefix[T any] struct {
	Idx   uint8 // ART index
	Value T
	Note  string // written at the end of the line, if not empty
}

// DumpKind is the kind of entry in a slot, for DumpSlot.
type DumpKind uint8

// The kinds of DumpSlot.
const (
	DumpNode DumpKind = iota
	DumpSkip
	DumpLeaf
	DumpFringe
)

// DumpSlot is an occupied slot of a DumpView.
type DumpSlot[T any] struct {
	Octet uint8
	Kind  DumpKind
	Node  DumpView[T]  // the kid for DumpNode, the target for DumpSkip
	Base  U128         // DumpSkip: base of the target, masked to Depth
	Depth int          // DumpSkip: depth of the target
	Leaf  netip.Prefix // DumpLeaf: the full prefix
	Value T            // DumpLeaf, DumpFringe
	Note  string       // written at the end of the line, if not empty
}

// DumpTree writes the trie below the root view in the format of Dump. The
// note is written at the end of the root line, if not empty.
func DumpTree[T any](w io.Writer, root DumpView[T], note string, is4 bool, opts DumpOptions[T]) {
	fmt.Fprintf(w, "● %s  depth 0%s\n", BasePrefix(U128{}, 0, is4), withNote(note))
	dumpRec(w, root, 0, U128{}, is4, "", opts)
}

// withNote returns "  note", or "" for no note.
func withNote(note string) string {
	if note == "" {
		return ""
	}
	return "  " + note
}

// dumpRec writes the prefixes and slots of n at depth d with the given
// base. indent is the tree drawing in front of the entries of n: one
// segment per ancestor, "│  " if that ancestor has more slots below,
// "   " if not.
func dumpRec[T any](w io.Writer, n DumpView[T], d int, base U128, is4 bool, indent string, opts DumpOptions[T]) {
	var slots []DumpSlot[T]
	for s := range n.DumpSlots {
		slots = append(slots, s)
	}

	// ---- the prefixes of the prefix table ----
	//
	// They have no connector of their own. The vertical line in front of
	// them continues only if slots follow below, otherwise it would end
	// in nothing.
	bar := " "
	if len(slots) != 0 {
		bar = "│"
	}
	for p := range n.DumpPrefixes {
		var sb strings.Builder
		if opts.Indices {
			fmt.Fprintf(&sb, "[%d] ", p.Idx)
		}
		sb.WriteString(tablePrefix(base, d, p.Idx, is4).String())
		writeValue(&sb, p.Value, opts)
		fmt.Fprintf(w, "%s%s     %s%s\n", indent, bar, sb.String(), withNote(p.Note))
	}

	// ---- the slots, in octet order ----
	for i, s := range slots {
		// The last slot gets the corner and no vertical line for its
		// subtree, all others the tee and a continuing line.
		connector, childIndent := "├─", indent+"│  "
		if i == len(slots)-1 {
			connector, childIndent = "└─", indent+"   "
		}

		// common start of the slot line, e.g. "│  ├─[0x20] "
		head := fmt.Sprintf("%s%s[%s] ", indent, connector, fmtSlot(is4, s.Octet))

		switch s.Kind {
		case DumpNode:
			// plain edge: the kid is at depth d+1, its base is our base
			// plus the slot octet
			kidBase := base.withOctet(d, s.Octet).mask(d + 1)
			fmt.Fprintf(w, "%snode  %s  depth %d%s\n", head, BasePrefix(kidBase, d+1, is4), d+1, withNote(s.Note))
			dumpRec(w, s.Node, d+1, kidBase, is4, childIndent, opts)

		case DumpSkip:
			// The skipped octets are those between the slot octet at depth
			// d and the target at s.Depth, taken from the skip base.
			skipped := make([]uint8, 0, s.Depth-d-1)
			for k := d + 1; k < s.Depth; k++ {
				skipped = append(skipped, s.Base.octet(k))
			}
			fmt.Fprintf(w, "%sskip %s ⇒ node  %s  depth %d%s\n", head, fmtSkipped(is4, skipped),
				BasePrefix(s.Base, s.Depth, is4), s.Depth, withNote(s.Note))
			dumpRec(w, s.Node, s.Depth, s.Base, is4, childIndent, opts)

		case DumpLeaf:
			// a leaf stores its full prefix
			var sb strings.Builder
			sb.WriteString(s.Leaf.String())
			writeValue(&sb, s.Value, opts)
			fmt.Fprintf(w, "%sleaf  %s%s\n", head, sb.String(), withNote(s.Note))

		default: // DumpFringe
			// a fringe stores only the value, the prefix follows from the slot
			var sb strings.Builder
			sb.WriteString(fringePrefix(base, d, s.Octet, is4).String())
			writeValue(&sb, s.Value, opts)
			fmt.Fprintf(w, "%sfringe  %s%s\n", head, sb.String(), withNote(s.Note))
		}
	}
}

// nodeView is the DumpView of a Node, without notes.
type nodeView[T any] struct{ n *Node[T] }

func (v nodeView[T]) DumpPrefixes(yield func(DumpPrefix[T]) bool) {
	for idx := range v.n.Prefixes.BitSet256.All() {
		if !yield(DumpPrefix[T]{Idx: idx, Value: v.n.Prefixes.MustGet(idx)}) {
			return
		}
	}
}

func (v nodeView[T]) DumpSlots(yield func(DumpSlot[T]) bool) {
	for octet, anyKid := range v.n.Children.All() {
		var s DumpSlot[T]
		s.Octet = octet
		switch kid := anyKid.(type) {
		case *Node[T]:
			s.Kind, s.Node = DumpNode, nodeView[T]{kid}
		case *Skip[T]:
			s.Kind, s.Node, s.Base, s.Depth = DumpSkip, nodeView[T]{kid.node}, kid.base, kid.depth
		case *Leaf[T]:
			s.Kind, s.Leaf, s.Value = DumpLeaf, kid.Prefix(), kid.Value
		case *Fringe[T]:
			s.Kind, s.Value = DumpFringe, kid.Value
		default:
			panic("logic error, wrong node type")
		}
		if !yield(s) {
			return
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
