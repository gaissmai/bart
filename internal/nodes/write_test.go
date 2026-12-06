// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes

import (
	"math/rand/v2"
	"net/netip"
	"testing"

	"github.com/gaissmai/bart/internal/tests/random"
)

// TestFindStoreDelete drives the building blocks of Modify with random
// prefixes: Find, then Store or Delete on the result. After each step the
// existence, the values, the invariants and the canonical form are checked.
func TestFindStoreDelete(t *testing.T) {
	t.Parallel()
	seeds, steps := uint64(20), 2000
	if testing.Short() {
		seeds = 3
	}

	for seed := range seeds {
		r := rand.New(rand.NewPCG(seed, 77))
		is4 := seed%2 == 0
		root := new(Node[int])
		m := model{}

		for step := range steps {
			pfx := random.ClusterPrefix(r, is4)
			var f Found[int]
			root.Find(pfx, &f)

			// Find must agree with the model
			wantVal, wantOK := m[pfx]
			gotVal, gotOK := f.Value()
			if gotOK != wantOK || f.Exists() != wantOK || (wantOK && gotVal != wantVal) {
				t.Fatalf("seed %d step %d: Find(%v) = %d,%v, want %d,%v", seed, step, pfx, gotVal, gotOK, wantVal, wantOK)
			}

			if r.IntN(3) == 0 {
				if wantOK {
					f.Delete()
					delete(m, pfx)
				}
			} else {
				if existed := f.Store(step); existed != wantOK {
					t.Fatalf("seed %d step %d: Store(%v) existed = %v, want %v", seed, step, pfx, existed, wantOK)
				}
				m[pfx] = step
			}

			if step%100 != 0 {
				continue
			}
			if got := checkInvariants(t, root, is4); got != len(m) {
				t.Fatalf("seed %d step %d: counted %d prefixes, want %d", seed, step, got, len(m))
			}
			for p, v := range m {
				if got, ok := root.Get(p); !ok || got != v {
					t.Fatalf("seed %d step %d: Get(%v) = %d,%v, want %d,true", seed, step, p, got, ok, v)
				}
			}

			// canonical form: the same structure as a trie built from scratch
			fresh := new(Node[int])
			for p, v := range m {
				fresh.Insert(p, v)
			}
			if got, want := dump(root, is4), dump(fresh, is4); got != want {
				t.Fatalf("seed %d step %d: not canonical\ngot:\n%s\nwant:\n%s", seed, step, got, want)
			}
		}
	}
}

// TestFindNotFound: Store after a failed Find inserts from the node where
// the search ended, for each way a search can end without a match.
func TestFindNotFound(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup []string
		pfx   string
	}{
		{"free slot", []string{"10.0.0.0/8"}, "192.168.0.0/16"},
		// /7 ends in the root stride, its table index is free; a /9 would go
		// on to the fringe in slot 10, the last case below
		{"missing table index", []string{"10.0.0.0/8"}, "10.0.0.0/7"},
		// the jump in slot 0x20 reaches depth 15, the /128 goes deeper but
		// the skipped octets differ: db9 against db8
		{"jump does not cover", []string{"2001:db8::1/128", "2001:db8::2/128"}, "2001:db9::1/128"},
		// the /32 ends at depth 4, above the jump target at depth 15
		{"pfx ends above jump target", []string{"2001:db8::1/128", "2001:db8::2/128"}, "2001:db8::/32"},
		{"other leaf in slot", []string{"10.1.2.0/23"}, "10.1.4.0/23"},
		{"fringe in slot, longer pfx", []string{"10.0.0.0/8", "10.1.0.0/16"}, "10.1.2.0/24"},
	} {
		root := new(Node[int])
		for i, s := range tc.setup {
			root.Insert(mpp(s), i)
		}
		pfx := mpp(tc.pfx)
		is4 := pfx.Addr().Is4()

		var f Found[int]
		root.Find(pfx, &f)
		if f.Exists() {
			t.Fatalf("%s: Find(%v) exists", tc.name, pfx)
		}
		if f.Store(99) {
			t.Fatalf("%s: Store reported an existing prefix", tc.name)
		}
		if v, ok := root.Get(pfx); !ok || v != 99 {
			t.Fatalf("%s: Get(%v) = %d,%v after Store", tc.name, pfx, v, ok)
		}
		checkInvariants(t, root, is4)

		// same structure as inserting from the root
		fresh := new(Node[int])
		for i, s := range tc.setup {
			fresh.Insert(mpp(s), i)
		}
		fresh.Insert(pfx, 99)
		if got, want := dump(root, is4), dump(fresh, is4); got != want {
			t.Fatalf("%s: got:\n%s\nwant:\n%s", tc.name, got, want)
		}
	}
}

// cloneVal is a value type with a Clone method, to see that Clone uses it.
type cloneVal struct{ p *int }

func (v cloneVal) Clone() cloneVal {
	if v.p == nil {
		return v
	}
	c := *v.p
	return cloneVal{&c}
}

func TestNodeClone(t *testing.T) {
	t.Parallel()
	var nilRoot *Node[int]
	if nilRoot.Clone(nil) != nil {
		t.Fatal("Clone of nil root is not nil")
	}

	r := rand.New(rand.NewPCG(5, 5))
	for _, is4 := range []bool{true, false} {
		root := new(Node[int])
		var pfxs []netip.Prefix
		for i := range 2000 {
			p := random.ClusterPrefix(r, is4)
			root.Insert(p, i)
			pfxs = append(pfxs, p)
		}
		before, beforeContents := dump(root, is4), contents(root, is4)

		c := root.Clone(nil)
		if got := dump(c, is4); got != before {
			t.Fatalf("clone differs:\n%s\nwant:\n%s", got, before)
		}

		// change the clone heavily, the original must stay as it was, in
		// structure and values: the updates store new values -i
		for i, p := range pfxs {
			if i%2 == 0 {
				c.Delete(p)
			} else {
				c.Insert(p, -i)
			}
		}
		if got := dump(root, is4); got != before {
			t.Fatalf("original changed by changes to the clone")
		}
		if got := contents(root, is4); got != beforeContents {
			t.Fatalf("values of the original changed by changes to the clone")
		}
		checkInvariants(t, c, is4)
	}

	// values are cloned with cloneFn: a fringe, a leaf and a table prefix,
	// the fringe and the leaf in different root slots, else slot 10 would
	// become a node and neither would stay a fringe or a leaf
	root := new(Node[cloneVal])
	one := 1
	root.Insert(mpp("192.0.0.0/8"), cloneVal{&one}) // fringe in root slot 192
	root.Insert(mpp("10.1.2.0/23"), cloneVal{&one}) // leaf in root slot 10
	root.Insert(mpp("0.0.0.0/0"), cloneVal{&one})   // root prefix table
	if _, ok := root.Children.MustGet(192).(*Fringe[cloneVal]); !ok {
		t.Fatalf("fixture: root slot 192 is %T, want a fringe", root.Children.MustGet(192))
	}
	if _, ok := root.Children.MustGet(10).(*Leaf[cloneVal]); !ok {
		t.Fatalf("fixture: root slot 10 is %T, want a leaf", root.Children.MustGet(10))
	}
	c := root.Clone(func(v cloneVal) cloneVal { return v.Clone() })
	for _, p := range []string{"192.0.0.0/8", "10.1.2.0/23", "0.0.0.0/0"} {
		v, _ := c.Get(mpp(p))
		*v.p = 42
	}
	if one != 1 {
		t.Fatal("cloned values share memory with the original")
	}
}
