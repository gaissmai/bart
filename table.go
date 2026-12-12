// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"fmt"
	"io"
	"iter"
	"net/netip"
	"strings"
	"sync"

	"github.com/gaissmai/bart/internal/art"
	"github.com/gaissmai/bart/internal/lpm"
	"github.com/gaissmai/bart/internal/nodes"
	"github.com/gaissmai/bart/internal/value"
)

// maxDepth2 is the maximum trie depth of Table, 16 octets for IPv6.
const maxDepth2 = 16

// depthMask2 is used for bounds check elimination of depth indexed arrays.
const depthMask2 = maxDepth2 - 1

// maxDepth4 and depthMask4: the same for IPv4, 4 octets, see Lookup.
const (
	maxDepth4  = 4
	depthMask4 = maxDepth4 - 1
)

// Table is an IPv4 and IPv6 routing table with payload T.
//
// It is a BART multibit trie with 8-bit strides, leaf and fringe
// compression, and internal path compression: a node may hang directly
// below an ancestor several levels up, the skipped octets are stored on
// the edge. Long common paths, e.g. IPv6 host routes that differ only in
// the last octets, don't create chains of nodes. There are never more
// nodes than prefixes, independent of the prefix distribution. The
// structure is canonical: it depends only on the stored prefixes, not on
// the order of inserts and deletes.
//
// The methods by purpose:
//
//	changes in place     Insert, Delete, Modify, Union, Difference
//	persistent changes   InsertPersist, DeletePersist, ModifyPersist,
//	                     UnionPersist, DifferencePersist,
//	                     AggregatePersist, see Persistent updates
//	batches              Txn, see [Txn]
//	exact match          Get
//	longest prefix match Contains, Lookup, LookupPrefix, LookupPrefixLPM
//	related prefixes     Supernets, Subnets, OverlapsPrefix
//	two tables           Overlaps, Equal, Union
//	all prefixes         All, AllSorted, Size, Fprint, String
//	copy                 Clone
//
// The zero value is ready to use.
//
// A Table must not be copied by value; always pass by pointer, see Copies
// below. Nil pointers as receivers are forbidden and will panic.
//
// The Table is safe for concurrent reads, but concurrent reads and writes
// must be externally synchronized, or use persistent updates.
//
// IPv4-mapped IPv6 addresses and prefixes, e.g. ::ffff:192.0.2.0/120, are
// IPv6 for the table, they are not unmapped. Unmap them before use if they
// should match IPv4 prefixes.
//
// # Persistent updates
//
// InsertPersist, DeletePersist and ModifyPersist don't change the table,
// they return a new one. The new table copies only the nodes on the path
// of the prefix and shares everything else with the old one, so an update
// costs a few allocations, independent of the table size. Old versions
// stay valid and unchanged as long as they are referenced.
//
// This allows lock-free readers with a single writer, e.g. in a routing
// daemon: the writer publishes each new version atomically, readers use
// whatever version they loaded.
//
//	var current atomic.Pointer[bart.Table[Route]]
//	current.Store(new(bart.Table[Route]))
//
//	// writer, one goroutine
//	current.Store(current.Load().InsertPersist(pfx, route))
//
//	// readers, any number of goroutines, no locks
//	route, ok := current.Load().Lookup(ip)
//
// Values are not copied: all versions share them. If T is or contains a
// pointer, slice or map, never change a stored value in place, neither one
// returned by Get or Lookup nor the old value in a Modify callback; store a
// new value instead. Values without pointers, e.g. int or a plain struct,
// are copied anyway and need no care. A Clone method on T is not required
// for this; it is only used by [Table.Clone].
//
// Don't mix persistent updates or transactions with in place updates
// (Insert, Delete, Modify, Union, Difference) on versions that share nodes:
// an in place update would change the other versions. This holds for the
// argument of Union and Difference too: t.Union(o) and t.Difference(o)
// with an o that shares nodes with t, e.g. o from a persistent update of
// t, give wrong results, corrupt o and may panic.
//
// # Copies
//
// A copy of a Table by value shares all nodes with the original, but
// counts the prefixes separately. An in place update of one of them
// (Insert, Delete, Modify, Union, Difference) changes the nodes of the
// other too, and
// the sizes no longer match the content. To get an independent copy, use
// [Table.Clone]; to get a new version, use the persistent methods or
// [Table.Txn].
//
// Two checks catch copies:
//
//   - At compile time, go vet's copylocks check reports a copy, because a
//     Table contains a zero-length sync.Mutex array.
//   - At run time, the in place updates panic on a copy, see below.
//
// For the run time check, the first in place update stores the address of
// the Table in the Table itself, and every later one compares it with its
// receiver. A copy by value copies that field too, but lies at another
// address, so an in place update of the copy finds an address that is not
// its own:
//
//	original  at 0xc000100000, stored 0xc000100000: equal, ok
//	copy      at 0xc000200000, stored 0xc000100000: different, panic
//
// The original stays usable, only updates of the copy are blocked. Reading
// a copy and the persistent methods on it are harmless, they don't change
// the table, and are not checked; Lookup and Contains stay as fast as they
// are. The check costs one comparison of two pointers per in place update.
// A Lite contains its Table by value, so a copied Lite is caught the same
// way.
//
// The address is stored at the first update, not when the Table is made,
// because the zero value must be ready to use. So a copy made before the
// first in place update is not caught: both get their own address then.
// The same technique protects strings.Builder in the standard library.
type Table[T any] struct {
	// used by -copylocks checker from `go vet`.
	_ [0]sync.Mutex

	// the address of this Table, stored by the first in place update; a
	// copy by value carries the address of the original, see Copies and
	// copyCheck
	self *Table[T]

	// the root nodes, nil while empty
	root4 *nodes.Node[T]
	root6 *nodes.Node[T]

	// the number of prefixes in the routing table
	size4 int
	size6 int

	// set while Modify runs its callback, see copyCheck
	inModify bool
}

// copyCheck panics if t is a copy by value of a Table that was updated in
// place before, see Copies in [Table]. The first in place update stores
// the address of t, later ones compare it.
//
// It also panics on an in place update from a Modify callback: Modify
// changes the table at the position it found before the callback, an
// update in between would make that position stale.
func (t *Table[T]) copyCheck() {
	if t.inModify {
		panic("bart: Table updated in a Modify callback")
	}
	if t.self == nil {
		t.self = t
	} else if t.self != t {
		panic("bart: Table copied by value")
	}
}

// rootPtr returns a pointer to the root field for the IP version.
func (t *Table[T]) rootPtr(is4 bool) **nodes.Node[T] {
	if is4 {
		return &t.root4
	}
	return &t.root6
}

