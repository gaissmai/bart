// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"unsafe"

	"github.com/gaissmai/bart/internal/bitset"
)

// dump writes the frozen table for debugging, per IP version the nodes in
// the order they lie in memory: the prefix of the node, its bitsets and
// offsets, then its children (c#) and its ranges with their values (v#). An
// empty IP version is left out. dirRuns writes also the entries of direct
// pointing, equal neighbors as one range.
//
// Example, the node of 10.1.0.0/16, value 2, with 10.1.2.0/23, value 3, and the
// fringe 10.1.7.0/24, value 4:
//
//	n#2  10.1.0.0/16  hasChild []  childOffset [4 4 4 4]
//	     valueBounds [1 3 6 7 255]  valueOffset [2 6 6 6]
//	     0-1      v#2  2
//	     2-3      v#3  3
//	     4-6      v#4  2
//	     7        v#5  4
//	     8-255    v#6  2
func (f *Frozen[T]) dump(w io.Writer, dirRuns bool) {
	fmt.Fprintf(w, "nodes %d × %d B  children %d  values %d  leaves %d  skips %d\n",
		len(f.nodes), unsafe.Sizeof(frozenNode{}), len(f.children), len(f.values), len(f.leaves), len(f.skips))

	if f.root4 != noNode {
		fmt.Fprintf(w, "\nIPv4\n")
		f.dumpNode(w, f.root4, mpp("0.0.0.0/0"))
		if f.dir4 != nil {
			f.dumpDir(w, true, f.dir4, f.fallback4, dirRuns)
		}
	}
	if f.root6 != noNode {
		fmt.Fprintf(w, "\nIPv6\n")
		f.dumpNode(w, f.root6, mpp("::/0"))
		if f.dir6 != nil {
			f.dumpDir(w, false, f.dir6, f.fallback6, dirRuns)
		}
	}
}

// dumpNode writes node n with the prefix pfx, then all nodes below it.
func (f *Frozen[T]) dumpNode(w io.Writer, n uint32, pfx netip.Prefix) {
	is4 := pfx.Addr().Is4()
	var hasChild, valueBounds bitset.BitSet256
	var childOffset, valueOffset [4]uint32
	for w, wd := range f.nodes[n].words {
		hasChild[w], valueBounds[w] = uint64(wd.hasChild), uint64(wd.valueBounds)
		childOffset[w], valueOffset[w] = wd.childOffset, wd.valueOffset
	}
	fmt.Fprintf(w, "n#%d  %s  hasChild %v  childOffset %v\n",
		n, pfx, hasChild.Bits(), childOffset)
	fmt.Fprintf(w, "     valueBounds %v  valueOffset %v\n", valueBounds.Bits(), valueOffset)

	// the runs of the node are contiguous, from the first offset on
	for i, octet := range hasChild.AllEnumerate() {
		var what string
		child := f.child(n, octet)
		switch at := child.idx(); child.kind() {
		case kindNode:
			what = fmt.Sprintf("node n#%d", at)
		case kindLeaf:
			what = fmt.Sprintf("leaf l#%d  %s  %v", at, f.leaves[at].prefix(is4), f.leaves[at].value)
		default:
			sk := &f.skips[at]
			what = fmt.Sprintf("skip s#%d  node n#%d  %s", at, sk.node, sk.prefix(is4))
		}
		fmt.Fprintf(w, "     %-7d  c#%d  %s\n", octet, childOffset[0]+uint32(i), what)
	}
	first := 0
	for i, last := range valueBounds.AllEnumerate() {
		octets := strconv.Itoa(first)
		if first != int(last) {
			octets += "-" + strconv.Itoa(int(last))
		}
		val := "no match"
		if v := valueOffset[0] + uint32(i); f.isMatch(v) {
			val = fmt.Sprint(f.values[v])
		}
		fmt.Fprintf(w, "     %-7s  v#%d  %s\n", octets, valueOffset[0]+uint32(i), val)
		first = int(last) + 1
	}

	for octet := range hasChild.All() {
		switch child := f.child(n, octet); child.kind() {
		case kindNode:
			f.dumpNode(w, child.idx(), octetPrefix(pfx, octet))
		case kindSkip:
			sk := &f.skips[child.idx()]
			f.dumpNode(w, sk.node, sk.prefix(is4))
		}
	}
}

// octetPrefix returns the prefix of octet in the node with the prefix pfx, 8
// bits longer, e.g. 10.1.0.0/16 for octet 1 in 10.0.0.0/8.
func octetPrefix(pfx netip.Prefix, octet uint8) netip.Prefix {
	octets := pfx.Addr().AsSlice()
	octets[pfx.Bits()/8] = octet
	addr, _ := netip.AddrFromSlice(octets)
	return netip.PrefixFrom(addr, pfx.Bits()+8)
}

// prefix returns the prefix of the target node.
func (sk *frozenSkip) prefix(is4 bool) netip.Prefix {
	return netip.PrefixFrom(sk.base.Addr(is4), 8*sk.depth)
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
		if fb[key] != noMatch {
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
		if fb[start] != noMatch {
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
