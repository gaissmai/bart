// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/random"
)

// TestPersist builds a chain of versions with the persistent operations.
// After each step: the old version is unchanged (same dump as before), the
// new version is the in place result, canonical and keeps the invariants.
func TestPersist(t *testing.T) {
	t.Parallel()
	seeds, steps := uint64(10), 1500
	if testing.Short() {
		seeds = 2
	}

	for seed := range seeds {
		r := rand.New(rand.NewPCG(seed, 33))
		is4 := seed%2 == 1

		var root *Node[int] // empty version
		inPlace := new(Node[int])
		m := model{}

		// Older versions with their dump and contents at the time they were
		// current.
		// All of them must stay unchanged by every later operation: they
		// share most of their nodes with the newer versions. Checking all
		// of them every 250 steps is far cheaper than dumping the previous
		// version after every step, and also catches a later operation
		// that changes an older version.
		type snapshot struct {
			step     int
			root     *Node[int]
			dump     string // the structure
			contents string // the prefixes with their values
		}
		var history []snapshot
		checkHistory := func(step int) {
			t.Helper()
			for _, h := range history {
				if dump(h.root, is4) != h.dump || contents(h.root, is4) != h.contents {
					t.Fatalf("seed %d step %d: the version of step %d changed", seed, step, h.step)
				}
			}
		}

		for step := range steps {
			pfx := random.ClusterPrefix(r, is4)
			old := root
			if old != nil && step%25 == 0 {
				history = append(history, snapshot{step, old, dump(old, is4), contents(old, is4)})
			}

			switch {
			case r.IntN(3) == 0 && root != nil:
				var f Found[int]
				root.Find(pfx, &f)
				if !f.Exists() {
					continue
				}
				root = f.DeletePersist()
				inPlace.Delete(pfx)
				delete(m, pfx)
			case r.IntN(2) == 0:
				var exists bool
				root, exists = root.InsertPersist(pfx, step)
				if _, want := m[pfx]; exists != want {
					t.Fatalf("seed %d step %d: InsertPersist exists = %v, want %v", seed, step, exists, want)
				}
				inPlace.Insert(pfx, step)
				m[pfx] = step
			default:
				if root == nil {
					continue
				}
				var f Found[int]
				root.Find(pfx, &f)
				var existed bool
				root, existed = f.StorePersist(step)
				if _, want := m[pfx]; existed != want {
					t.Fatalf("seed %d step %d: StorePersist existed = %v, want %v", seed, step, existed, want)
				}
				inPlace.Insert(pfx, step)
				m[pfx] = step
			}

			if root == old {
				t.Fatalf("seed %d step %d: persistent op returned the old root", seed, step)
			}

			if step%50 != 0 {
				continue
			}
			if got := checkInvariants(t, root, is4); got != len(m) {
				t.Fatalf("seed %d step %d: counted %d, want %d", seed, step, got, len(m))
			}
			if got, want := dump(root, is4), dump(inPlace, is4); got != want {
				t.Fatalf("seed %d step %d: persistent differs from in place\ngot:\n%s\nwant:\n%s", seed, step, got, want)
			}
			checkValues(t, fmt.Sprintf("seed %d step %d: persistent", seed, step), root, m)
			checkValues(t, fmt.Sprintf("seed %d step %d: in place", seed, step), inPlace, m)
			if step%250 == 0 {
				checkHistory(step)
			}
		}
		checkHistory(steps)
	}
}

// checkValues verifies the stored values of root with Get: every prefix of
// m must be found with its value in m. Together with the prefix count of
// checkInvariants it proves that root holds exactly m; dump and contents
// compare the structure and the snapshots, not the values against m.
func checkValues(t *testing.T, label string, root *Node[int], m model) {
	t.Helper()
	for pfx, want := range m {
		if got, ok := root.Get(pfx); !ok || got != want {
			t.Fatalf("%s: Get(%v) = %d, %v, want %d, true", label, pfx, got, ok, want)
		}
	}
}