// Insert adds a pfx to the table, with given value val.
// If the prefix already exists, its value is updated.
// Invalid prefixes are silently ignored.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table[T]) Insert(pfx netip.Prefix, val T) {
	t.copyCheck()
	if !pfx.IsValid() {
		return
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	rp := t.rootPtr(is4)
	if *rp == nil {
		*rp = new(nodes.Node[T])
	}

	if (*rp).Insert(pfx, val) {
		return
	}

	if is4 {
		t.size4++
	} else {
		t.size6++
	}
}

// Delete removes the exact prefix pfx from the table.
// If pfx does not exist or is invalid, the table is left unchanged.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table[T]) Delete(pfx netip.Prefix) {
	t.copyCheck()
	if !pfx.IsValid() {
		return
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	rp := t.rootPtr(is4)
	if *rp == nil || !(*rp).Delete(pfx) {
		return
	}

	if is4 {
		t.size4--
	} else {
		t.size6--
	}

	// release an empty root
	if (*rp).IsEmpty() {
		*rp = nil
	}
}

// Get returns the value of the exact prefix pfx and whether it exists.
// It returns the zero value and false for an invalid prefix.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table[T]) Get(pfx netip.Prefix) (val T, exists bool) {
	if !pfx.IsValid() {
		return val, false
	}
	pfx = pfx.Masked()
	return t.root(pfx.Addr().Is4()).Get(pfx)
}

// Op is the decision of a Modify callback, what to do with the prefix.
type Op int

const (
	// OpKeep leaves the table unchanged: an existing prefix keeps its
	// value, a missing one stays missing. It is the zero value, so a
	// callback that returns no Op changes nothing.
	OpKeep Op = iota

	// OpStore inserts the prefix with the returned value, or updates it if
	// it exists.
	OpStore

	// OpDelete deletes the prefix if it exists; for a missing prefix it is
	// the same as OpKeep.
	OpDelete
)

// String returns the name of the Op.
func (op Op) String() string {
	switch op {
	case OpKeep:
		return "OpKeep"
	case OpStore:
		return "OpStore"
	case OpDelete:
		return "OpDelete"
	default:
		return fmt.Sprintf("Op(%d)", int(op))
	}
}

// Modify reads, changes or deletes the value of the exact prefix pfx in a
// single descent. The callback cb is called exactly once, with the current
// value (the zero value if missing) and whether pfx exists. It returns the
// new value and the operation to apply:
//
//	OpKeep    leave the table unchanged, the returned value is ignored
//	OpStore   insert pfx with the returned value, or update it
//	OpDelete  delete pfx if it exists, the returned value is ignored
//
// Modify returns the value of pfx after the operation and whether pfx
// exists then. An invalid prefix is ignored, cb is not called.
//
// Examples:
//
//	// count the hits per prefix, start at 1
//	tbl.Modify(pfx, func(n int, _ bool) (int, bart.Op) {
//		return n + 1, bart.OpStore
//	})
//
//	// insert only if missing
//	tbl.Modify(pfx, func(old Route, found bool) (Route, bart.Op) {
//		if found {
//			return old, bart.OpKeep
//		}
//		return route, bart.OpStore
//	})
//
//	// delete if expired
//	tbl.Modify(pfx, func(r Route, found bool) (Route, bart.Op) {
//		if found && r.Expired() {
//			return r, bart.OpDelete
//		}
//		return r, bart.OpKeep
//	})
//
// Compared to the delete flag of earlier versions of bart, whose callback
// returned (value, del bool), Op adds the outcome "keep an existing prefix
// unchanged", which a delete flag can't express, and Modify returns the
// result. ModifyPersist uses OpKeep to return the receiver without copying
// anything.
//
// cb must not modify the table: Insert, Delete, Modify or Union on t in
// cb panics, reads are allowed. Any other Op than the three above panics.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table[T]) Modify(pfx netip.Prefix, cb func(old T, found bool) (T, Op)) (val T, exists bool) {
	t.copyCheck()
	if !pfx.IsValid() {
		return val, false
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	rp := t.rootPtr(is4)

	// One descent: Find records where pfx is, or where the search ended,
	// and the path; Store and Delete continue from there. Without a root
	// there is nothing to find. The table stays unchanged until cb has
	// returned, a root is installed only for a store.
	var f nodes.Found[T]
	var old T
	var found bool
	if *rp != nil {
		(*rp).Find(pfx, &f)
		old, found = f.Value()
	}

	newVal, op := t.callModify(cb, old, found)

	switch op {
	case OpKeep:
		return old, found

	case OpStore:
		var existed bool
		if *rp == nil {
			*rp = new(nodes.Node[T])
			existed = (*rp).Insert(pfx, newVal)
		} else {
			existed = f.Store(newVal)
		}
		if !existed {
			t.sizeAdd(is4, 1)
		}
		return newVal, true

	case OpDelete:
		if found {
			f.Delete()
			// release an empty root, as Delete does
			if (*rp).IsEmpty() {
				*rp = nil
			}
			t.sizeAdd(is4, -1)
		}
		return val, false

	default:
		panic(fmt.Sprintf("bart: Modify callback returned invalid %v", op))
	}
}

// callModify calls the Modify callback cb, an in place update of t in cb
// panics, see copyCheck. The flag is reset also if cb panics.
func (t *Table[T]) callModify(cb func(old T, found bool) (T, Op), old T, found bool) (T, Op) {
	t.inModify = true
	defer func() { t.inModify = false }()
	return cb(old, found)
}

// InsertPersist is like Insert, but t isn't changed: it returns a new table
// with pfx inserted or updated, t stays as it was. Invalid prefixes are
// ignored, then t itself is returned.
//
// Only the nodes on the path of pfx are copied, everything else is shared
// between t and the new table, also the values. The cost is a few
// allocations per call, independent of the table size. See [Table] for
// the use with concurrent readers.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table[T]) InsertPersist(pfx netip.Prefix, val T) *Table[T] {
	if !pfx.IsValid() {
		return t
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	pt := t.shallowCopy()
	newRoot, exists := t.root(is4).InsertPersist(pfx, val)
	*pt.rootPtr(is4) = newRoot
	if !exists {
		pt.sizeAdd(is4, 1)
	}
	return pt
}

// DeletePersist is like Delete, but t isn't changed: it returns a new table
// without pfx, t stays as it was. If pfx doesn't exist or is invalid, t
// itself is returned, nothing is copied or allocated.
//
// See [Table.InsertPersist] for what is copied and shared.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table[T]) DeletePersist(pfx netip.Prefix) *Table[T] {
	if !pfx.IsValid() {
		return t
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()

	root := t.root(is4)
	if root == nil {
		return t
	}

	// read-only search first: no copies if there is nothing to delete
	var f nodes.Found[T]
	root.Find(pfx, &f)
	if !f.Exists() {
		return t
	}

	pt := t.shallowCopy()
	newRoot := f.DeletePersist()
	if newRoot.IsEmpty() {
		newRoot = nil // release an empty root, as Delete does
	}
	*pt.rootPtr(is4) = newRoot
	pt.sizeAdd(is4, -1)
	return pt
}

