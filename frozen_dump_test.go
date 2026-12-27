// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"io"
	"strings"
	"unsafe"

	"github.com/gaissmai/bart/internal/nodes"
)

// frozenDumpOptions control the output of Frozen.dump.
type frozenDumpOptions[T any] struct {
	nodes.DumpOptions[T] // ART indices and values in the tree

	// notes writes at the end of each tree line where the element is in the
	// arrays: n#node, v#value, l#leaf, s#skip n#target, and "above v#i" for a
	// node with a match above it. Without notes, values and indices the tree is
	// the dump of the table that was frozen, character for character.
	notes bool

	// arrays writes the arrays as they lie in memory, node by node.
	arrays bool

	// dir writes a summary of direct pointing; dirRuns also the entries,
	// equal neighbors as one range.
	dir, dirRuns bool
}

// dump writes the frozen table for debugging, per IP version: the trie as
// a tree in the format of nodes.Node.Dump, then optionally the arrays and
// direct pointing, see frozenDumpOptions. An empty IP version is left out.
//
// Example, IPv4 with notes:
//
//	IPv4  size 5  nodes 3  skips 1  leaves 1  fringes 1
//	direct pointing: no, fewer than 1024 prefixes
//	● 0.0.0.0/0  depth 0  n#0
//	├─[10] node  10.0.0.0/8  depth 1  n#1
//	│  │     10.0.0.0/8  v#0
//	│  ├─[1] fringe  10.1.0.0/16  v#1
//	│  └─[2] skip 3 ⇒ node  10.2.3.0/24  depth 3  s#0 n#2  above v#0
//	│           10.2.3.0/24  v#2
//	│           10.2.3.128/25  v#3
//	└─[192] leaf  192.168.0.0/16  l#0
//
// 10.0.0.0/8, value v#0, covers the path to the target of the jump: it is
// the match above node n#2.
func (f *Frozen[T]) dump(w io.Writer, opts frozenDumpOptions[T]) {
	for _, x := range []struct {
		name string
		root uint32
		is4  bool
		dir  []ref
		fb   []ref
	}{
		{"IPv4", f.root4, true, f.dir4, f.fallback4},
		{"IPv6", f.root6, false, f.dir6, f.fallback6},
	} {
		if x.root == noNode {
			continue
		}
		root := frozenView[T]{f, x.root, x.is4, opts.notes}

		s := frozenStats(root)
		fmt.Fprintf(w, "%s  size %d  nodes %d  skips %d  leaves %d  fringes %d\n",
			x.name, s.Size(), s.Nodes, s.Skips, s.Leaves, s.Fringes)
		if opts.notes {
			if x.dir != nil {
				fmt.Fprintln(w, "direct pointing: yes")
			} else {
				fmt.Fprintf(w, "direct pointing: no, fewer than %d prefixes\n", frozenDirMin)
			}
		}

		note := ""
		if opts.notes {
			note = fmt.Sprintf("n#%d", x.root)
		}
		nodes.DumpTree[T](w, root, note, x.is4, opts.DumpOptions)
		fmt.Fprintln(w)

		if opts.dir && x.dir != nil {
			f.dumpDir(w, x.is4, x.dir, x.fb, opts.dirRuns)
			fmt.Fprintln(w)
		}
	}

	if opts.arrays && len(f.nodes) > 0 {
		f.dumpArrays(w)
	}
}

// dumpString returns the tree without notes, ART indices and values: the
// same as Table.dumpString of the table that was frozen.
func (f *Frozen[T]) dumpString() string {
	var sb strings.Builder
	f.dump(&sb, frozenDumpOptions[T]{})
	return sb.String()
}

// aboveNote is "  above v#i" for node n with a match above it, see
// frozenNode, else empty.
func (f *Frozen[T]) aboveNote(n uint32) string {
	if a := f.nodes[n].above; a != kindMiss {
		return fmt.Sprintf("  above v#%d", a.idx())
	}
	return ""
}

// frozenView is the nodes.DumpView of node n of a frozen table.
type frozenView[T any] struct {
	f     *Frozen[T]
	n     uint32
	is4   bool // for the prefix of a leaf, see frozenLeaf
	notes bool
}

