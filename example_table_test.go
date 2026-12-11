// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart_test

import (
	"fmt"
	"maps"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"

	"github.com/gaissmai/bart"
)

var input = []struct {
	cidr    netip.Prefix
	nextHop netip.Addr
}{
	{mpp("fe80::/10"), mpa("::1%eth0")},
	{mpp("172.16.0.0/12"), mpa("8.8.8.8")},
	{mpp("10.0.0.0/24"), mpa("8.8.8.8")},
	{mpp("::1/128"), mpa("::1%lo")},
	{mpp("192.168.0.0/16"), mpa("9.9.9.9")},
	{mpp("10.0.0.0/8"), mpa("9.9.9.9")},
	{mpp("::/0"), mpa("2001:db8::1")},
	{mpp("10.0.1.0/24"), mpa("10.0.0.0")},
	{mpp("169.254.0.0/16"), mpa("10.0.0.0")},
	{mpp("2000::/3"), mpa("2000::")},
	{mpp("2001:db8::/32"), mpa("2001:db8::1")},
	{mpp("127.0.0.0/8"), mpa("127.0.0.1")},
	{mpp("127.0.0.1/32"), mpa("127.0.0.1")},
	{mpp("192.168.1.0/24"), mpa("127.0.0.1")},
}

func ExampleTable_Lookup() {
	rtbl := new(bart.Table[netip.Addr])
	for _, item := range input {
		rtbl.Insert(item.cidr, item.nextHop)
	}
	rtbl.Fprint(os.Stdout)

	fmt.Println()

	ip := mpa("42.0.0.0")
	value, ok := rtbl.Lookup(ip)
	fmt.Printf("Lookup: %-20v next-hop: %11v, ok: %v\n", ip, value, ok)

	ip = mpa("10.0.1.17")
	value, ok = rtbl.Lookup(ip)
	fmt.Printf("Lookup: %-20v next-hop: %11v, ok: %v\n", ip, value, ok)

	ip = mpa("2001:7c0:3100:1::111")
	value, ok = rtbl.Lookup(ip)
	fmt.Printf("Lookup: %-20v next-hop: %11v, ok: %v\n", ip, value, ok)

	// Output:
	// IPv4 (9 prefixes)
	// ├─ 10.0.0.0/8 → 9.9.9.9
	// │  ├─ 10.0.0.0/24 → 8.8.8.8
	// │  └─ 10.0.1.0/24 → 10.0.0.0
	// ├─ 127.0.0.0/8 → 127.0.0.1
	// │  └─ 127.0.0.1/32 → 127.0.0.1
	// ├─ 169.254.0.0/16 → 10.0.0.0
	// ├─ 172.16.0.0/12 → 8.8.8.8
	// └─ 192.168.0.0/16 → 9.9.9.9
	//    └─ 192.168.1.0/24 → 127.0.0.1
	//
	// IPv6 (5 prefixes)
	// └─ ::/0 → 2001:db8::1
	//    ├─ ::1/128 → ::1%lo
	//    ├─ 2000::/3 → 2000::
	//    │  └─ 2001:db8::/32 → 2001:db8::1
	//    └─ fe80::/10 → ::1%eth0
	//
	// Lookup: 42.0.0.0             next-hop:  invalid IP, ok: false
	// Lookup: 10.0.1.17            next-hop:    10.0.0.0, ok: true
	// Lookup: 2001:7c0:3100:1::111 next-hop:      2000::, ok: true
}

func ExampleTable_AllSorted4_rangeoverfunc() {
	rtbl := new(bart.Table[netip.Addr])
	for _, item := range input {
		rtbl.Insert(item.cidr, item.nextHop)
	}

	for pfx, val := range rtbl.AllSorted4() {
		fmt.Printf("%v\t%v\n", pfx, val)
	}

	// Output:
	// 10.0.0.0/8	9.9.9.9
	// 10.0.0.0/24	8.8.8.8
	// 10.0.1.0/24	10.0.0.0
	// 127.0.0.0/8	127.0.0.1
	// 127.0.0.1/32	127.0.0.1
	// 169.254.0.0/16	10.0.0.0
	// 172.16.0.0/12	8.8.8.8
	// 192.168.0.0/16	9.9.9.9
	// 192.168.1.0/24	127.0.0.1
}

func ExampleTable_Subnets_rangeoverfunc() {
	rtbl := new(bart.Table[netip.Addr])
	for _, item := range input {
		rtbl.Insert(item.cidr, item.nextHop)
	}

	cidr := netip.MustParsePrefix("0.0.0.0/1")

	for pfx := range rtbl.Subnets(cidr) {
		fmt.Printf("%v\n", pfx)
	}

	// Output:
	// 10.0.0.0/8
	// 10.0.0.0/24
	// 10.0.1.0/24
	// 127.0.0.0/8
	// 127.0.0.1/32
}

func ExampleTable_Supernets_rangeoverfunc() {
	rtbl := new(bart.Table[netip.Addr])
	for _, item := range input {
		rtbl.Insert(item.cidr, item.nextHop)
	}

	cidr := netip.MustParsePrefix("2001:db8::/32")

	counter := 0
	for pfx := range rtbl.Supernets(cidr) {
		fmt.Printf("%v\n", pfx)
		counter++
		if counter >= 2 {
			break
		}
	}

	// Output:
	// 2001:db8::/32
	// 2000::/3
}

