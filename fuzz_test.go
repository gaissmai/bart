// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

// Fuzz tests against the golden table. go test runs only the seed corpus
// and the regressions in testdata/fuzz, fuzzing itself is started by hand,
// one target at a time:
//
//	go test -run='^$' -fuzz='^FuzzTableOps$' -fuzztime=10m .
//	go test -run='^$' -fuzz='^FuzzTableQueries$' -fuzztime=10m .
//	go test -run='^$' -fuzz='^FuzzTableUnion$' -fuzztime=10m .
//	go test -run='^$' -fuzz='^FuzzTableDifference$' -fuzztime=10m .
//	go test -run='^$' -fuzz='^FuzzTableAggregate$' -fuzztime=10m .
//	go test -run='^$' -fuzz='^FuzzLiteAggregate$' -fuzztime=10m .
//	go test -run='^$' -fuzz='^FuzzFrozen$' -fuzztime=10m .
//
// # How it works
//
// The fuzzer knows nothing about prefixes and tables: it generates and
// mutates byte slices and keeps those that reach new code. So every byte
// slice is read as a small program, a stream of instructions: insert this
// prefix, delete that one, run a transaction. fuzzInput decodes the bytes,
// with two rules:
//
//   - every byte slice is valid: lengths are taken modulo, nothing is
//     rejected, the fuzzer wastes no time on inputs that are thrown away;
//   - if the data ends inside an instruction, the program just ends there,
//     without an error, and what was decoded so far is checked as usual.
//
// Beside the real table a golden table runs, a plain map that scans all
// prefixes for every query: slow, but obviously right. Every update goes to
// both, and at the end both must agree, see fuzzCheck.
//
// # Pools
//
// Random address bytes would almost never make two prefixes touch: two
// random IPv4 /24 share their first octet with a chance of 1 in 256. The
// interesting cases of the trie need prefixes that collide, overlap and
// nest: that is where splits, merges, fringes and skip edges happen. So in
// pool mode every address byte is mapped to one of a few values of a pool,
// pool[b % len(pool)], like the prefixes of random.NestedPrefixes. The
// header selects the pool, or raw mode with the bytes as they are. See
// fuzzPools for what each pool is good for.
//
// # Example
//
// The bytes 00 | 00 00 10 06 01 07 | 02 00 18 02 01 03 05 as input of
// FuzzTableOps, see TestFuzzInputExample:
//
//	00           header: pool mode, pool 0 = {0, 1, 2, 3}
//	00           instruction 0 % 8 = Insert
//	00 10        prefix: IPv4, length 16
//	06 01 07     3 address bytes, length/8 + 1, mapped to the pool:
//	             6%4 = 2, 1, 7%4 = 3: 2.1.3.0/16, masked 2.1.0.0/16
//	02           instruction 2 = InsertPersist
//	00 18        prefix: IPv4, length 24
//	02 01 03 05  4 address bytes: 2, 1, 3, 5%4 = 1: 2.1.3.1/24, masked
//	             2.1.3.0/24, below the first prefix

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"testing"

	"github.com/gaissmai/bart/internal/tests/golden"
)

// fuzzMaxOps bounds the instructions per input. The golden table scans all
// prefixes, the checks dump the table: the inputs must stay small to keep
// the fuzzer fast.
const fuzzMaxOps = 64

// fuzzPools are the byte values of the addresses in pool mode, see Pools
// above. Each pool aims at other cases of the trie:
var fuzzPools = [][]byte{
	// small values: prefixes collide in almost every octet and nest
	// densely, siblings 0/1 and 2/3 merge in pairs
	{0, 1, 2, 3},

	// the same plus the borders of an octet: 127/128 differ in the top
	// bit, the two halves of a stride; 254/255 are the last sibling pair
	{0, 1, 2, 3, 127, 128, 254, 255},

	// for IPv6: 0x20 is the first octet of 2000::/3, the global unicast
	// addresses, beside the top bit 0x80 and the borders
	{0, 1, 0x20, 0x80, 0xfe, 0xff},

	// only two values that differ in the top bit: long common paths that
	// part at any octet, so skip edges are created, split and merged at
	// every depth
	{0, 0x80},
}

// fuzzInput decodes the fuzz data, see the example at the top of this
// file.
//
//	header   1 byte: bit 0 set = raw address bytes, else pool mode;
//	         bits 1.. select the pool, modulo the number of pools
//	prefix   1 byte flags: bit 7 = IPv6; then 1 byte length, modulo
//	         maxBits+2, so maxBits+1 gives an invalid prefix; then the
//	         address bytes up to one byte behind the prefix length, the
//	         rest is zero. Host bits may be set, the table masks them.
//	address  1 byte flags: bit 7 = IPv6, bit 6 = invalid address, bit 5 =
//	         with zone; then all address bytes
type fuzzInput struct {
	data []byte
	pos  int
	raw  bool
	pool []byte
}

func newFuzzInput(data []byte) *fuzzInput {
	in := &fuzzInput{data: data, pool: fuzzPools[0]}
	if h, ok := in.next(); ok {
		in.raw = h&1 == 1
		in.pool = fuzzPools[int(h>>1)%len(fuzzPools)]
	}
	return in
}

// next returns the next byte, false at the end of the data.
func (in *fuzzInput) next() (byte, bool) {
	if in.pos >= len(in.data) {
		return 0, false
	}
	b := in.data[in.pos]
	in.pos++
	return b, true
}

// addrByte maps a data byte to an address byte.
func (in *fuzzInput) addrByte(b byte) byte {
	if in.raw {
		return b
	}
	return in.pool[int(b)%len(in.pool)]
}