func (v frozenView[T]) DumpPrefixes(yield func(nodes.DumpPrefix[T]) bool) {
	nd := &v.f.nodes[v.n]
	for idx := range nd.prefixes.All() {
		vi := nd.at(idx)
		p := nodes.DumpPrefix[T]{Idx: idx, Value: v.f.values[vi]}
		if v.notes {
			p.Note = fmt.Sprintf("v#%d", vi)
		}
		if !yield(p) {
			return
		}
	}
}

func (v frozenView[T]) DumpSlots(yield func(nodes.DumpSlot[T]) bool) {
	f := v.f
	hasChild := f.nodes[v.n].hasChild()
	for octet := range hasChild.All() {
		child, _ := f.child(v.n, octet)
		i := child.idx()

		s := nodes.DumpSlot[T]{Octet: octet}
		note := func(format string, a ...any) {
			if v.notes {
				s.Note = fmt.Sprintf(format, a...)
			}
		}
		switch child.kind() {
		case kindNode:
			s.Kind, s.Node = nodes.DumpNode, frozenView[T]{f, i, v.is4, v.notes}
			note("n#%d%s", i, f.aboveNote(i))
		case kindValue:
			s.Kind, s.Value = nodes.DumpFringe, f.values[i]
			note("v#%d", i)
		case kindLeaf:
			lf := &f.leaves[i]
			s.Kind, s.Leaf, s.Value = nodes.DumpLeaf, lf.prefix(v.is4), lf.value
			note("l#%d", i)
		default: // kindSkip
			sk := &f.skips[i]
			s.Kind, s.Node = nodes.DumpSkip, frozenView[T]{f, sk.node, v.is4, v.notes}
			s.Base, s.Depth = sk.base, sk.depth
			note("s#%d n#%d%s", i, sk.node, f.aboveNote(sk.node))
		}
		if !yield(s) {
			return
		}
	}
}

// frozenStats returns the basic counts of nodes.Stats for the header line
// of the dump: nodes, prefixes, slots, skips, leaves and fringes.
func frozenStats[T any](root frozenView[T]) (s nodes.Stats) {
	var rec func(v frozenView[T])
	rec = func(v frozenView[T]) {
		s.Nodes++
		s.Prefixes += v.f.nodes[v.n].prefixes.OnesCount()
		for slot := range v.DumpSlots {
			s.Slots++
			switch slot.Kind {
			case nodes.DumpNode:
				rec(slot.Node.(frozenView[T]))
			case nodes.DumpSkip:
				s.Skips++
				rec(slot.Node.(frozenView[T]))
			case nodes.DumpLeaf:
				s.Leaves++
			default:
				s.Fringes++
			}
		}
	}
	rec(root)
	return s
}