// route is a custom value type that holds a map. A map is not comparable
// and is shared when the value is copied by assignment, so route brings
// its own Equal and Clone.
type route struct {
	ASN   int
	Attrs map[string]string
}

// Equal is used by Table.Equal; without it the comparison of two routes
// with == would panic on the map.
func (r route) Equal(other route) bool {
	return r.ASN == other.ASN && maps.Equal(r.Attrs, other.Attrs)
}

// Clone is used by Table.Clone, and only there; without it the clone
// would share the maps with the original.
func (r route) Clone() route {
	return route{
		ASN:   r.ASN,
		Attrs: maps.Clone(r.Attrs),
	}
}

// ExampleTable_customValue shows what the Equal and Clone methods of a
// value type are for: a snapshot of a table that is updated in place,
// also with values changed in place.
//
// Persistent updates and transactions don't need Clone: their versions
// share the values, and a stored value is never changed in place.
func ExampleTable_customValue() {
	pfx := mpp("10.0.0.0/8")

	tbl := new(bart.Table[route])
	tbl.Insert(pfx, route{ASN: 64512, Attrs: map[string]string{"community": "64512:100"}})

	// the snapshot gets its own maps, copied by route.Clone
	snap := tbl.Clone()
	fmt.Println("equal after Clone:", tbl.Equal(snap))

	// tbl is only updated in place and shares nothing with other
	// versions, so its values may be changed in place
	r, _ := tbl.Get(pfx)
	r.Attrs["community"] = "64512:200"

	s, _ := snap.Get(pfx)
	fmt.Println("community in the snapshot:", s.Attrs["community"])
	fmt.Println("equal after the change:", tbl.Equal(snap))

	// Output:
	// equal after Clone: true
	// community in the snapshot: 64512:100
	// equal after the change: false
}

// #######################################

// ExampleTable_concurrent demonstrates safe concurrent usage of bart.Table.
// This example is intended to be run with the Go race detector enabled
// (use `go test -race -run=ExampleTable_concurrent`)
// to verify that concurrent access is safe and free of data races.
//
// This example demonstrates how multiple goroutines perform lock-free, concurrent reads
// via an atomic pointer, while synchronizing writers with a mutex to ensure exclusive access.
// The writers update in batches, each batch as one transaction ([bart.Table.Txn]),
// and publish the committed table.
// This concurrency pattern is useful when reads are frequent and writes are rare
// or take a long time in comparison to reads,
// providing high performance for concurrent workloads.
//
// The versions share their values. If the payload T is or contains a
// pointer, never change a stored value in place, store a new one instead.
func ExampleTable_concurrent() {
	var tblAtomicPtr atomic.Pointer[bart.Table[*testVal]]
	var tblMutex sync.Mutex

	baseTbl := new(bart.Table[*testVal])
	tblAtomicPtr.Store(baseTbl)

	var readerWg sync.WaitGroup
	var writerWg sync.WaitGroup

	// Unbuffered channel acts as a synchronized starting gun.
	// All goroutines will block on this channel until it is closed.
	startSignal := make(chan struct{})

	// Channel to signal when all writers have finished.
	writersDone := make(chan struct{})

	// 1. GOROUTINE: READERS
	// Tracked by the reader wg. Runs until writersDone is closed.
	readerWg.Add(1)
	go func() {
		defer readerWg.Done()
		<-startSignal // Block until the starting gun fires

		var localSink bool
		for {
			select {
			case <-writersDone: // stop when all writers finished
				_ = localSink
				return
			default:
				for _, ip := range exampleIPs {
					localSink = tblAtomicPtr.Load().Contains(ip)
				}
			}
		}
	}()

	// 2. GOROUTINE: WRITER (INSERTS)
	// Tracked only by writer wg
	writerWg.Add(1)
	go func() {
		defer writerWg.Done()
		<-startSignal // Block until the starting gun fires

		for range 1_000 {
			tblMutex.Lock()
			cur := tblAtomicPtr.Load()

			// a batch of inserts as one transaction: each node is copied
			// at most once, cur stays unchanged for the readers; a
			// single update would be cur.InsertPersist
			tx := cur.Txn()
			for _, pfx := range examplePrefixes {
				tx.Insert(pfx, &testVal{data: 0})
			}

			tblAtomicPtr.Store(tx.Commit())
			tblMutex.Unlock()
		}
	}()

	// 3. GOROUTINE: WRITER (DELETES)
	// Tracked only by writer wg
	writerWg.Add(1)
	go func() {
		defer writerWg.Done()
		<-startSignal // Block until the starting gun fires

		for range 1_000 {
			tblMutex.Lock()
			cur := tblAtomicPtr.Load()

			// a batch of deletes, the same way
			tx := cur.Txn()
			for _, pfx := range examplePrefixes {
				tx.Delete(pfx)
			}

			tblAtomicPtr.Store(tx.Commit())
			tblMutex.Unlock()
		}
	}()

	// Orchestration: Monitor the writers, signal the reader, and orchestrate shutdown.
	go func() {
		<-startSignal // Block until the starting gun fires
		writerWg.Wait()
		close(writersDone)
	}()

	// At this point, all goroutines are initialized and waiting.
	// Closing the channel releases all of them at the exact same fraction of a second.
	close(startSignal)

	// We only need to wait for the reader (wg), because the reader will
	// only exit after writersDone is closed, which only happens after all writers are done.
	readerWg.Wait()

	// Output:
}