// ModifyPersist is like Modify, but t isn't changed: it returns a new table
// with the operation applied, t stays as it was, plus the value of pfx
// after the operation and whether pfx exists then.
//
// If the callback returns OpKeep, or OpDelete for a missing pfx, t itself
// is returned and no nodes are copied. The same for an invalid prefix, then
// cb isn't called.
//
// The callback gets the stored value itself, not a copy: t still holds it.
// If T is or contains a pointer, slice or map, the callback must not change
// the data behind it; it returns a new value instead, e.g. a changed copy:
//
//	pt, _, _ := t.ModifyPersist(pfx, func(old *Route, found bool) (*Route, Op) {
//		if !found {
//			return &Route{NextHops: []Hop{hop}}, OpStore // old is nil
//		}
//		r := old.Clone() // explicit copy, only where needed
//		r.NextHops = append(r.NextHops, hop)
//		return r, OpStore
//	})
//
// This differs from earlier versions of bart, where the callback got a
// clone if T had a Clone method.
//
// cb must not update t in place, e.g. with Insert, Delete, Modify or
// Union: ModifyPersist builds the new table from the path it found
// before the callback, an update of t in between can make the returned
// table, value and existence inconsistent with t and with each other.
// Unlike Modify, this isn't checked at runtime. Reads of t are fine, and
// so are persistent updates of t, they leave t unchanged.
//
// See [Table.InsertPersist] for what is copied and shared.
//
// The prefix is canonicalized using pfx.Masked().
func (t *Table[T]) ModifyPersist(pfx netip.Prefix, cb func(old T, found bool) (T, Op)) (pt *Table[T], val T, exists bool) {
	if !pfx.IsValid() {
		return t, val, false
	}
	pfx = pfx.Masked()
	is4 := pfx.Addr().Is4()
	root := t.root(is4)

	// read-only search, the old value for the callback
	var f nodes.Found[T]
	var old T
	var found bool
	if root != nil {
		root.Find(pfx, &f)
		old, found = f.Value()
	}
	newVal, op := cb(old, found)

	switch op {
	case OpKeep:
		return t, old, found

	case OpStore:
		pt = t.shallowCopy()
		var newRoot *nodes.Node[T]
		var existed bool
		if root == nil {
			newRoot, existed = root.InsertPersist(pfx, newVal)
		} else {
			newRoot, existed = f.StorePersist(newVal)
		}
		*pt.rootPtr(is4) = newRoot
		if !existed {
			pt.sizeAdd(is4, 1)
		}
		return pt, newVal, true

	case OpDelete:
		if !found {
			return t, val, false
		}
		pt = t.shallowCopy()
		newRoot := f.DeletePersist()
		if newRoot.IsEmpty() {
			newRoot = nil
		}
		*pt.rootPtr(is4) = newRoot
		pt.sizeAdd(is4, -1)
		return pt, val, false

	default:
		panic(fmt.Sprintf("bart: ModifyPersist callback returned invalid %v", op))
	}
}

// shallowCopy returns a new table that shares both roots with t. The
// persistent methods then replace the root they changed.
func (t *Table[T]) shallowCopy() *Table[T] {
	return &Table[T]{root4: t.root4, root6: t.root6, size4: t.size4, size6: t.size6}
}

// Clone returns a deep copy of the table: it shares no nodes with t or with
// any other version, later changes to either table don't affect the other.
// It copies all nodes, so it costs O(n) in time and memory.
//
// Use it for:
//
//   - Decoupling: a table from InsertPersist, DeletePersist, ModifyPersist,
//     UnionPersist, DifferencePersist, AggregatePersist or [Txn.Commit]
//     may share nodes with other versions and must not be updated in
//     place. Its clone shares nothing, in place updates (Insert, Delete,
//     Modify, Union, Difference) are allowed on it again.
//   - Snapshots of a table that is only updated in place, also when the
//     values are changed in place, e.g. counters: the clone keeps the state
//     of the moment, if T has a Clone method, see below.
//
// To get a next version with some changes, use [Table.Txn] instead: a
// transaction copies only the nodes it changes, not the whole table.
//
// If the value type T implements a method Clone() T, it is used to copy
// the values; otherwise values are copied by assignment, which shares
// whatever they point to. If Clone has a pointer receiver, it should handle
// nil receivers.
func (t *Table[T]) Clone() *Table[T] {
	cloneFn := value.CloneFnFactory[T]()
	return &Table[T]{
		root4: t.root4.Clone(cloneFn),
		root6: t.root6.Clone(cloneFn),
		size4: t.size4,
		size6: t.size6,
	}
}

// root returns the root node for the IP version, nil if empty.
func (t *Table[T]) root(is4 bool) *nodes.Node[T] {
	if is4 {
		return t.root4
	}
	return t.root6
}

// sizeAdd adds delta to the prefix count of the IP version.
func (t *Table[T]) sizeAdd(is4 bool, delta int) {
	if is4 {
		t.size4 += delta
	} else {
		t.size6 += delta
	}
}