func (in *fuzzInput) prefix() (netip.Prefix, bool) {
	flags, ok1 := in.next()
	l, ok2 := in.next()
	if !ok1 || !ok2 {
		return netip.Prefix{}, false
	}
	is6 := flags&0x80 != 0
	size, maxBits := 4, 32
	if is6 {
		size, maxBits = 16, 128
	}
	bits := int(l) % (maxBits + 2)

	var raw [16]byte
	for i := range min(size, bits/8+1) {
		b, ok := in.next()
		if !ok {
			return netip.Prefix{}, false
		}
		raw[i] = in.addrByte(b)
	}

	addr := netip.AddrFrom16(raw)
	if !is6 {
		addr = netip.AddrFrom4([4]byte(raw[:4]))
	}
	if bits > maxBits {
		bits = -1 // invalid
	}
	return netip.PrefixFrom(addr, bits), true
}

func (in *fuzzInput) addr() (netip.Addr, bool) {
	flags, ok := in.next()
	if !ok {
		return netip.Addr{}, false
	}
	size := 4
	if flags&0x80 != 0 {
		size = 16
	}
	var raw [16]byte
	for i := range size {
		b, ok := in.next()
		if !ok {
			return netip.Addr{}, false
		}
		raw[i] = in.addrByte(b)
	}
	switch {
	case flags&0x40 != 0:
		return netip.Addr{}, true
	case size == 4:
		return netip.AddrFrom4([4]byte(raw[:4])), true
	case flags&0x20 != 0:
		return netip.AddrFrom16(raw).WithZone("eth0"), true
	default:
		return netip.AddrFrom16(raw), true
	}
}

// goldInsert and goldDelete mirror the table: invalid prefixes are ignored.
func goldInsert(gold golden.Table[int], pfx netip.Prefix, val int) {
	if pfx.IsValid() {
		gold.Insert(pfx, val)
	}
}

func goldDelete(gold golden.Table[int], pfx netip.Prefix) {
	if pfx.IsValid() {
		gold.Delete(pfx)
	}
}

// goldGet returns the value of pfx in gold.
func goldGet(gold golden.Table[int], pfx netip.Prefix) (int, bool) {
	if !pfx.IsValid() {
		return 0, false
	}
	return gold.Get(pfx)
}

// fuzzCheck verifies the table against gold: sizes, content with values,
// the invariants of every node and the canonical structure.
func fuzzCheck[T comparable](t *testing.T, what string, tbl *Table[T], gold golden.Table[T]) {
	t.Helper()

	n4, n6 := 0, 0
	for pfx := range gold {
		if pfx.Addr().Is4() {
			n4++
		} else {
			n6++
		}
	}
	if tbl.Size4() != n4 || tbl.Size6() != n6 {
		t.Fatalf("%s: size %d/%d, want %d/%d", what, tbl.Size4(), tbl.Size6(), n4, n6)
	}

	if got, want := tbl.flatSorted(), gold.FlatSorted(); !slices.Equal(got, want) {
		t.Fatalf("%s: content differs\n got %v\nwant %v", what, got, want)
	}

	for _, r := range []struct {
		is4  bool
		want int
	}{{true, n4}, {false, n6}} {
		// an empty root is released: nil is the only empty trie, which
		// Node.Equal relies on
		root := *tbl.rootPtr(r.is4)
		if r.want == 0 && root != nil {
			t.Fatalf("%s: empty root not released", what)
		}
		got, err := root.CheckInvariants(r.is4)
		if err != nil {
			t.Fatalf("%s: %v\n%s", what, err, tbl.dumpString())
		}
		if got != r.want {
			t.Fatalf("%s: %d prefixes in the trie, want %d", what, got, r.want)
		}
	}

	// canonical: the same structure as a table built from scratch, here in
	// reverse sorted order
	fresh := new(Table[T])
	flat := gold.FlatSorted()
	for _, item := range slices.Backward(flat) {
		fresh.Insert(item.Pfx, item.Val)
	}
	if got, want := tbl.dumpString(), fresh.dumpString(); got != want {
		t.Fatalf("%s: structure not canonical\n got:\n%s\nwant:\n%s", what, got, want)
	}
}

// fuzzModify checks one Modify call against gold: what is Table.Modify,
// Table.ModifyPersist or Txn.Modify, modify makes the call with the given
// callback and returns its result. The callback returns val and the Op
// selected by sel.
//
// The expected old value is taken from gold before the call. A valid
// prefix must call the callback exactly once, with that old value; an
// invalid prefix never, and the result is then the zero value, false. The
// Op is applied to gold here, after the call and independent of the
// callback, so a Modify that skips the callback can't hide behind a gold
// table that was skipped as well. The result of modify must be the value
// of pfx in gold afterwards.
//
// hit gets "<what> Op<n>" from inside the callback, so a branch counts
// only if Modify really called it, and "<what> invalid prefix" for an
// invalid prefix.
func fuzzModify(t *testing.T, what string, gold golden.Table[int], pfx netip.Prefix, val int, sel byte,
	hit func(string), modify func(cb func(int, bool) (int, Op)) (int, bool),
) {
	t.Helper()
	op := Op(sel % 3)
	wantOld, wantFound := goldGet(gold, pfx)
	calls := 0
	gotVal, gotExists := modify(func(old int, found bool) (int, Op) {
		calls++
		hit(fmt.Sprintf("%s Op%d", what, op))
		if old != wantOld || found != wantFound {
			t.Fatalf("%s(%v): callback got %d,%v, want %d,%v", what, pfx, old, found, wantOld, wantFound)
		}
		return val, op
	})

	if !pfx.IsValid() {
		hit(what + " invalid prefix")
		if calls != 0 || gotVal != 0 || gotExists {
			t.Fatalf("%s(%v): %d callback calls, result %d,%v, want 0 calls, 0,false", what, pfx, calls, gotVal, gotExists)
		}
		return
	}
	if calls != 1 {
		t.Fatalf("%s(%v): %d callback calls, want 1", what, pfx, calls)
	}

	switch op {
	case OpStore:
		goldInsert(gold, pfx, val)
	case OpDelete:
		goldDelete(gold, pfx)
	}
	if wantVal, wantExists := goldGet(gold, pfx); gotVal != wantVal || gotExists != wantExists {
		t.Fatalf("%s(%v) with Op%d = %d,%v, want %d,%v", what, pfx, op, gotVal, gotExists, wantVal, wantExists)
	}
}

