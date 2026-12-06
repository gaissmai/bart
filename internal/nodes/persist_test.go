// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"fmt"
	"math/rand/v2"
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

// TestTxnWriterCopiesOnce: repeated updates on the same path copy the
// nodes of that path once, not once per update.
func TestTxnWriterCopiesOnce(t *testing.T) {
	t.Parallel()
	base := new(Node[int])
	for i, s := range []string{"10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/24", "10.1.2.128/25", "10.1.3.0/24", "192.168.0.0/16"} {
		base.Insert(mpp(s), i)
	}

	tw := NewTxnWriter[int]()
	root := base
	for i := range 100 {
		var f Found[int]
		pfx := mpp("10.1.2.128/25")
		root.Find(pfx, &f)
		root, _ = tw.Store(&f, i)
	}
	// path: root, node 10/8, node 10.1/16, node 10.1.2/24 -> 4 copies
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