// Contains reports whether any stored prefix covers the given IP address.
// It returns false for invalid IP addresses.
//
// Any IPv6 zone identifier is ignored.
//
// Like Lookup, but any match will do, so no backtracking is needed: the
// first node with a covering prefix, or a fringe or matching leaf, decides.
//
// The traversal is written here and not as method of the root node: that
// would cost a second, not inlinable function call per query.
func (t *Table[T]) Contains(ip netip.Addr) bool {
	// AsSlice already tells the IP version: 4 octets for IPv4, 16 for
	// IPv6, also for IPv4-mapped IPv6, nil for an invalid ip. So the
	// length is used wherever the version matters, no ip.Is4() calls.
	//
	// No is4 variable, on purpose. It would be live over the whole
	// function and occupy a register in the hot loop, and the compiler
	// may spill the current octet to the stack; on one test machine the
	// IPv6 miss lookup got about 25% slower. len(octets) costs nothing,
	// the loop needs the slice anyway.
	octets := ip.AsSlice()

	n := t.root6
	if len(octets) == 4 {
		n = t.root4
	}
	if octets == nil || n == nil {
		return false // invalid ip or empty table
	}

	// No mask d &= depthMask2 as in Lookup: there it removes the bounds
	// check on the stack array, here is none. octets has 4 or 16 bytes,
	// the check of octets[d] stays either way (-d=ssa/check_bce).
	d := 0
	for {
		octet := octets[d]

		// Any prefix in this stride that covers the octet? OctetToIdx is
		// the index of the /7 that contains the octet, the most specific
		// prefix a table can hold. LookupTbl[idx] is the bitset of idx and
		// all its ancestors, i.e. all table prefixes that cover the octet;
		// any overlap with the stored prefixes is a match.
		if n.Prefixes.Len() != 0 && n.Prefixes.Overlaps(&lpm.LookupTbl[art.OctetToIdx(octet)]) {
			return true
		}

		anyKid, ok := n.Children.Get(octet)
		if !ok {
			return false
		}

		switch kid := anyKid.(type) {
		case *nodes.Node[T]:
			n, d = kid, d+1

		case *nodes.Fringe[T]:
			// a fringe covers everything below its slot
			return true

		case *nodes.Leaf[T]:
			// A leaf is the only entry in its slot, nothing else below.
			//
			// netip.Prefix.Contains is false for an address with zone,
			// strip it. Done here and not in a helper function: that would
			// not be inlinable. netip.Addr.WithZone("") isn't either,
			// PrefixFrom drops the zone and is.
			//
			// netip.Prefix.Contains itself is not inlined (cost 182), the
			// only real call in the trie walk. An inlined replacement for
			// the known IP version without zone was measured in Dec 2026:
			// no gain, IPv6 misses were 2-5% slower (larger hot loop).
			// So was the check of the frozen table, nodes.CoversBits on the
			// octets with the base from the stored prefix, which leaves ip
			// dead after AsSlice: neutral, Lookup about 2% faster, Contains
			// about 1% slower (EPYC 9275F). In the frozen table it made the
			// lookups 6% faster, the walk of a Table is dominated by other
			// costs: the type switch on the slot, the pointer chasing.
			if len(octets) == 16 {
				ip = netip.PrefixFrom(ip, 0).Addr()
			}
			return kid.Prefix.Contains(ip)

		case *nodes.Skip[T]:
			// The skipped octets must match, otherwise nothing below the
			// jump covers ip, and nothing else is in this slot.
			// Converted on each jump, not cached in a variable live over
			// the whole loop: jumps are rare, a cache costs registers.
			// Converted from the octets we already hold, this saves the
			// copy of netip.Addr.As4/As16.
			if !kid.Covers(nodes.OctetsToU128(octets)) {
				return false
			}
			n, d = kid.Target(), kid.Depth()

		default:
			panic("logic error, wrong node type")
		}
	}
}

// Lookup performs a longest-prefix match (LPM) lookup for the given address.
// It returns the associated value and true if a matching prefix is found.
// It returns the zero value and false for invalid IP addresses or if no
// prefix contains the address.
//
// Any IPv6 zone identifier is ignored.
//
// Phase 1 descends as deep as possible along ip and pushes every node on a
// stack. A fringe or a matching leaf ends the search at once: it is the only
// entry in its slot and more specific than every prefix in the nodes above.
// Phase 2 backtracks through the stack, the deepest prefix table with a
// covering prefix holds the longest match.
//
// Every node on the stack is on the path of ip: jumps are verified before
// descending. That's what makes the early returns in phase 1 correct.
//
// The traversal is written here and not as method of the root node, see
// Contains.
func (t *Table[T]) Lookup(ip netip.Addr) (val T, ok bool) {
	// the IP version from the octets, no is4 variable, see Contains
	octets := ip.AsSlice()

	n := t.root6
	if len(octets) == 4 {
		n = t.root4
	}
	if octets == nil || n == nil {
		return val, false // invalid ip or empty table
	}

	// IPv6 and IPv4 have each their own copy of the walk, only for the
	// size of the stack: it is zeroed on every call, 4 nodes for IPv4
	// instead of 16. Not a helper function per version: it would not be
	// inlined, and a call costs about as much as the zeroing. The comments
	// in the IPv6 walk hold for both.
	if len(octets) == 16 {
		// Stack indexed by depth as in the former table without path
		// compression. Depths skipped by a jump simply stay nil and are
		// ignored when backtracking.
		var stack [maxDepth2]*nodes.Node[T]

		// ---- phase 1: descend ----
		d := 0
	LOOP6:
		for {
			d &= depthMask2 // BCE
			stack[d] = n

			anyKid, found := n.Children.Get(octets[d])
			if !found {
				break
			}

			switch kid := anyKid.(type) {
			case *nodes.Node[T]:
				n, d = kid, d+1

			case *nodes.Fringe[T]:
				return kid.Value, true

			case *nodes.Leaf[T]:
				// strip the zone for netip.Prefix.Contains, see Contains
				ip = netip.PrefixFrom(ip, 0).Addr()
				if kid.Prefix.Contains(ip) {
					return kid.Value, true
				}
				// the leaf is the only entry in this slot, nothing deeper
				break LOOP6

			case *nodes.Skip[T]:
				// Converted on each jump, not cached in a variable live
				// over the whole loop: jumps are rare, a cache costs
				// registers. Converted from the octets we already hold,
				// this saves the copy of netip.Addr.As4/As16.
				if !kid.Covers(nodes.OctetsToU128(octets)) {
					// ip is not below the jump target, nothing deeper
					break LOOP6
				}
				n, d = kid.Target(), kid.Depth()

			default:
				panic("logic error, wrong node type")
			}
		}

		// ---- phase 2: backtrack for the longest prefix match ----
		for ; d >= 0; d-- {
			d &= depthMask2 // BCE
			n = stack[d]
			if n == nil || n.Prefixes.Len() == 0 {
				continue
			}
			// As in Contains, LookupTbl gives all table prefixes that
			// cover the octet. In the ART tree a longer prefix has a
			// higher index, so the highest index in the intersection with
			// the stored prefixes (AndTop) is the longest match in this
			// stride.
			if top, hit := n.Prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octets[d])]); hit {
				return n.Prefixes.MustGet(top), true
			}
		}
		return val, false
	}

	// ---- IPv4: the same walk with a stack of 4 nodes ----
	var stack [maxDepth4]*nodes.Node[T]
	d := 0
LOOP4:
	for {
		d &= depthMask4 // BCE
		stack[d] = n

		anyKid, found := n.Children.Get(octets[d])
		if !found {
			break
		}

		switch kid := anyKid.(type) {
		case *nodes.Node[T]:
			n, d = kid, d+1

		case *nodes.Fringe[T]:
			return kid.Value, true

		case *nodes.Leaf[T]:
			// IPv4 has no zone
			if kid.Prefix.Contains(ip) {
				return kid.Value, true
			}
			break LOOP4

		case *nodes.Skip[T]:
			if !kid.Covers(nodes.OctetsToU128(octets)) {
				break LOOP4
			}
			n, d = kid.Target(), kid.Depth()

		default:
			panic("logic error, wrong node type")
		}
	}

	for ; d >= 0; d-- {
		d &= depthMask4 // BCE
		n = stack[d]
		if n == nil || n.Prefixes.Len() == 0 {
			continue
		}
		if top, hit := n.Prefixes.AndTop(&lpm.LookupTbl[art.OctetToIdx(octets[d])]); hit {
			return n.Prefixes.MustGet(top), true
		}
	}
	return val, false
}