// The seeds are built with the encoders below, so they stay aligned with
// the format of fuzzInput. encPfx and encAddr write the address bytes as
// they are: right for raw mode, and for pool 0 ({0, 1, 2, 3}) if all
// octets are 0..3, since pool 0 maps those bytes to themselves.

// encPfx encodes the prefix s for fuzzInput.prefix.
func encPfx(s string) []byte {
	pfx := netip.MustParsePrefix(s)
	a := pfx.Addr().AsSlice()
	flags := byte(0)
	if pfx.Addr().Is6() {
		flags = 0x80
	}
	n := min(len(a), pfx.Bits()/8+1)
	return append([]byte{flags, byte(pfx.Bits())}, a[:n]...)
}

// encInvalidPfx encodes an invalid prefix: length maxBits+1.
func encInvalidPfx(is6 bool) []byte {
	if is6 {
		return append([]byte{0x80, 129}, make([]byte, 16)...)
	}
	return append([]byte{0, 33}, make([]byte, 4)...)
}

// encAddr encodes the address s for fuzzInput.addr.
func encAddr(s string) []byte {
	a := netip.MustParseAddr(s)
	flags := byte(0)
	if a.Is6() {
		flags = 0x80
	}
	return append([]byte{flags}, a.AsSlice()...)
}

// seed concatenates the parts of a fuzz input.
func seed(parts ...[]byte) []byte {
	return slices.Concat(parts...)
}

// The instruction bytes of FuzzTableOps, see there.
const (
	opsInsert byte = iota
	opsDelete
	opsInsertPersist
	opsDeletePersist
	opsModify
	opsModifyPersist
	opsTxn
	opsClone
)

// The sub-instruction bytes of a transaction in FuzzTableOps: sub%3
// selects the update, for Modify sub>>2 selects the Op.
const (
	txnInsert         byte = 0
	txnDelete         byte = 1
	txnModifyKeep     byte = 2 // 2>>2 = 0, OpKeep
	txnModifyStore    byte = 5 // 5>>2 = 1, OpStore
	txnModifyDelete   byte = 8 // 8>>2 = 2, OpDelete
	selKeep, selStore      = byte(OpKeep), byte(OpStore)
	selDelete              = byte(OpDelete)
)

// fuzzOpsSeeds are inputs for FuzzTableOps with nested prefixes on stride
// borders, so the fuzzer doesn't start from nothing. Together they reach
// every instruction, every Op of Modify and of the transaction, both IP
// versions and an invalid prefix, see TestFuzzOpsSeeds.
func fuzzOpsSeeds() [][]byte {
	b := func(v ...byte) []byte { return v }
	return [][]byte{
		{},
		// pool 0: nested IPv4 prefixes, persistent versions, Modify with
		// all three Ops, Clone
		seed(b(0),
			b(opsInsert), encPfx("0.0.0.0/8"),
			b(opsInsert), encPfx("0.1.0.0/16"),
			b(opsInsertPersist), encPfx("0.1.2.0/24"),
			b(opsDeletePersist), encPfx("0.1.0.0/16"),
			b(opsModify), encPfx("0.1.2.0/24"), b(selKeep),
			b(opsModifyPersist), encPfx("0.1.3.0/24"), b(selStore),
			b(opsModify), encPfx("0.1.2.0/24"), b(selDelete),
			b(opsModify), encPfx("0.2.0.0/16"), b(selStore),
			b(opsModifyPersist), encPfx("0.2.0.0/16"), b(selKeep),
			b(opsDelete), encPfx("0.0.0.0/8"),
			b(opsClone), encPfx("0.1.3.128/25"),
		),
		// raw: IPv4 and IPv6 mixed, a transaction with all its updates
		seed(b(1),
			b(opsInsert), encPfx("10.0.0.0/16"),
			b(opsInsert), encPfx("2001:db8::/48"),
			b(opsTxn), encPfx("10.1.2.0/24"), b(4), // 4%8+1 = 5 updates
			b(txnInsert),
			encPfx("10.1.2.128/25"), b(txnModifyStore),
			encPfx("10.0.0.0/16"), b(txnDelete),
			encPfx("2001:db8:1::/64"), b(txnModifyKeep),
			encPfx("10.1.2.0/24"), b(txnModifyDelete),
			b(opsModifyPersist), encPfx("2001:db8::/48"), b(selDelete),
		),
		// pool 1: deep IPv6 prefixes in fringes and leaves, an invalid
		// prefix, Clone and a persistent delete
		seed(b(2),
			b(opsInsert), encPfx("::102:300/120"),
			b(opsInsert), encPfx("::102:301/128"),
			b(opsInsert), encInvalidPfx(false),
			b(opsModify), encInvalidPfx(true), b(selStore),
			b(opsModifyPersist), encInvalidPfx(false), b(selStore),
			b(opsClone), encPfx("::102:302/128"),
			b(opsDeletePersist), encPfx("::102:301/128"),
		),
	}
}

