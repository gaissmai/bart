// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"fmt"
	"math/bits"
	"strings"
)

// entryBuckets is the number of fill degree classes: 2, 3-4, 5-8, ...,
// 257-512 entries. A node has at most 256 prefixes plus 256 slots.
const entryBuckets = 9

// Stats are structural statistics of one trie, for development and
// debugging. Collecting them walks the whole trie.
//
// All counts below the root refer to the terms in the package
// documentation. Per depth arrays are indexed by the depth of the node;
// leaves and fringes count at the depth of the node whose slot holds them.
type Stats struct {
	// ---- 1. basic counts, as in BART, plus skips ----

	Nodes    int // all nodes, including the root
	Prefixes int // prefixes in the prefix tables
	Leaves   int
	Fringes  int
	Skips    int // jump edges
	Slots    int // occupied slots, all kinds of children

	// ---- 2. distribution by depth ----

	NodesAt    [maxTreeDepth]int
	PrefixesAt [maxTreeDepth]int
	LeavesAt   [maxTreeDepth]int
	FringesAt  [maxTreeDepth]int

	// ---- 3. jumps ----

	// SkipLen[k] is the number of jumps that skip k octets, k >= 1.
	SkipLen [maxTreeDepth]int

	// SkippedOctets is the sum of all skipped octets: roughly the number of
	// single child nodes a trie without internal path compression would
	// need at these places.
	SkippedOctets int

	// ---- 4. fill degree, invariant 1 ----

	// EntryBuckets counts the nodes below the root by their number of
	// entries (prefixes plus occupied slots), in classes of powers of two:
	// 2, 3-4, 5-8, ..., see EntryBucketLabel.
	EntryBuckets [entryBuckets]int

	// MinEntries and MaxEntries of the nodes below the root, 0 if there are
	// none. Invariant 1 demands MinEntries >= 2.
	MinEntries int
	MaxEntries int

	// ---- 5. path to the node holding each prefix: edges vs. depth ----

	// For each stored prefix: the depth of the node holding it (in its
	// prefix table or in a slot) and the number of edges from the root to
	// that node. Without jumps both are equal.

	// HopsHist[h] is the number of prefixes held by a node h edges below
	// the root.
	HopsHist [maxTreeDepth]int

	SumDepth int // sum of the node depths over all prefixes
	SumHops  int // sum of the edges over all prefixes
}

// entryBucket returns the fill degree class for a number of entries:
// 0 for 2 (and less), 1 for 3-4, 2 for 5-8, ... 8 for 257-512.
func entryBucket(entries int) int {
	if entries <= 2 {
		return 0
	}
	return min(bits.Len(uint(entries-1))-1, entryBuckets-1)
}

// EntryBucketLabel returns the label of fill degree class i, e.g. "5-8".
func EntryBucketLabel(i int) string {
	if i == 0 {
		return "2"
	}
	return fmt.Sprintf("%d-%d", 1<<i+1, 1<<(i+1))
}

// Size returns the number of stored prefixes.
func (s *Stats) Size() int {
	return s.Prefixes + s.Leaves + s.Fringes
}

// Stats collects the statistics of the trie below the root n.
// A nil root returns zero statistics.
func (n *Node[T]) Stats() (s Stats) {
	if n == nil {
		return s
	}
	n.statsRec(&s, 0, 0, true)
	return s
}

// statsRec adds n at depth d, reached with hops edges from the root.
func (n *Node[T]) statsRec(s *Stats, d, hops int, isRoot bool) {
	s.Nodes++
	s.NodesAt[d]++

	// The prefixes in the table of n are held by n: they count at the
	// depth of n, and their path is the path to n (hops edges).
	pfxs := n.Prefixes.Len()
	s.Prefixes += pfxs
	s.PrefixesAt[d] += pfxs
	s.HopsHist[hops] += pfxs
	s.SumDepth += d * pfxs
	s.SumHops += hops * pfxs

	// Fill degree only below the root, invariant 1 doesn't apply to it.
	if !isRoot {
		e := n.entries()
		s.EntryBuckets[entryBucket(e)]++
		if s.MinEntries == 0 || e < s.MinEntries {
			s.MinEntries = e
		}
		s.MaxEntries = max(s.MaxEntries, e)
	}

	s.Slots += n.Children.Len()

	for _, anyKid := range n.Children.All() {
		switch kid := anyKid.(type) {
		case *Node[T]:
			// plain edge: one level deeper, one edge more
			kid.statsRec(s, d+1, hops+1, false)

		case *Skip[T]:
			// Jump from depth d to kid.depth: the octets d+1 .. kid.depth-1
			// are skipped, still only one edge more.
			s.Skips++
			skipped := kid.depth - d - 1
			s.SkipLen[skipped]++
			s.SkippedOctets += skipped
			kid.node.statsRec(s, kid.depth, hops+1, false)

		case *Leaf[T]:
			// Held by n, in a slot: same depth and path as the table
			// prefixes of n.
			s.Leaves++
			s.LeavesAt[d]++
			s.HopsHist[hops]++
			s.SumDepth += d
			s.SumHops += hops

		case *Fringe[T]:
			// held by n, like a leaf
			s.Fringes++
			s.FringesAt[d]++
			s.HopsHist[hops]++
			s.SumDepth += d
			s.SumHops += hops

		default:
			panic("logic error, wrong node type")
		}
	}
}

// String renders the statistics as compact text, rows with only zeros are
// left out.
func (s *Stats) String() string {
	var sb strings.Builder

	fmt.Fprintf(&sb, "size: %d  nodes: %d  prefixes: %d  leaves: %d  fringes: %d  skips: %d  slots: %d\n",
		s.Size(), s.Nodes, s.Prefixes, s.Leaves, s.Fringes, s.Skips, s.Slots)

	sb.WriteString("depth    nodes  prefixes    leaves   fringes\n")
	for d := range maxTreeDepth {
		if s.NodesAt[d]+s.PrefixesAt[d]+s.LeavesAt[d]+s.FringesAt[d] == 0 {
			continue
		}
		fmt.Fprintf(&sb, "%5d %8d %9d %9d %9d\n", d, s.NodesAt[d], s.PrefixesAt[d], s.LeavesAt[d], s.FringesAt[d])
	}

	if s.Skips > 0 {
		fmt.Fprintf(&sb, "skipped octets: %d total\n", s.SkippedOctets)
		sb.WriteString("skip len    count\n")
		for k := range maxTreeDepth {
			if s.SkipLen[k] != 0 {
				fmt.Fprintf(&sb, "%8d %8d\n", k, s.SkipLen[k])
			}
		}
	}

	if s.Nodes > 1 {
		fmt.Fprintf(&sb, "entries per node below the root: min %d  max %d\n", s.MinEntries, s.MaxEntries)
		sb.WriteString("entries    nodes\n")
		for i, n := range s.EntryBuckets {
			if n != 0 {
				fmt.Fprintf(&sb, "%7s %8d\n", EntryBucketLabel(i), n)
			}
		}
	}

	if size := s.Size(); size > 0 {
		fmt.Fprintf(&sb, "path to the node holding each prefix: avg depth %.2f octets, avg %.2f edges\n",
			float64(s.SumDepth)/float64(size), float64(s.SumHops)/float64(size))
		sb.WriteString("edges prefixes\n")
		for h := range maxTreeDepth {
			if s.HopsHist[h] != 0 {
				fmt.Fprintf(&sb, "%5d %8d\n", h, s.HopsHist[h])
			}
		}
	}

	return sb.String()
}
