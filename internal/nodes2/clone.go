// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package nodes2

// Clone returns a deep copy of the trie below the root n: new nodes, and new
// leaf, fringe and skip objects, nothing is shared with n. A nil root
// returns nil.
//
// cloneFn copies a value. If it is nil, values are copied by assignment,
// which shares whatever they point to.
func (n *Node[T]) Clone(cloneFn func(T) T) *Node[T] {
	if n == nil {
		return nil
	}

	c := new(Node[T])

	// The prefix table: Clone gives the copy its own backing array and
	// clones the values with cloneFn, or copies them if it is nil.
	c.Prefixes = *n.Prefixes.Clone(cloneFn)

	// The slots: first a flat copy, then every slot content is replaced in
	// place by its clone.
	c.Children = *n.Children.Clone(nil)
	for _, kidPtr := range c.Children.AllPtr() {
		switch kid := (*kidPtr).(type) {
		case *Node[T]:
			*kidPtr = kid.Clone(cloneFn)

		case *Skip[T]:
			// a new skip with the same base and depth, to the cloned target
			*kidPtr = &Skip[T]{base: kid.base, depth: kid.depth, node: kid.node.Clone(cloneFn)}

		case *Leaf[T]:
			*kidPtr = &Leaf[T]{Value: cloneValue(kid.Value, cloneFn), Prefix: kid.Prefix}

		case *Fringe[T]:
			*kidPtr = &Fringe[T]{Value: cloneValue(kid.Value, cloneFn)}

		default:
			panic("logic error, wrong node type")
		}
	}
	return c
}

// cloneValue returns cloneFn(val), or val itself if cloneFn is nil.
func cloneValue[T any](val T, cloneFn func(T) T) T {
	if cloneFn == nil {
		return val
	}
	return cloneFn(val)
}
