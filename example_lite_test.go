// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart_test

import (
	"fmt"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"

	"github.com/gaissmai/bart"
)

func ExampleLite_Contains() {
	lite := new(bart.Lite)

	for _, pfx := range examplePrefixes {
		lite.Insert(pfx)
	}

	for _, ip := range exampleIPs {
		ok := lite.Contains(ip)
		fmt.Printf("%-20s is contained: %t\n", ip, ok)
	}

	// Output:
	// 192.168.1.100        is contained: true
	// 192.168.2.1          is contained: true
	// 2001:7c0:3100:1::1   is contained: true
	// 2001:7c0:3100:2::1   is contained: true
	// fc00::1              is contained: true
	// 172.16.0.1           is contained: false
	// 2003:dead:beef::1    is contained: false
}

func ExampleLite_AggregatePersist() {
	lite := new(bart.Lite)

	for _, pfx := range examplePrefixes {
		lite.Insert(pfx)
	}
	lite = lite.AggregatePersist()

	lite.Fprint(os.Stdout)

	// Output:
	// IPv4 (1 prefix)
	// └─ 192.168.0.0/16
	//
	// IPv6 (2 prefixes)
	// ├─ 2001:7c0:3100::/40
	// └─ fc00::/7
}

func ExampleLite_DifferencePersist() {
	allowed := new(bart.Lite)
	allowed.Insert(netip.MustParsePrefix("10.0.0.0/8"))
	allowed.Insert(netip.MustParsePrefix("192.168.0.0/24"))

	denied := new(bart.Lite)
	denied.Insert(netip.MustParsePrefix("10.1.0.0/16"))
	denied.Insert(netip.MustParsePrefix("192.168.0.0/16"))

	for pfx := range allowed.DifferencePersist(denied).AllSorted() {
		fmt.Println(pfx)
	}
	// Output:
	// 10.0.0.0/16
	// 10.2.0.0/15
	// 10.4.0.0/14
	// 10.8.0.0/13
	// 10.16.0.0/12
	// 10.32.0.0/11
	// 10.64.0.0/10
	// 10.128.0.0/9
}

// ExampleLite_concurrent demonstrates safe concurrent usage of bart.Lite.
//
// This example is intended to be run with the Go race detector enabled
// (use `go test -race -run=ExampleLite_concurrent`)
// to verify that concurrent access is safe and free of data races.
//
// This example demonstrates how multiple goroutines perform lock-free, concurrent reads
// via an atomic pointer, while synchronizing writers with a mutex to ensure exclusive access.
// The writers update in batches, each batch as one transaction ([bart.Lite.Txn]),
// and publish the committed table.
// This concurrency pattern is useful when reads are frequent and writes are rare
// or take a long time in comparison to reads,
// providing high performance for concurrent workloads.
func ExampleLite_concurrent() {
	var liteAtomicPtr atomic.Pointer[bart.Lite]
	var liteMutex sync.Mutex

	baseTbl := new(bart.Lite)
	liteAtomicPtr.Store(baseTbl)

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
					localSink = liteAtomicPtr.Load().Contains(ip)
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
			liteMutex.Lock()
			cur := liteAtomicPtr.Load()

			// a batch of inserts as one transaction: each node is copied
			// at most once, cur stays unchanged for the readers; a
			// single update would be cur.InsertPersist
			tx := cur.Txn()
			for _, pfx := range examplePrefixes {
				tx.Insert(pfx)
			}

			liteAtomicPtr.Store(tx.Commit())
			liteMutex.Unlock()
		}
	}()

	// 3. GOROUTINE: WRITER (DELETES)
	// Tracked only by writer wg
	writerWg.Add(1)
	go func() {
		defer writerWg.Done()
		<-startSignal // Block until the starting gun fires

		for range 1_000 {
			liteMutex.Lock()
			cur := liteAtomicPtr.Load()

			// a batch of deletes, the same way
			tx := cur.Txn()
			for _, pfx := range examplePrefixes {
				tx.Delete(pfx)
			}

			liteAtomicPtr.Store(tx.Commit())
			liteMutex.Unlock()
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