// LookupPrefix searches the table for the longest stored prefix that
// covers the whole query pfx: a stored prefix equal to pfx or a supernet of
// it. It returns the value of that stored prefix and ok=true, or ok=false
// if no stored prefix covers pfx. Stored prefixes longer than pfx (its
// subnets) never match, even if they overlap it.
//
// Example: with 10.0.0.0/8 and 10.1.0.0/16 stored, the query 10.1.2.0/24
// returns the value of 10.1.0.0/16, the query 10.0.0.0/12 that of
// 10.0.0.0/8, the query 10.0.0.0/7 nothing.
//
// The query pfx is canonicalized using pfx.Masked().
func (t *Table[T]) LookupPrefix(pfx netip.Prefix) (val T, ok bool) {
	_, val, ok = t.lookupPrefixLPM(pfx, false)
	return val, ok
}

// LookupPrefixLPM is like LookupPrefix, but also returns the stored prefix
// that matched, as lpmPfx; in the example of LookupPrefix, 10.1.0.0/16 for
// the query 10.1.2.0/24. lpmPfx is rebuilt from the query and the position
// of the match, which costs a little; use LookupPrefix if only the value is
// needed.
//
// The query pfx is canonicalized using pfx.Masked().
func (t *Table[T]) LookupPrefixLPM(pfx netip.Prefix) (lpmPfx netip.Prefix, val T, ok bool) {
	return t.lookupPrefixLPM(pfx, true)
}

// lookupPrefixLPM is the implementation of LookupPrefix and LookupPrefixLPM,
// withLPM selects whether the matching prefix is rebuilt.
//
// It works like Lookup, with the address of pfx as ip, but must not match
// anything longer than pfx. The prefix ends in the stride of depth
// lastDepth, with lastBits bits in that stride:
//
//   - The descent stops at lastDepth at the latest; everything below that
//     node is longer than pfx.
//   - A leaf or fringe above lastDepth matches only if it is not longer
//     than pfx.
//   - A jump is taken only if its target is not deeper than lastDepth and
//     covers the address, like in Lookup. A deeper target holds only
//     entries longer than pfx.
//   - When backtracking, the node at lastDepth is searched with the ART
//     index of the last bits of pfx, all nodes above with the index of the
//     whole octet, as in Lookup.
func (t *Table[T]) lookupPrefixLPM(pfx netip.Prefix, withLPM bool) (lpmPfx netip.Prefix, val T, ok bool) {
	if !pfx.IsValid() {
		return lpmPfx, val, false
	}
	pfx = pfx.Masked()

	// a netip.Prefix has no zone, Leaf.Contains below needs no stripping
	ip := pfx.Addr()
	octets := ip.AsSlice()
	bits := pfx.Bits()

	n := t.root6
	if len(octets) == 4 {
		n = t.root4
	}
	if n == nil {
		return lpmPfx, val, false // empty table
	}

	// lastDepth: the depth of the stride that holds the last bits of pfx,
	// lastBits: the number of these bits, 0..7. Example: /20 → depth 2,
	// 4 bits. For /32 and /128 lastDepth is one past the last octet; the
	// descent ends earlier anyway, there are no nodes at that depth.
	lastDepth, lastBits := bits>>3, uint8(bits&7)

	var stack [maxDepth2]*nodes.Node[T]

	// ---- phase 1: descend, at most down to lastDepth ----
	d := 0
LOOP:
	for {
		d &= depthMask2 // BCE
		stack[d] = n
		if d == lastDepth {
			break // all children are longer than pfx
		}

		anyKid, found := n.Children.Get(octets[d])
		if !found {
			break
		}

		switch kid := anyKid.(type) {
		case *nodes.Node[T]:
			n, d = kid, d+1

		case *nodes.Fringe[T]:
			// d < lastDepth, so the fringe with 8(d+1) bits is not longer
			// than pfx, and it lies on the path of pfx: a match. Nothing
			// else is in this slot, so it is the longest one.
			fringeBits := (d + 1) << 3
			if withLPM {
				lpmPfx = netip.PrefixFrom(ip, fringeBits).Masked()
			}
			return lpmPfx, kid.Value, true

		case *nodes.Leaf[T]:
			if kid.Prefix.Bits() <= bits && kid.Prefix.Contains(ip) {
				return kid.Prefix, kid.Value, true
			}
			// the leaf is the only entry in this slot, nothing deeper
			break LOOP

		case *nodes.Skip[T]:
			// a target deeper than lastDepth holds only longer prefixes
			if kid.Depth() > lastDepth || !kid.Covers(nodes.OctetsToU128(octets)) {
				break LOOP
			}
			n, d = kid.Target(), kid.Depth()

		default:
			panic("logic error, wrong node type")
		}
	}

	// ---- phase 2: backtrack for the longest prefix match ----
	for ; d >= 0; d-- {
		d &= depthMask2 // BCE
		n = stack[d]
		if n == nil || n.Prefixes.Len() == 0 {
			continue
		}

		// At lastDepth only the prefixes covering the last bits of pfx
		// qualify: the index of pfx in this stride. Above, pfx covers the
		// whole octet, so the index of the octet, as in Lookup.
		var idx uint8
		if d == lastDepth {
			idx = art.PfxToIdx(octets[d], lastBits)
		} else {
			idx = art.OctetToIdx(octets[d])
		}

		top, hit := n.Prefixes.AndTop(&lpm.LookupTbl[idx])
		if !hit {
			continue
		}
		val = n.Prefixes.MustGet(top)
		if withLPM {
			// the length from depth and index, the address from pfx
			lpmPfx = netip.PrefixFrom(ip, int(art.PfxBits(d, top))).Masked()
		}
		return lpmPfx, val, true
	}
	return lpmPfx, val, false
}

// Supernets returns an iterator over all stored prefixes that cover the
// whole query pfx: a stored prefix equal to pfx and all stored supernets of
// pfx, the longest first. The first one yielded is the match of
// [Table.LookupPrefixLPM]. Stored prefixes longer than pfx are never
// yielded.
//
// Example: with 0.0.0.0/0, 10.0.0.0/8, 10.1.0.0/16 and 10.1.2.0/24 stored,
// the query 10.1.0.0/16 yields 10.1.0.0/16, 10.0.0.0/8 and 0.0.0.0/0.
//
//	for super, val := range tbl.Supernets(pfx) {
//		fmt.Println(pfx, "is covered by", super, val)
//	}
//
// The query pfx is canonicalized using pfx.Masked(); an invalid pfx yields
// nothing. The table must not be modified during the iteration.
func (t *Table[T]) Supernets(pfx netip.Prefix) iter.Seq2[netip.Prefix, T] {
	// Kept small with a single closure, so that the compiler inlines it
	// into the range loop of the caller: then neither the closure nor the
	// loop body escapes, the iteration doesn't allocate.
	return func(yield func(netip.Prefix, T) bool) {
		if !pfx.IsValid() {
			return
		}
		query := pfx.Masked()
		t.root(query.Addr().Is4()).Supernets(query, yield)
	}
}

