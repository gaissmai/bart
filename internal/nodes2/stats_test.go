// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import "testing"

func TestEntryBucket(t *testing.T) {
	t.Parallel()
	tests := []struct {
		entries int
		bucket  int
		label   string
	}{
		{2, 0, "2"},
		{3, 1, "3-4"},
		{4, 1, "3-4"},
		{5, 2, "5-8"},
		{8, 2, "5-8"},
		{9, 3, "9-16"},
		{256, 7, "129-256"},
		{257, 8, "257-512"},
		{512, 8, "257-512"},
	}
	for _, tt := range tests {
		if got := entryBucket(tt.entries); got != tt.bucket {
			t.Errorf("entryBucket(%d) = %d, want %d", tt.entries, got, tt.bucket)
		}
		if got := EntryBucketLabel(tt.bucket); got != tt.label {
			t.Errorf("EntryBucketLabel(%d) = %q, want %q", tt.bucket, got, tt.label)
		}
	}
}

// TestStatsSmall checks the statistics of a small trie with known shape:
//
//	::/0 pfxs=[1]
//	  ~2001:db8::/120 fringe=2001:db8::1/128 fringe=2001:db8::2/128
//	leaf 3fff::/20 in the root, other first octet than 2001:db8::
func TestStatsSmall(t *testing.T) {
	t.Parallel()
	n := new(Node[int])
	if s := n.Stats(); s.Nodes != 1 || s.Size() != 0 {
		t.Fatalf("empty root: %+v", s)
	}
	var nilRoot *Node[int]
	if s := nilRoot.Stats(); s.Nodes != 0 {
		t.Fatalf("nil root: %+v", s)
	}

	n.Insert(mpp("::/0"), 0)
	n.Insert(mpp("2001:db8::1/128"), 1)
	n.Insert(mpp("2001:db8::2/128"), 2)
	n.Insert(mpp("3fff::/20"), 3)
	s := n.Stats()

	check := func(name string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	check("Size", s.Size(), 4)
	check("Nodes", s.Nodes, 2)
	check("Prefixes", s.Prefixes, 1)
	check("Leaves", s.Leaves, 1)
	check("Fringes", s.Fringes, 2)
	check("Skips", s.Skips, 1)
	check("Slots", s.Slots, 4) // root: skip + leaf, mid: two fringes

	check("NodesAt[0]", s.NodesAt[0], 1)
	check("NodesAt[15]", s.NodesAt[15], 1)
	check("FringesAt[15]", s.FringesAt[15], 2)
	check("LeavesAt[0]", s.LeavesAt[0], 1)

	// from depth 0 to 15: 14 octets skipped
	check("SkipLen[14]", s.SkipLen[14], 1)
	check("SkippedOctets", s.SkippedOctets, 14)

	check("MinEntries", s.MinEntries, 2)
	check("MaxEntries", s.MaxEntries, 2)
	check("EntryBuckets[0]", s.EntryBuckets[0], 1)

	// ::/0 and the leaf are held by the root (0 edges, depth 0),
	// the two fringes by mid (1 edge, depth 15)
	check("HopsHist[0]", s.HopsHist[0], 2)
	check("HopsHist[1]", s.HopsHist[1], 2)
	check("SumDepth", s.SumDepth, 30)
	check("SumHops", s.SumHops, 2)

	t.Log("\n" + s.String())
}