// fuzzBuildSeeds are inputs for the targets that start with a count and a
// list of prefixes to build a table: FuzzLiteAggregate and FuzzTableQueries
// add queries after the list. The prefixes are aligned pairs and nested
// prefixes, which aggregate.
func fuzzBuildSeeds() [][]byte {
	b := func(v ...byte) []byte { return v }
	build := seed(b(6),
		encPfx("10.0.0.0/8"), encPfx("10.1.0.0/24"), encPfx("10.1.1.0/24"),
		encPfx("2001:db8::/32"), encPfx("2001:db8::/33"), encPfx("2001:db8:8000::/33"),
	)
	// q%7: 0 Lookup, 1 Contains, 2 LookupPrefix, 3 LookupPrefixLPM,
	// 4 Supernets, 5 Subnets, 6 OverlapsPrefix
	queries := seed(
		b(0), encAddr("10.1.1.1"),
		b(1), encAddr("2001:db8::1"),
		b(2), encPfx("10.1.1.0/25"),
		b(3), encPfx("2001:db8:8000::/48"),
		b(4), encPfx("10.1.0.0/24"),
		b(5), encPfx("10.0.0.0/8"),
		b(6), encPfx("2001:db8::/31"),
		b(2), encInvalidPfx(true),
	)
	return [][]byte{
		{},
		seed(b(1), build, queries), // raw
		// pool 0: nested prefixes made of 0..3
		seed(b(0), b(4), encPfx("1.0.0.0/8"), encPfx("1.2.0.0/16"),
			encPfx("1.2.3.0/24"), encPfx("1.2.2.0/24"),
			b(0), encAddr("1.2.3.1"), b(5), encPfx("1.0.0.0/8")),
	}
}

// fuzzUnionSeeds are inputs for FuzzTableUnion, one per mode: b
// independent, derived by persistent updates, a clone with updates in
// place. The sub byte before each prefix of b selects a delete (bit 0) in
// the modes 1 and 2.
func fuzzUnionSeeds() [][]byte {
	b := func(v ...byte) []byte { return v }
	a := seed(b(3), encPfx("10.0.0.0/8"), encPfx("10.1.0.0/16"), encPfx("2001:db8::/32"))
	bOps := seed(b(3),
		b(0), encPfx("10.1.2.0/24"),
		b(1), encPfx("10.1.0.0/16"),
		b(0), encPfx("10.0.0.0/8"),
	)
	return [][]byte{
		{},
		seed(b(1), b(0), a, bOps), // raw, mode 0
		seed(b(1), b(1), a, bOps), // raw, mode 1
		seed(b(1), b(2), a, bOps), // raw, mode 2
	}
}

// fuzzDifferenceSeeds: seeds in the format of FuzzTableDifference, raw
// addresses, then t and o, each a count and its prefixes. They remove
// prefixes, split covers, remove everything and nothing.
func fuzzDifferenceSeeds() [][]byte {
	b := func(v ...byte) []byte { return v }
	tbl := func(pfxs ...string) []byte {
		out := b(byte(len(pfxs)))
		for _, s := range pfxs {
			out = append(out, encPfx(s)...)
		}
		return out
	}
	t := tbl("10.0.0.0/8", "10.1.0.0/16", "10.1.2.0/23", "10.1.7.0/24", "192.168.0.0/16",
		"2001:db8::/32", "2001:db8:1::/48")
	return [][]byte{
		{},
		// remove a prefix without a cover, and one t doesn't hold
		seed(b(1), t, tbl("192.168.0.0/16", "172.16.0.0/12")),
		// remove stored prefixes below covers: the covers are split
		seed(b(1), t, tbl("10.1.7.0/24", "2001:db8:1::/48")),
		// split covers: siblings along the path, nested covers
		seed(b(1), t, tbl("10.1.3.0/24", "10.200.0.0/16", "2001:db8:5::/48")),
		// a cover and prefixes inside the removed range
		seed(b(1), t, tbl("10.1.0.0/17", "2001:db8::/33")),
		// everything, nothing, and from an empty table
		seed(b(1), t, tbl("0.0.0.0/0", "::/0")),
		seed(b(1), t, tbl()),
		seed(b(1), tbl(), t),
	}
}

// FuzzTableOps applies a sequence of updates to a table and to the golden
// table: in place, persistent, Modify, transactions and Clone. Every
// persistent version and the base of every transaction is kept with a
// copy of its golden table. At the end the current table is checked with
// fuzzCheck, and every kept version must still have its structure and its
// content: copy-on-write must never change an older version.
//
// In-place updates are only allowed on a table that shares no nodes with a
// kept version, as for users; a shared table is decoupled with Clone first.
func FuzzTableOps(f *testing.F) {
	for _, seed := range fuzzOpsSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		fuzzTableOps(t, data, func(string) {})
	})
}