// TestTxnWriter: a transaction on a base trie. The base stays unchanged,
// the result equals the in place result and keeps the invariants, and the
// writer panics after Close. That each node is copied only once is tested
// in TestTxnWriterCopiesOnce.
func TestTxnWriter(t *testing.T) {
	t.Parallel()
	for seed := range uint64(6) {
		r := rand.New(rand.NewPCG(seed, 44))
		is4 := seed%2 == 0

		base := new(Node[int])
		inPlace := new(Node[int])
		m := model{}
		for i := range 1000 {
			p := random.ClusterPrefix(r, is4)
			base.Insert(p, i)
			inPlace.Insert(p, i)
			m[p] = i
		}
		baseDump, baseContents := dump(base, is4), contents(base, is4)

		tw := NewTxnWriter[int]()
		root := base
		for step := range 2000 {
			// the owned nodes by position before the update, see
			// checkNoRecopy; it walks the whole trie, with -short only
			// every 8th step
			check := !testing.Short() || step%8 == 1
			var before map[position]*Node[int]
			if check {
				before = ownedByPosition(tw, root)
			}

			p := random.ClusterPrefix(r, is4)
			var f Found[int]
			root.Find(p, &f)
			switch {
			case r.IntN(3) == 0 && f.Exists():
				root = tw.Delete(&f)
				inPlace.Delete(p)
				delete(m, p)
			case r.IntN(2) == 0:
				root, _ = tw.Insert(root, p, step)
				inPlace.Insert(p, step)
				m[p] = step
			default:
				root, _ = tw.Store(&f, step)
				inPlace.Insert(p, step)
				m[p] = step
			}
			if check {
				checkNoRecopy(t, fmt.Sprintf("seed %d, step %d", seed, step), before, root)
			}
		}

		if dump(base, is4) != baseDump || contents(base, is4) != baseContents {
			t.Fatalf("seed %d: transaction changed the base", seed)
		}
		if got, want := dump(root, is4), dump(inPlace, is4); got != want {
			t.Fatalf("seed %d: transaction differs from in place", seed)
		}
		if got := checkInvariants(t, root, is4); got != len(m) {
			t.Fatalf("seed %d: counted %d, want %d", seed, got, len(m))
		}
		checkValues(t, fmt.Sprintf("seed %d: transaction", seed), root, m)
		checkValues(t, fmt.Sprintf("seed %d: in place", seed), inPlace, m)

		// the transaction started on base, its owned nodes are the
		// nodes of root that base doesn't have; merged nodes are released
		if got, want := tw.Owned(), countNewNodes(root, base); got != want {
			t.Fatalf("seed %d: %d owned nodes, want %d", seed, got, want)
		}

		tw.Close()
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("seed %d: use after Close did not panic", seed)
				}
			}()
			tw.Insert(root, random.ClusterPrefix(r, is4), 0)
		}()
	}
}

// position identifies a node in the trie: its depth and its base.
type position struct {
	depth int
	base  U128
}

// nodesByPosition returns all nodes below root, with their positions.
func nodesByPosition[T any](root *Node[T]) map[position]*Node[T] {
	nodes := map[position]*Node[T]{}
	var walk func(n *Node[T], d int, base U128)
	walk = func(n *Node[T], d int, base U128) {
		nodes[position{d, base}] = n
		for octet, ok := n.Children.FirstSet(); ok; octet, ok = n.Children.NextSetAfter(octet) {
			switch kid := n.Children.MustGet(octet).(type) {
			case *Node[T]:
				walk(kid, d+1, base.withOctet(d, octet).mask(d+1))
			case *Skip[T]:
				walk(kid.node, kid.depth, kid.base)
			}
		}
	}
	if root != nil {
		walk(root, 0, U128{})
	}
	return nodes
}

// ownedByPosition returns the nodes below root that the transaction owns,
// with their positions.
func ownedByPosition[T any](tw *TxnWriter[T], root *Node[T]) map[position]*Node[T] {
	owned := map[position]*Node[T]{}
	for pos, n := range nodesByPosition(root) {
		if _, ok := tw.w.owned[n]; ok {
			owned[pos] = n
		}
	}
	return owned
}

// checkNoRecopy checks that an update in a transaction copied no node the
// transaction owned already: every owned node of before must still be at
// its position below root, or no node is there any more. A merge removes
// a node, a split puts a new one above it, but a different node at the
// same position means the owned node was copied again. Its copy may even
// have replaced it in the owned set, so Owned alone doesn't show it.
func checkNoRecopy[T any](t *testing.T, what string, before map[position]*Node[T], root *Node[T]) {
	t.Helper()
	after := nodesByPosition(root)
	for pos, n := range before {
		if m, ok := after[pos]; ok && m != n {
			t.Fatalf("%s: the owned node at depth %d was copied again", what, pos.depth)
		}
	}
}

