// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

import (
	"math/rand/v2"
	"testing"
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

		for step := range steps {
			pfx := randPfx(r, is4)
			oldDump := ""
			if root != nil {
				oldDump = dump(root, is4)
			}
			old := root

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

			// the old version must be unchanged
			if old != nil && dump(old, is4) != oldDump {
				t.Fatalf("seed %d step %d: persistent op changed the old version", seed, step)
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
		}
	}
}