// Subnets returns an iterator over all stored prefixes covered by the query
// pfx: a stored prefix equal to pfx and all stored subnets of pfx, in
// canonical CIDR order as [Table.AllSorted]. pfx itself need not be
// stored. Stored prefixes shorter than pfx are never yielded, even if they
// cover it.
//
// Example: with 10.0.0.0/8, 10.1.0.0/16, 10.1.2.0/24 and 10.2.0.0/16
// stored, the query 10.1.0.0/16 yields 10.1.0.0/16 and 10.1.2.0/24.
//
//	for sub, val := range tbl.Subnets(pfx) {
//		fmt.Println(sub, "is inside", pfx, val)
//	}
//
// The query pfx is canonicalized using pfx.Masked(); an invalid pfx yields
// nothing. The table must not be modified during the iteration.
func (t *Table[T]) Subnets(pfx netip.Prefix) iter.Seq2[netip.Prefix, T] {
	// Kept small with a single closure, so that the compiler inlines it
	// into the range loop of the caller: then neither the closure nor the
	// loop body escapes, the iteration doesn't allocate.
	return func(yield func(netip.Prefix, T) bool) {
		if !pfx.IsValid() {
			return
		}
		query := pfx.Masked()
		t.root(query.Addr().Is4()).Subnets(query, yield)
	}
}

// OverlapsPrefix reports whether any stored prefix overlaps the query pfx,
// i.e. shares at least one address with it: a stored prefix equal to pfx,
// a stored supernet or a stored subnet of pfx. It is true exactly if
// [Table.LookupPrefix] finds something or [Table.Subnets] yields
// something, but needs only one descent.
//
// Example: with 10.1.0.0/16 stored, the queries 10.0.0.0/8 (a supernet),
// 10.1.0.0/16 and 10.1.2.0/24 (a subnet) overlap, 10.2.0.0/16 doesn't.
//
// The query pfx is canonicalized using pfx.Masked(); an invalid pfx
// overlaps nothing.
func (t *Table[T]) OverlapsPrefix(pfx netip.Prefix) bool {
	if !pfx.IsValid() {
		return false
	}
	pfx = pfx.Masked()
	return t.root(pfx.Addr().Is4()).OverlapsPrefix(pfx)
}

// Equal reports whether t and o hold the same prefixes with equal values.
//
// If T has a method Equal(T) bool, it compares the values, otherwise ==.
// This is decided on T, as for Clone: for an interface type T, e.g.
// Table[any], it is always ==, whatever the stored values implement. With
// a value type that is not comparable and has no Equal method, it panics
// as soon as two values are compared. If T is a pointer type, a nil value
// calls Equal with a nil receiver: with a pointer receiver Equal should
// handle that, with a value receiver it panics. An Equal
// method on a pointer type allocates nothing; on a value type, e.g. a
// struct, every comparison allocates a few bytes, the value is boxed into
// an interface for the method call. This holds for AggregatePersist too.
//
// Versions from persistent updates or transactions share most of their
// nodes. Shared parts are equal without comparing them, so comparing two
// versions costs only the parts where they differ. For values that are not
// equal to themselves, e.g. a NaN, or that are not comparable, the result
// then depends on the sharing: a shared value counts as equal and does not
// panic, the same value in an unshared part is compared.
func (t *Table[T]) Equal(o *Table[T]) bool {
	if t == o {
		return true
	}
	if t.size4 != o.size4 || t.size6 != o.size6 {
		return false
	}
	return t.root4.Equal(o.root4) && t.root6.Equal(o.root6)
}

// Overlaps reports whether any stored prefix of t overlaps any stored
// prefix of o, i.e. shares at least one address with it: equal prefixes,
// or one is a supernet of the other.
//
// Example: a table with 10.0.0.0/8 overlaps a table with 10.1.2.0/24, a
// table with 10.1.0.0/16 doesn't overlap one with 10.2.0.0/16.
func (t *Table[T]) Overlaps(o *Table[T]) bool {
	return t.Overlaps4(o) || t.Overlaps6(o)
}

// Overlaps4 is like [Table.Overlaps] but only for the IPv4 prefixes.
func (t *Table[T]) Overlaps4(o *Table[T]) bool {
	return t.root4.Overlaps(o.root4, true)
}

// Overlaps6 is like [Table.Overlaps] but only for the IPv6 prefixes.
func (t *Table[T]) Overlaps6(o *Table[T]) bool {
	return t.root6.Overlaps(o.root6, false)
}

// Union inserts all prefixes of o into t, in place. For a prefix stored in
// both tables the value of o wins.
//
// Values are not copied: t and o share them afterwards, see Persistent
// updates in the type documentation. Unlike earlier versions of bart, a
// Clone method on T is not used.
//
// Union inserts the prefixes of o one by one; it is meant for occasional
// use, not optimized for speed. o must not share nodes with t, e.g. o from
// a persistent update of t: the inserts would change o while it is read,
// with wrong results, a corrupted o and possibly a panic. Use UnionPersist
// or a clone of o then.
func (t *Table[T]) Union(o *Table[T]) {
	t.copyCheck()
	if t == o {
		return
	}
	for pfx, val := range o.All() {
		t.Insert(pfx, val)
	}
}