// dumpArrays writes the arrays as they lie in memory: per node its bitsets
// and indices, its prefixes with the index of their value (v#) and its
// children with their index (c#), then leaves and skips.
func (f *Frozen[T]) dumpArrays(w io.Writer) {
	fmt.Fprintf(w, "arrays  nodes %d × %d B  children %d  values %d  leaves %d  skips %d\n",
		len(f.nodes), unsafe.Sizeof(frozenNode{}),
		len(f.children), len(f.values), len(f.leaves), len(f.skips))

	for n := range f.nodes {
		nd := &f.nodes[n]
		var childOffset, valueOffset [4]uint32
		for w, wd := range nd.words {
			childOffset[w], valueOffset[w] = wd.childOffset, wd.valueOffset
		}
		hasChild := nd.hasChild()
		root := ""
		switch uint32(n) {
		case f.root4:
			root = "  IPv4 root"
		case f.root6:
			root = "  IPv6 root"
		}
		fmt.Fprintf(w, "n#%d  hasChild %v  childOffset %v  npfx %d%s  prefixes %v  valueOffset %v%s\n",
			n, hasChild.Bits(), childOffset, nd.npfx, f.aboveNote(uint32(n)), nd.prefixes.Bits(), valueOffset, root)
		for idx := range nd.prefixes.All() {
			fmt.Fprintf(w, "      prefix %d  v#%d\n", idx, nd.at(idx))
		}
		// the run of the node is contiguous, from childOffset[0] on
		ci := childOffset[0]
		for octet := range hasChild.All() {
			child, _ := f.child(uint32(n), octet)
			i := child.idx()
			var what string
			switch child.kind() {
			case kindNode:
				what = fmt.Sprintf("node n#%d", i)
			case kindValue:
				what = fmt.Sprintf("fringe v#%d", i)
			case kindLeaf:
				what = fmt.Sprintf("leaf l#%d", i)
			default:
				what = fmt.Sprintf("skip s#%d", i)
			}
			fmt.Fprintf(w, "      slot %d  c#%d  %s\n", octet, ci, what)
			ci++
		}
	}
	// leaves and skips don't know their IP version, the root above does
	leafIs4 := make([]bool, len(f.leaves))
	skipIs4 := make([]bool, len(f.skips))
	var mark func(n uint32)
	mark = func(n uint32) {
		hasChild := f.nodes[n].hasChild()
		for octet := range hasChild.All() {
			child, _ := f.child(n, octet)
			switch i := child.idx(); child.kind() {
			case kindNode:
				mark(i)
			case kindLeaf:
				leafIs4[i] = true
			case kindSkip:
				skipIs4[i] = true
				mark(f.skips[i].node)
			}
		}
	}
	if f.root4 != noNode {
		mark(f.root4)
	}
	for i := range f.leaves {
		fmt.Fprintf(w, "l#%d  %s\n", i, f.leaves[i].prefix(leafIs4[i]))
	}
	for i, sk := range f.skips {
		fmt.Fprintf(w, "s#%d  n#%d  %s  depth %d\n",
			i, sk.node, nodes.BasePrefix(sk.base, sk.depth, skipIs4[i]), sk.depth)
	}
	fmt.Fprintln(w)
}

// dumpDir writes the summary of direct pointing of one IP version: how
// many of the 65,536 entries of each kind, and with runs every entry,
// equal neighbors, the same dir and fallback entry, as one range.
func (f *Frozen[T]) dumpDir(w io.Writer, is4 bool, dir, fb []ref, runs bool) {
	names := [...]string{kindMiss: "miss", kindValue: "value", kindNode: "node", kindLeaf: "leaf", kindSkip: "skip"}
	var count [len(names)]int
	withFallback := 0
	for key, r := range dir {
		count[r.kind()]++
		if fb[key] != kindMiss {
			withFallback++
		}
	}
	fmt.Fprintf(w, "dir  %d entries ", len(dir))
	for kind, name := range names {
		fmt.Fprintf(w, " %s %d", name, count[kind])
	}
	fmt.Fprintf(w, "  fallback set %d\n", withFallback)

	if !runs {
		return
	}
	key := func(k int) string {
		if is4 {
			return fmt.Sprintf("%d.%d", k>>8, k&0xff)
		}
		return fmt.Sprintf("%04x", k)
	}
	for start := 0; start < len(dir); {
		end := start
		for end+1 < len(dir) && dir[end+1] == dir[start] && fb[end+1] == fb[start] {
			end++
		}
		i := dir[start].idx()
		var what string
		switch dir[start].kind() {
		case kindMiss:
			what = "miss"
		case kindValue:
			what = fmt.Sprintf("value v#%d", i)
		case kindNode:
			what = fmt.Sprintf("node n#%d", i)
		case kindLeaf:
			what = fmt.Sprintf("leaf l#%d", i)
		default:
			what = fmt.Sprintf("skip s#%d", i)
		}
		if fb[start] != kindMiss {
			what += fmt.Sprintf("  fallback v#%d", fb[start].idx())
		}
		if end > start {
			fmt.Fprintf(w, "  [%s..%s]  %s  (%d entries)\n", key(start), key(end), what, end-start+1)
		} else {
			fmt.Fprintf(w, "  [%s]  %s\n", key(start), what)
		}
		start = end + 1
	}
}