// fuzzTableOps is the body of FuzzTableOps. It calls hit with the name of
// each branch it takes, for TestFuzzOpsSeeds.
func fuzzTableOps(t *testing.T, data []byte, hit func(branch string)) {
	in := newFuzzInput(data)

	type version struct {
		tbl  *Table[int]
		gold golden.Table[int]
		dump string
	}
	var versions []version

	tbl, gold := new(Table[int]), golden.Table[int]{}
	shared := false
	val := 0

	keep := func() {
		versions = append(versions, version{tbl, maps.Clone(gold), tbl.dumpString()})
	}
	decouple := func() {
		if shared {
			tbl, shared = tbl.Clone(), false
		}
	}

LOOP:
	for range fuzzMaxOps {
		op, ok := in.next()
		if !ok {
			hit("complete") // the data ended on an instruction border
			break
		}
		pfx, ok := in.prefix()
		if !ok {
			break
		}
		val++

		switch {
		case !pfx.IsValid():
			hit("invalid prefix")
		case pfx.Addr().Is4():
			hit("IPv4")
		default:
			hit("IPv6")
		}

		switch op % 8 {
		case opsInsert:
			hit("Insert")
			decouple()
			tbl.Insert(pfx, val)
			goldInsert(gold, pfx, val)
		case opsDelete:
			hit("Delete")
			decouple()
			tbl.Delete(pfx)
			goldDelete(gold, pfx)
		case opsInsertPersist:
			hit("InsertPersist")
			keep()
			tbl, shared = tbl.InsertPersist(pfx, val), true
			goldInsert(gold, pfx, val)
		case opsDeletePersist:
			hit("DeletePersist")
			keep()
			tbl, shared = tbl.DeletePersist(pfx), true
			goldDelete(gold, pfx)
		case opsModify, opsModifyPersist:
			sel, ok := in.next()
			if !ok {
				break LOOP
			}
			if op%8 == opsModify {
				decouple()
				fuzzModify(t, "Modify", gold, pfx, val, sel, hit, func(cb func(int, bool) (int, Op)) (int, bool) {
					return tbl.Modify(pfx, cb)
				})
			} else {
				keep()
				fuzzModify(t, "ModifyPersist", gold, pfx, val, sel, hit, func(cb func(int, bool) (int, Op)) (int, bool) {
					var v int
					var ok bool
					tbl, v, ok = tbl.ModifyPersist(pfx, cb)
					return v, ok
				})
				shared = true
			}
		case opsTxn:
			hit("Txn")
			// a transaction of 1..8 updates, the first one with pfx
			cnt, ok := in.next()
			if !ok {
				break LOOP
			}
			keep()
			tx := tbl.Txn()
			// A transaction cut off by the end of the data commits the
			// updates decoded so far and ends the input; it doesn't end on
			// an instruction border, so it is not "complete".
			truncated := false
			for i := range int(cnt%8) + 1 {
				if i > 0 {
					if pfx, ok = in.prefix(); !ok {
						truncated = true
						break
					}
					val++
				}
				sub, ok := in.next()
				if !ok {
					truncated = true
					break
				}
				switch sub % 3 {
				case 0:
					hit("Txn Insert")
					tx.Insert(pfx, val)
					goldInsert(gold, pfx, val)
				case 1:
					hit("Txn Delete")
					tx.Delete(pfx)
					goldDelete(gold, pfx)
				default:
					fuzzModify(t, "Txn Modify", gold, pfx, val, sub>>2, hit, func(cb func(int, bool) (int, Op)) (int, bool) {
						return tx.Modify(pfx, cb)
					})
				}
				// the transaction sees its own updates
				gv, gok := tx.Get(pfx)
				wv, wok := goldGet(gold, pfx)
				if gv != wv || gok != wok {
					t.Fatalf("Txn.Get(%v) = %d,%v, want %d,%v", pfx, gv, gok, wv, wok)
				}
				if tx.Size() != len(gold) {
					t.Fatalf("Txn.Size() = %d, want %d", tx.Size(), len(gold))
				}
			}
			tbl, shared = tx.Commit(), true
			if truncated {
				break LOOP
			}
		default: // opsClone
			hit("Clone")
			// Clone, then change the clone in place
			keep()
			tbl, shared = tbl.Clone(), false
			tbl.Insert(pfx, val)
			goldInsert(gold, pfx, val)
		}
	}

	fuzzCheck(t, "current table", tbl, gold)

	for i, v := range versions {
		if got := v.tbl.dumpString(); got != v.dump {
			t.Fatalf("version %d: structure changed\n got:\n%s\nwant:\n%s", i, got, v.dump)
		}
		if got, want := v.tbl.flatSorted(), v.gold.FlatSorted(); !slices.Equal(got, want) {
			t.Fatalf("version %d: content changed\n got %v\nwant %v", i, got, want)
		}
	}
}

// TestFuzzInputExample decodes the example at the top of this file, so the
// example can't go stale, and runs it through FuzzTableOps.
func TestFuzzInputExample(t *testing.T) {
	t.Parallel()
	data := []byte{0x00, 0x00, 0x00, 0x10, 0x06, 0x01, 0x07, 0x02, 0x00, 0x18, 0x02, 0x01, 0x03, 0x05}

	in := newFuzzInput(data)
	if in.raw || !slices.Equal(in.pool, fuzzPools[0]) {
		t.Fatalf("header: raw %v, pool %v, want pool mode with pool 0", in.raw, in.pool)
	}
	for _, want := range []struct {
		op  byte
		pfx string
	}{
		{opsInsert, "2.1.0.0/16"},
		{opsInsertPersist, "2.1.3.0/24"},
	} {
		op, ok := in.next()
		if !ok || op%8 != want.op {
			t.Fatalf("instruction %d, %v, want %d", op, ok, want.op)
		}
		pfx, ok := in.prefix()
		if !ok || pfx.Masked() != netip.MustParsePrefix(want.pfx) {
			t.Fatalf("prefix %v, %v, want %s", pfx.Masked(), ok, want.pfx)
		}
	}
	if _, ok := in.next(); ok {
		t.Fatal("bytes left after the example")
	}

	fuzzTableOps(t, data, func(string) {})
}