// AggregatePersist returns a new table with the same lookups and fewer or
// equally many prefixes: for every address, [Table.Contains] and
// [Table.Lookup] give the same result as with t. t isn't changed. Use it
// to build a compact table for lookups, a forwarding table, from a full
// one: a routing table with few distinct next hops shrinks the most, a
// table with a different value per prefix hardly.
//
// The rules, applied bottom up node by node, repeatedly:
//
//  1. Covered: a prefix whose nearest covering prefix has the same value is
//     removed, its addresses find that one, e.g. 10.1.0.0/16 next to
//     10.0.0.0/8 with the same value.
//  2. Adjacent: two sibling prefixes of equal length with the same value,
//     that together form their parent, are replaced by the parent with
//     that value, e.g. 192.168.0.0/25 and 192.168.0.128/25 by
//     192.168.0.0/24. A parent already stored is overwritten: the two
//     halves cover all of its addresses.
//
// The rules don't pick a new value for a cover just to save exceptions
// below it; a cover only changes when its two halves merge (rule 2). So
// the result is not always the smallest table with the same lookups:
// 10.0.0.0/24 with A and its four /26 with B, B, B, A become 10.0.0.0/24
// with A, 10.0.0.0/25 and 10.0.0.128/26 with B; 10.0.0.0/24 with B and
// 10.0.0.192/26 with A would do too. The smallest table is found by ORTC (Draves et al., "Constructing
// Optimal IP Routing Tables", INFOCOM 1999), which does retune covers.
// Without values, for [Lite], the rules give the smallest table.
//
// The stored prefixes change, so Get, Size, All, Subnets, Supernets,
// LookupPrefix and LookupPrefixLPM see the aggregated ones.
//
// The new table shares all unchanged nodes with t, only the changed ones
// are copied. If nothing can be aggregated, it returns t itself. For
// [Lite], with no values, it is [Lite.AggregatePersist].
//
// Values are compared with == unless T has an Equal method, see
// [Table.Equal]; all of the above holds for ==. As there, a type that is
// neither comparable nor has an Equal method panics as soon as two values
// are compared. With an Equal method:
//
//   - Lookup gives a value equal by Equal, not necessarily the identical
//     one. A merged prefix gets the value of its first half, the addresses
//     of a removed prefix find the value of its cover: if Equal ignores a
//     part of the value, e.g. a metric, Lookup may afterwards return the
//     route of the cover with the same next hop but another metric.
//   - Equal must be symmetric and transitive: if a equals b, b equals a,
//     and if also b equals c, a equals c. The rules are applied step by
//     step and compare in both directions, a merge the first half with the
//     second, a removal a prefix with its cover. An Equal with a tolerance,
//     e.g. |a-b| <= 1, could chain 2, 1 and 0 and change a lookup from 2 to
//     0; an Equal like "is a subset of" could merge {} and {y} into {},
//     then remove it below a cover {x}, and change a lookup from {y} to {x}.
func (t *Table[T]) AggregatePersist() *Table[T] {
	root4, size4 := t.root4.AggregatePersist(true, t.size4)
	root6, size6 := t.root6.AggregatePersist(false, t.size6)
	if root4 == t.root4 && root6 == t.root6 {
		return t // nothing to aggregate
	}
	return &Table[T]{root4: root4, root6: root6, size4: size4, size6: size6}
}

// UnionPersist is the persistent Union: t isn't changed, it returns a new
// table with all prefixes of t and o. For a prefix stored in both tables
// the value of o wins. If o is empty, it returns t itself.
//
// It runs as a transaction, see [Table.Txn]: each node of t is copied at
// most once. Values are shared, as with Union.
func (t *Table[T]) UnionPersist(o *Table[T]) *Table[T] {
	if t == o || o.Size() == 0 {
		return t
	}
	tx := t.Txn()
	tx.Union(o)
	return tx.Commit()
}

// Difference removes the addresses of o from t, in place: afterwards, for
// every address that o doesn't contain, Lookup gives the same as before,
// for every address that o contains it finds nothing. The values of o
// don't matter. See [Table.DifferencePersist] for how prefixes are split
// and which values the parts get.
//
// It works prefix by prefix of o, as Union does: its cost grows with the
// size of o and the number of prefixes of t inside o, not with the size of
// t. As for Union, o must not share nodes with t, e.g. o from a persistent
// update of t: the changes would change o while it is read, with wrong
// results, a corrupted o and possibly a panic. Use DifferencePersist or a
// clone of o then.
func (t *Table[T]) Difference(o *Table[T]) {
	t.copyCheck()
	if t == o {
		t.root4, t.root6, t.size4, t.size6 = nil, nil, 0, 0
		return
	}
	differenceInto(t, func() *Table[T] { return t }, o)
}

// DifferencePersist returns a new table without the addresses of o: for
// every address ip that o doesn't contain, the result's Lookup gives the
// same as t.Lookup(ip), for every address that o contains it finds
// nothing. The values of o don't matter, only its prefixes. t and o aren't
// changed.
//
// A prefix of t that o doesn't touch stays as it is. A prefix of t that o
// covers completely is removed. A prefix of t that covers prefixes of o is
// split into the smallest set of prefixes around them:
//
//	10.0.0.0/8 minus 10.1.0.0/16 =
//	  10.0.0.0/16, 10.2.0.0/15, 10.4.0.0/14, 10.8.0.0/13,
//	  10.16.0.0/12, 10.32.0.0/11, 10.64.0.0/10, 10.128.0.0/9
//
// Each of the new prefixes gets the value of the longest prefix of t that
// covers it, not simply the value of the prefix that was split: with
// 10.0.0.0/8 → A and 10.1.0.0/16 → B, minus 10.1.2.0/24, the new
// 10.1.3.0/24 gets B, as every address in it had B before.
//
// So the result may hold prefixes that are in neither table, and more
// prefixes than t: removing one /32 from 0.0.0.0/0 leaves 32 prefixes, one
// /128 from ::/0 leaves 128. The result is not aggregated, see
// [Table.AggregatePersist].
//
// Use it to remove e.g. bogons from a routing table, or denied networks
// from an access list, see [Lite.DifferencePersist]. It works prefix by
// prefix of o, so its cost grows with the size of o and the number of
// prefixes of t inside o, not with the size of t.
//
// It runs as a transaction, see [Table.Txn]: the new table shares all
// unchanged nodes with t, values are shared, as with Union. If no address
// of t is contained in o, it returns t itself.
func (t *Table[T]) DifferencePersist(o *Table[T]) *Table[T] {
	// Nothing in common: the difference is t, returned without a copy, so
	// d == t tells cheaply that nothing changed, as with UnionPersist.
	if !t.Overlaps(o) {
		return t
	}
	if t == o {
		return new(Table[T]) // all of t is in o
	}
	tx := t.Txn()
	differenceInto(tx, func() *Table[T] { v := tx.view(); return &v }, o)
	return tx.Commit()
}

// prefixEditor is what differenceInto changes: a Table in place or a Txn.
type prefixEditor[T any] interface {
	Insert(pfx netip.Prefix, val T)
	Delete(pfx netip.Prefix)
}