// countNewNodes returns the number of nodes reachable from root that are
// not reachable from base.
func countNewNodes[T any](root, base *Node[T]) int {
	old := map[*Node[T]]bool{}
	var walk func(n *Node[T], visit func(*Node[T]))
	walk = func(n *Node[T], visit func(*Node[T])) {
		visit(n)
		for _, kid := range n.Children.Items() {
			switch k := kid.(type) {
			case *Node[T]:
				walk(k, visit)
			case *Skip[T]:
				walk(k.node, visit)
			}
		}
	}
	walk(base, func(n *Node[T]) { old[n] = true })
	count := 0
	walk(root, func(n *Node[T]) {
		if !old[n] {
			count++
		}
	})
	return count
}

// TestTxnWriterReleasesMerged: a node removed by a merge leaves the set
// of owned nodes.
func TestTxnWriterReleasesMerged(t *testing.T) {
	t.Parallel()
	tw := NewTxnWriter[int]()
	var root *Node[int]
	// root and the node at depth 2 below 10.1, reached by a jump
	root, _ = tw.Insert(root, mpp("10.1.2.0/24"), 1)
	root, _ = tw.Insert(root, mpp("10.1.3.0/24"), 2)
	if got := tw.Owned(); got != 2 {
		t.Fatalf("after two inserts: %d owned nodes, want 2", got)
	}

	// the node at depth 2 keeps one fringe and is merged into a leaf
	var f Found[int]
	root.Find(mpp("10.1.3.0/24"), &f)
	root = tw.Delete(&f)
	if got := tw.Owned(); got != 1 {
		t.Fatalf("after the merge: %d owned nodes, want 1 (the root)", got)
	}
	if v, ok := root.Get(mpp("10.1.2.0/24")); !ok || v != 1 {
		t.Fatalf("Get 10.1.2.0/24 = %d, %v, want 1, true", v, ok)
	}
}

// TestTxnWriterReleasesEmptyRoot: a root left empty by a delete leaves the
// set of owned nodes, the transaction drops it. Without the release every
// empty-then-refill cycle in one transaction kept one more dead node.
func TestTxnWriterReleasesEmptyRoot(t *testing.T) {
	t.Parallel()
	tw := NewTxnWriter[int]()
	var root *Node[int]
	for cycle := range 3 {
		root, _ = tw.Insert(root, mpp("10.0.0.0/8"), cycle)
		var f Found[int]
		root.Find(mpp("10.0.0.0/8"), &f)
		root = tw.Delete(&f)
		if !root.IsEmpty() {
			t.Fatalf("cycle %d: root not empty after the delete", cycle)
		}
		if got := tw.Owned(); got != 0 {
			t.Fatalf("cycle %d: %d owned nodes, want 0", cycle, got)
		}
		root = nil // as Txn does: an empty IP version has no root
	}
}

// TestTxnWriterCopiesOnce: repeated updates on the same path copy the
// nodes of that path once, not once per update.
func TestTxnWriterCopiesOnce(t *testing.T) {
	t.Parallel()
	base := new(Node[int])
	for i, s := range []string{"10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/24", "10.1.2.128/25", "10.1.3.0/24", "192.168.0.0/16"} {
		base.Insert(mpp(s), i)
	}

	// pathNodes returns the nodes on the path to pfx below root: the
	// ancestors recorded by Find, then the node holding pfx
	pfx := mpp("10.1.2.128/25")
	pathNodes := func(root *Node[int]) []*Node[int] {
		var f Found[int]
		root.Find(pfx, &f)
		nodes := make([]*Node[int], 0, f.sp+1)
		for _, fr := range f.path[:f.sp] {
			nodes = append(nodes, fr.node)
		}
		return append(nodes, f.node)
	}

	tw := NewTxnWriter[int]()
	root := base
	var first []*Node[int]
	for i := range 100 {
		var f Found[int]
		root.Find(pfx, &f)
		root, _ = tw.Store(&f, i)

		// the first store copies the path, every further one reuses it:
		// the same nodes, not new copies that replace the old ones in the
		// owned set, which the count alone wouldn't see
		if i == 0 {
			first = pathNodes(root)
			continue
		}
		if got := pathNodes(root); !slices.Equal(got, first) {
			t.Fatalf("update %d: the path nodes changed, copied again", i)
		}
	}
	// path: root, node 10/8, node 10.1/16, node 10.1.2/24 -> 4 copies
	if len(first) != 4 {
		t.Fatalf("path of %d nodes, want 4", len(first))
	}
	if got := tw.Owned(); got != 4 {
		t.Fatalf("100 updates on one path: %d owned nodes, want 4", got)
	}
	if v, _ := root.Get(mpp("10.1.2.128/25")); v != 99 {
		t.Fatalf("value %d, want 99", v)
	}
	if v, _ := base.Get(mpp("10.1.2.128/25")); v != 3 {
		t.Fatalf("base value %d, want 3", v)
	}
}