// TestFuzzOpsSeeds: the seeds of FuzzTableOps are aligned with the input
// format, each ends on an instruction border, and together they reach
// every branch. A transaction cut off by the end of the data is not
// complete.
func TestFuzzOpsSeeds(t *testing.T) {
	t.Parallel()
	all := map[string]bool{}
	for i, data := range fuzzOpsSeeds() {
		seen := map[string]bool{}
		fuzzTableOps(t, data, func(branch string) { seen[branch] = true })
		if len(data) > 0 && !seen["complete"] {
			t.Errorf("seed %d: ends inside an instruction", i)
		}
		maps.Copy(all, seen)
	}

	want := []string{
		"IPv4", "IPv6", "invalid prefix", "Modify invalid prefix", "ModifyPersist invalid prefix",
		"Insert", "Delete", "InsertPersist", "DeletePersist", "Txn", "Clone",
		"Txn Insert", "Txn Delete",
	}
	for op := range 3 {
		want = append(want,
			fmt.Sprintf("Modify Op%d", op),
			fmt.Sprintf("ModifyPersist Op%d", op),
			fmt.Sprintf("Txn Modify Op%d", op))
	}
	for _, branch := range want {
		if !all[branch] {
			t.Errorf("no seed reaches %q", branch)
		}
	}

	// a transaction of two updates, cut off at the second prefix or at the
	// second sub byte, is not complete; the full one is
	b := func(v ...byte) []byte { return v }
	txn := seed(b(1), b(opsTxn), encPfx("10.0.0.0/8"), b(1), b(txnInsert),
		encPfx("10.1.0.0/16"), b(txnInsert))
	for _, tc := range []struct {
		name     string
		data     []byte
		complete bool
	}{
		{"full", txn, true},
		{"without the last sub byte", txn[:len(txn)-1], false},
		{"without the second prefix", txn[:len(txn)-1-len(encPfx("10.1.0.0/16"))], false},
	} {
		seen := map[string]bool{}
		fuzzTableOps(t, tc.data, func(branch string) { seen[branch] = true })
		if seen["complete"] != tc.complete {
			t.Errorf("transaction %s: complete = %v, want %v", tc.name, seen["complete"], tc.complete)
		}
	}
}

// FuzzTableQueries builds a table from the start of the input and asks the
// rest of it as queries: Lookup, Contains, LookupPrefix, LookupPrefixLPM,
// Supernets, Subnets and OverlapsPrefix, the first four also through a
// transaction. The reference is the golden table.
func FuzzTableQueries(f *testing.F) {
	for _, seed := range fuzzBuildSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		in := newFuzzInput(data)

		cnt, ok := in.next()
		if !ok {
			return
		}
		tbl, gold := new(Table[int]), golden.Table[int]{}
		for i := range int(cnt % 32) {
			pfx, ok := in.prefix()
			if !ok {
				return
			}
			tbl.Insert(pfx, i)
			goldInsert(gold, pfx, i)
		}
		tx := tbl.Txn()

		for range fuzzMaxOps {
			q, ok := in.next()
			if !ok {
				return
			}

			if q%7 < 2 {
				ip, more := in.addr()
				if !more {
					return
				}
				wv, wok := gold.Lookup(ip)
				if q%7 == 0 {
					if gv, gok := tbl.Lookup(ip); gv != wv || gok != wok {
						t.Fatalf("Lookup(%v) = %d,%v, want %d,%v", ip, gv, gok, wv, wok)
					}
					if gv, gok := tx.Lookup(ip); gv != wv || gok != wok {
						t.Fatalf("Txn.Lookup(%v) = %d,%v, want %d,%v", ip, gv, gok, wv, wok)
					}
				} else {
					if got := tbl.Contains(ip); got != wok {
						t.Fatalf("Contains(%v) = %v, want %v", ip, got, wok)
					}
					if got := tx.Contains(ip); got != wok {
						t.Fatalf("Txn.Contains(%v) = %v, want %v", ip, got, wok)
					}
				}
				continue
			}

			pfx, ok := in.prefix()
			if !ok {
				return
			}

			if !pfx.IsValid() {
				// an invalid query finds nothing
				_, ok1 := tbl.LookupPrefix(pfx)
				_, _, ok2 := tbl.LookupPrefixLPM(pfx)
				if ok1 || ok2 || tbl.OverlapsPrefix(pfx) ||
					len(collect(tbl.Supernets(pfx))) != 0 || len(collect(tbl.Subnets(pfx))) != 0 {
					t.Fatalf("invalid prefix %v found something", pfx)
				}
				continue
			}

			switch q % 7 {
			case 2:
				_, wv, wok := gold.LookupPrefixLPM(pfx)
				if gv, gok := tbl.LookupPrefix(pfx); gv != wv || gok != wok {
					t.Fatalf("LookupPrefix(%v) = %d,%v, want %d,%v", pfx, gv, gok, wv, wok)
				}
				if gv, gok := tx.LookupPrefix(pfx); gv != wv || gok != wok {
					t.Fatalf("Txn.LookupPrefix(%v) = %d,%v, want %d,%v", pfx, gv, gok, wv, wok)
				}
			case 3:
				wl, wv, wok := gold.LookupPrefixLPM(pfx)
				if gl, gv, gok := tbl.LookupPrefixLPM(pfx); gl != wl || gv != wv || gok != wok {
					t.Fatalf("LookupPrefixLPM(%v) = %v,%d,%v, want %v,%d,%v", pfx, gl, gv, gok, wl, wv, wok)
				}
				if gl, gv, gok := tx.LookupPrefixLPM(pfx); gl != wl || gv != wv || gok != wok {
					t.Fatalf("Txn.LookupPrefixLPM(%v) = %v,%d,%v, want %v,%d,%v", pfx, gl, gv, gok, wl, wv, wok)
				}
			case 4:
				if got, want := collect(tbl.Supernets(pfx)), withValues(gold, gold.Supernets(pfx)); !slices.Equal(got, want) {
					t.Fatalf("Supernets(%v):\n got %v\nwant %v", pfx, got, want)
				}
			case 5:
				if got, want := collect(tbl.Subnets(pfx)), withValues(gold, gold.Subnets(pfx)); !slices.Equal(got, want) {
					t.Fatalf("Subnets(%v):\n got %v\nwant %v", pfx, got, want)
				}
			default:
				if got, want := tbl.OverlapsPrefix(pfx), gold.OverlapsPrefix(pfx); got != want {
					t.Fatalf("OverlapsPrefix(%v) = %v, want %v", pfx, got, want)
				}
			}
		}
	})
}