// differenceInto removes the addresses of o from the table behind ed. view
// returns the current state of that table for reading; for a Txn it is a
// view on its current roots, the state after the previous prefixes of o.
//
// For each prefix q of o, in any order:
//
//   - every prefix of the table inside q, q itself included, is deleted;
//   - every prefix C of the table that covers q, longer ones first, is
//     replaced by the siblings along the path from C down to q: at every
//     length from C to q the half that doesn't lead to q. They cover C
//     minus q exactly, and each is the largest prefix inside C beside q.
//
// 10.0.0.0/8 minus 10.1.0.0/16: the path from /8 to /16 has 8 steps, the
// siblings are 10.128.0.0/9, 10.64.0.0/10, ..., 10.0.0.0/16.
//
// Afterwards the table is again correct without the addresses of q, and
// the next q works on that state; so the order of o doesn't matter.
func differenceInto[T any](ed prefixEditor[T], view func() *Table[T], o *Table[T]) {
	type entry struct {
		pfx netip.Prefix
		val T
	}
	var dels []netip.Prefix
	var adds []entry

	for q := range o.All() {
		v := view()
		if !v.OverlapsPrefix(q) {
			continue // nothing of the table in q, nothing above it
		}

		// Collect first, change afterwards: the table must not change
		// while its iterators run.
		dels, adds = dels[:0], adds[:0]

		for pfx := range v.Subnets(q) {
			dels = append(dels, pfx)
		}

		// The covers come longest first. A cover C only fills the steps
		// down to the next longer cover, below that the longer one fills
		// them: its value is the right one there. In the steps of C no
		// other prefix of the table covers a sibling, any such prefix
		// would cover q too and be a cover in between, so a sibling gets
		// the value of C, unless the table holds the sibling itself.
		longer := q.Bits()
		for c, val := range v.Supernets(q) {
			if c.Bits() == q.Bits() {
				continue // q itself, in the subnets above
			}
			dels = append(dels, c)
			for bits := c.Bits(); bits < longer; bits++ {
				lo, hi := halves(netip.PrefixFrom(q.Addr(), bits).Masked())
				sibling := hi
				if hi.Contains(q.Addr()) {
					sibling = lo
				}
				if _, ok := v.Get(sibling); ok {
					continue // stored itself, keeps its value
				}
				adds = append(adds, entry{sibling, val})
			}
			longer = c.Bits()
		}

		// no sibling is one of the deleted prefixes, so the order of
		// deletes and inserts doesn't matter
		for _, pfx := range dels {
			ed.Delete(pfx)
		}
		for _, e := range adds {
			ed.Insert(e.pfx, e.val)
		}
	}
}

// halves returns the two halves of pfx, one bit longer. pfx must be
// shorter than the address length and masked.
//
// The halves differ in the first bit after the prefix, bit number bits,
// counted from the most significant bit of the address: lo has it 0, as
// pfx itself, hi has it 1. E.g. 10.0.0.0/8 has the halves 10.0.0.0/9 and
// 10.128.0.0/9.
func halves(pfx netip.Prefix) (lo, hi netip.Prefix) {
	bits := pfx.Bits()
	addr := pfx.Addr().AsSlice()

	// Set bit number bits: it is in byte bits/8, at position bits%8 from
	// the left of that byte, 0x80 is the leftmost bit of a byte. For
	// 10.0.0.0/8: byte 1, position 0, mask 0x80 = 10000000₂, so
	// 10.0.0.0 becomes 10.128.0.0. For a /9: byte 1, position 1, 0x40.
	addr[bits/8] |= 0x80 >> (bits % 8)

	hiAddr, _ := netip.AddrFromSlice(addr)
	return netip.PrefixFrom(pfx.Addr(), bits+1), netip.PrefixFrom(hiAddr, bits+1)
}

// All returns an iterator over all prefixes and values of the table, IPv4
// first, in no particular order; it is faster than [Table.AllSorted].
//
// The table must not be modified during the iteration.
func (t *Table[T]) All() iter.Seq2[netip.Prefix, T] {
	return func(yield func(netip.Prefix, T) bool) {
		// yield passed on, no range loop in between: one call less per
		// prefix
		_ = t.root4.Walk(true, yield) && t.root6.Walk(false, yield)
	}
}

// All4 is like [Table.All] but only for the IPv4 prefixes.
func (t *Table[T]) All4() iter.Seq2[netip.Prefix, T] {
	return func(yield func(netip.Prefix, T) bool) {
		t.root4.Walk(true, yield)
	}
}

// All6 is like [Table.All] but only for the IPv6 prefixes.
func (t *Table[T]) All6() iter.Seq2[netip.Prefix, T] {
	return func(yield func(netip.Prefix, T) bool) {
		t.root6.Walk(false, yield)
	}
}

// AllSorted returns an iterator over all prefixes and values of the table,
// IPv4 first, in canonical CIDR order: by address, for equal addresses the
// shorter prefix first. Every supernet comes before its subnets.
//
// The table must not be modified during the iteration.
func (t *Table[T]) AllSorted() iter.Seq2[netip.Prefix, T] {
	return func(yield func(netip.Prefix, T) bool) {
		for pfx, val := range t.root4.AllSorted(true) {
			if !yield(pfx, val) {
				return
			}
		}
		for pfx, val := range t.root6.AllSorted(false) {
			if !yield(pfx, val) {
				return
			}
		}
	}
}

// AllSorted4 is like [Table.AllSorted] but only for the IPv4 prefixes.
func (t *Table[T]) AllSorted4() iter.Seq2[netip.Prefix, T] {
	// the root is read when the iteration runs, not when the iterator is
	// made, as in All and AllSorted
	return func(yield func(netip.Prefix, T) bool) {
		t.root4.AllSorted(true)(yield)
	}
}

// AllSorted6 is like [Table.AllSorted] but only for the IPv6 prefixes.
func (t *Table[T]) AllSorted6() iter.Seq2[netip.Prefix, T] {
	return func(yield func(netip.Prefix, T) bool) {
		t.root6.AllSorted(false)(yield)
	}
}

// Size returns the prefix count.
func (t *Table[T]) Size() int {
	return t.size4 + t.size6
}

// Size4 returns the IPv4 prefix count.
func (t *Table[T]) Size4() int {
	return t.size4
}

// Size6 returns the IPv6 prefix count.
func (t *Table[T]) Size6() int {
	return t.size6
}

// stats returns the structural statistics of the IPv4 and IPv6 trie, for
// development and debugging. It walks the whole table.
func (t *Table[T]) stats() (s4, s6 nodes.Stats) {
	return t.root4.Stats(), t.root6.Stats()
}

// dump writes the IPv4 and IPv6 trie as a tree, for debugging, see
// nodes.Node.Dump for the format. An empty trie is left out.
func (t *Table[T]) dump(w io.Writer, opts nodes.DumpOptions[T]) {
	for _, x := range []struct {
		name string
		root *nodes.Node[T]
		is4  bool
	}{{"IPv4", t.root4, true}, {"IPv6", t.root6, false}} {
		if x.root == nil {
			continue
		}
		s := x.root.Stats()
		fmt.Fprintf(w, "%s  size %d  nodes %d  skips %d  leaves %d  fringes %d\n",
			x.name, s.Size(), s.Nodes, s.Skips, s.Leaves, s.Fringes)
		x.root.Dump(w, x.is4, opts)
		fmt.Fprintln(w)
	}
}

// dumpString returns the dump without ART indices and values.
func (t *Table[T]) dumpString() string {
	var sb strings.Builder
	t.dump(&sb, nodes.DumpOptions[T]{})
	return sb.String()
}