// FuzzTableUnion builds two tables a and b and checks Overlaps, Overlaps4,
// Overlaps6, Equal, UnionPersist and Union against the golden table. A mode
// byte selects how b is made: independent of a, derived from a by
// persistent updates (they share nodes), or from a clone of a by updates in
// place. The values of b differ from those of a, so the tests see which
// value wins. Neither a nor b may change, except a by the in-place Union,
// which runs on a clone of a.
func FuzzTableUnion(f *testing.F) {
	for _, seed := range fuzzUnionSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		in := newFuzzInput(data)

		mode, ok1 := in.next()
		cntA, ok2 := in.next()
		if !ok1 || !ok2 {
			return
		}

		a, goldA := new(Table[int]), golden.Table[int]{}
		for i := range int(cntA % 32) {
			pfx, ok := in.prefix()
			if !ok {
				return
			}
			a.Insert(pfx, i)
			goldInsert(goldA, pfx, i)
		}

		// before b is derived from a: the persistent updates of mode 1 and
		// the in place updates of the clone in mode 2 must not change a
		snapA := snapshotOf(a)

		var b *Table[int]
		goldB := golden.Table[int]{}
		switch mode % 3 {
		case 0:
			b = new(Table[int])
		case 1:
			b = a
			maps.Copy(goldB, goldA)
		default:
			b = a.Clone()
			maps.Copy(goldB, goldA)
		}

		cntB, ok := in.next()
		if !ok {
			return
		}
		for i := range int(cntB % 32) {
			sub, ok1 := in.next()
			pfx, ok2 := in.prefix()
			if !ok1 || !ok2 {
				return
			}
			val := 1000 + i
			del := mode%3 != 0 && sub&1 == 1
			switch {
			case mode%3 == 1 && del:
				b = b.DeletePersist(pfx)
			case mode%3 == 1:
				b = b.InsertPersist(pfx, val)
			case del:
				b.Delete(pfx)
			default:
				b.Insert(pfx, val)
			}
			if del {
				goldDelete(goldB, pfx)
			} else {
				goldInsert(goldB, pfx, val)
			}
		}

		snapA.check(t, "a after deriving b", a)
		snapB := snapshotOf(b)

		// Overlaps
		split := func(g golden.Table[int], is4 bool) golden.Table[int] {
			r := golden.Table[int]{}
			for pfx, v := range g {
				if pfx.Addr().Is4() == is4 {
					r[pfx] = v
				}
			}
			return r
		}
		if got, want := a.Overlaps(b), goldA.Overlaps(goldB); got != want {
			t.Fatalf("Overlaps = %v, want %v", got, want)
		}
		if got, want := a.Overlaps4(b), split(goldA, true).Overlaps(split(goldB, true)); got != want {
			t.Fatalf("Overlaps4 = %v, want %v", got, want)
		}
		if got, want := a.Overlaps6(b), split(goldA, false).Overlaps(split(goldB, false)); got != want {
			t.Fatalf("Overlaps6 = %v, want %v", got, want)
		}

		// Equal, both ways
		if got, want := a.Equal(b), maps.Equal(goldA, goldB); got != want || b.Equal(a) != want {
			t.Fatalf("Equal = %v, want %v", got, want)
		}

		// the union: the values of b win
		goldU := maps.Clone(goldA)
		maps.Copy(goldU, goldB)

		u := a.UnionPersist(b)
		fuzzCheck(t, "UnionPersist", u, goldU)
		if got, want := u.Equal(a), maps.Equal(goldU, goldA); got != want {
			t.Fatalf("UnionPersist(..).Equal(a) = %v, want %v", got, want)
		}

		c := a.Clone()
		c.Union(b)
		fuzzCheck(t, "Union", c, goldU)

		snapA.check(t, "a after Overlaps, Equal and Union", a)
		snapB.check(t, "b after Overlaps, Equal and Union", b)
	})
}

// fuzzAggregateSeeds are inputs for FuzzTableAggregate: a count, then per
// prefix the prefix and a value byte, value%3. Nested prefixes and pairs of
// siblings, with equal and with different values.
func fuzzAggregateSeeds() [][]byte {
	b := func(v ...byte) []byte { return v }
	return [][]byte{
		{},
		seed(b(1), b(8), // raw
			encPfx("10.0.0.0/8"), b(1),
			encPfx("10.1.0.0/16"), b(1),
			encPfx("10.1.4.0/24"), b(2),
			encPfx("10.1.5.0/24"), b(2),
			encPfx("10.1.5.0/25"), b(0),
			encPfx("2001:db8::/32"), b(0),
			encPfx("2001:db8::/33"), b(1),
			encPfx("2001:db8:8000::/33"), b(1),
		),
		seed(b(1), b(6), // raw: a new /2 parent merges before the /1 siblings
			encPfx("0.0.0.0/1"), b(1),
			encPfx("128.0.0.0/1"), b(1),
			encPfx("0.0.0.0/3"), b(2),
			encPfx("32.0.0.0/3"), b(2),
			encPfx("64.0.0.0/3"), b(2),
			encPfx("96.0.0.0/3"), b(2),
		),
	}
}

// FuzzTableAggregate checks Table.AggregatePersist with values against
// golden.AggregateValues, and that every original prefix's first address
// has the same lookup before and after.
func FuzzTableAggregate(f *testing.F) {
	for _, seed := range fuzzAggregateSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		in := newFuzzInput(data)

		cnt, ok := in.next()
		if !ok {
			return
		}
		tbl, gold := new(Table[int]), golden.Table[int]{}
		for range int(cnt % 64) {
			pfx, ok := in.prefix()
			if !ok {
				return
			}
			vb, ok := in.next()
			if !ok {
				return
			}
			val := int(vb % 3)
			tbl.Insert(pfx, val)
			if pfx.IsValid() {
				gold.Insert(pfx, val)
			}
		}
		snap := snapshotOf(tbl)

		agg := tbl.AggregatePersist()
		gold.AggregateValues()
		fuzzCheck(t, "AggregatePersist", agg, gold)
		snap.check(t, "source of AggregatePersist", tbl)

		// the lookup function changes only at the borders of the stored
		// prefixes, before and after: first and last address and their
		// neighbors, see probeAddrs
		for _, a := range append(probeAddrs(nil, tbl, 0), probeAddrs(nil, agg, 0)...) {
			v1, ok1 := tbl.Lookup(a)
			v2, ok2 := agg.Lookup(a)
			if v1 != v2 || ok1 != ok2 {
				t.Fatalf("Lookup(%v) changed from %d,%v to %d,%v", a, v1, ok1, v2, ok2)
			}
		}
		if again := agg.AggregatePersist(); again != agg {
			t.Fatalf("aggregating an aggregated table changed it")
		}
	})
}

// FuzzLiteAggregate builds a Lite and checks AggregatePersist against
// golden.Aggregate: content, invariants and canonical structure of the
// result. The source must not change, and aggregating the result again
// must change nothing.
func FuzzLiteAggregate(f *testing.F) {
	for _, seed := range fuzzBuildSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		in := newFuzzInput(data)

		cnt, ok := in.next()
		if !ok {
			return
		}
		lite, gold := new(Lite), golden.Table[struct{}]{}
		for range int(cnt % 64) {
			pfx, ok := in.prefix()
			if !ok {
				return
			}
			lite.Insert(pfx)
			if pfx.IsValid() {
				gold.Insert(pfx, struct{}{})
			}
		}
		snap := snapshotOf(&lite.tbl)

		agg := lite.AggregatePersist()
		gold.Aggregate()
		fuzzCheck(t, "AggregatePersist", &agg.tbl, gold)
		snap.check(t, "source of AggregatePersist", &lite.tbl)

		if again := agg.AggregatePersist(); again != agg {
			t.Fatalf("aggregating an aggregated table changed it")
		}
	})
}

// FuzzTableDifference: two tables from the input, t with values and o,
// then DifferencePersist and Difference. The result must equal
// refDifference, the simple algorithm of table_difference_test.go, pass
// fuzzCheck against its golden table, give for every border address the
// lookup of t, or nothing inside o, and leave t and o unchanged; the in
// place variant on clones must give the same.
func FuzzTableDifference(f *testing.F) {
	for _, seed := range fuzzDifferenceSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		in := newFuzzInput(data)

		read := func(base int) (*Table[int], bool) {
			cnt, ok := in.next()
			if !ok {
				return nil, false
			}
			tbl := new(Table[int])
			for i := range int(cnt % 32) {
				pfx, ok := in.prefix()
				if !ok {
					return nil, false
				}
				tbl.Insert(pfx, base+i%4) // few values, many equal ones
			}
			return tbl, true
		}
		tbl, ok1 := read(0)
		o, ok2 := read(100)
		if !ok1 || !ok2 {
			return
		}
		snapT, snapO := snapshotOf(tbl), snapshotOf(o)

		d := tbl.DifferencePersist(o)

		ref := refDifference(tbl, o)
		if !d.Equal(ref) {
			t.Fatalf("result differs from the reference:\n%s\nwant:\n%s", d, ref)
		}
		gold := golden.Table[int]{}
		for pfx, val := range ref.All() {
			goldInsert(gold, pfx, val)
		}
		fuzzCheck(t, "DifferencePersist", d, gold)

		for _, a := range append(probeAddrs(nil, tbl, 0), probeAddrs(nil, o, 0)...) {
			want, wantOK := tbl.Lookup(a)
			if o.Contains(a) {
				want, wantOK = 0, false
			}
			if got, gotOK := d.Lookup(a); got != want || gotOK != wantOK {
				t.Fatalf("Lookup(%s) = %d, %v, want %d, %v", a, got, gotOK, want, wantOK)
			}
		}

		snapT.check(t, "t after DifferencePersist", tbl)
		snapO.check(t, "o after DifferencePersist", o)

		inPlace := tbl.Clone()
		inPlace.Difference(o)
		if !inPlace.Equal(d) {
			t.Fatalf("Difference differs from DifferencePersist")
		}
		snapO.check(t, "o after Difference", o)
	})
}
