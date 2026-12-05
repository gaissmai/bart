// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"net/netip"
	"runtime"
	"testing"
)

// Benchmarks Lite against Table[struct{}], for the decision whether Lite
// becomes a thin wrapper around Table[struct{}]. Run with
//
//	go test -run=^$ -bench=LiteVsTable -count=10 > lite.bm
//	benchstat -col /impl lite.bm

// liteVsTableData are the data sets: real routes, and the worst case of
// the former structure with IPv6 host pairs.
func liteVsTableData() []struct {
	name   string
	routes []netip.Prefix
	match  []netip.Addr
	miss   []netip.Addr
} {
	return []struct {
		name   string
		routes []netip.Prefix
		match  []netip.Addr
		miss   []netip.Addr
	}{
		{"data=tier1-4", tier1.routes4(), tier1.matchIP4(), tier1.missIP4()},
		{"data=tier1-6", tier1.routes6(), tier1.matchIP6(), tier1.missIP6()},
		{"data=hostpairs-6", hostPairs6(), hostPairAddrs(), tier1.missIP6()},
	}
}

// hostPairAddrs returns the addresses of the host pairs, all matches.
func hostPairAddrs() []netip.Addr {
	routes := hostPairs6()
	addrs := make([]netip.Addr, n)
	for i := range addrs {
		addrs[i] = routes[i%len(routes)].Addr()
	}
	return addrs
}

// liteVsTableQueries returns prefixes for LookupPrefix: routes with a
// random shorter or longer length.
func liteVsTableQueries(routes []netip.Prefix) []netip.Prefix {
	qs := make([]netip.Prefix, n)
	for i := range qs {
		r := routes[(i*7919)%len(routes)]
		bits := r.Bits() + (i%9 - 4) // -4 .. +4 bits
		bits = max(0, min(bits, r.Addr().BitLen()))
		qs[i], _ = r.Addr().Prefix(bits)
	}
	return qs
}

func BenchmarkLiteVsTableQuery(b *testing.B) {
	for _, ds := range liteVsTableData() {
		lite := new(Lite)
		tbl := new(Table[struct{}])
		for _, pfx := range ds.routes {
			lite.Insert(pfx)
			tbl.Insert(pfx, struct{}{})
		}
		queries := liteVsTableQueries(ds.routes)

		b.Run(ds.name+"/op=ContainsMatch/impl=Lite", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				lite.Contains(ds.match[i&mask])
			}
		})
		b.Run(ds.name+"/op=ContainsMatch/impl=Table", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				tbl.Contains(ds.match[i&mask])
			}
		})
		b.Run(ds.name+"/op=ContainsMiss/impl=Lite", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				lite.Contains(ds.miss[i&mask])
			}
		})
		b.Run(ds.name+"/op=ContainsMiss/impl=Table", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				tbl.Contains(ds.miss[i&mask])
			}
		})
		b.Run(ds.name+"/op=LookupPrefix/impl=Lite", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				lite.LookupPrefix(queries[i&mask])
			}
		})
		b.Run(ds.name+"/op=LookupPrefix/impl=Table", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				tbl.LookupPrefix(queries[i&mask])
			}
		})
	}
}

// BenchmarkLiteVsTableUpdate: in place Insert and Delete of existing
// prefixes on the full table, and a persistent insert.
func BenchmarkLiteVsTableUpdate(b *testing.B) {
	for _, ds := range liteVsTableData() {
		lite := new(Lite)
		tbl := new(Table[struct{}])
		for _, pfx := range ds.routes {
			lite.Insert(pfx)
			tbl.Insert(pfx, struct{}{})
		}
		pfxs := liteVsTableQueries(ds.routes)

		// delete and re-insert: the table is the same after each pair
		b.Run(ds.name+"/op=Flap/impl=Lite", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				p := ds.routes[(i*7919)%len(ds.routes)]
				lite.Delete(p)
				lite.Insert(p)
			}
		})
		b.Run(ds.name+"/op=Flap/impl=Table", func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				p := ds.routes[(i*7919)%len(ds.routes)]
				tbl.Delete(p)
				tbl.Insert(p, struct{}{})
			}
		})
		b.Run(ds.name+"/op=InsertPersist/impl=Lite", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				_ = lite.InsertPersist(pfxs[i&mask])
			}
		})
		b.Run(ds.name+"/op=InsertPersist/impl=Table", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				_ = tbl.InsertPersist(pfxs[i&mask], struct{}{})
			}
		})
	}
}

// BenchmarkLiteVsTableMem reports the heap per prefix of a full table.
func BenchmarkLiteVsTableMem(b *testing.B) {
	for _, ds := range liteVsTableData() {
		b.Run(ds.name+"/impl=Lite", func(b *testing.B) {
			var lite *Lite
			var start, end runtime.MemStats
			for b.Loop() {
				runtime.GC()
				runtime.ReadMemStats(&start)
				lite = new(Lite)
				for _, pfx := range ds.routes {
					lite.Insert(pfx)
				}
				runtime.GC()
				runtime.ReadMemStats(&end)
			}
			b.ReportMetric(float64(end.HeapAlloc-start.HeapAlloc)/float64(len(ds.routes)), "bytes/pfx")
			runtime.KeepAlive(lite)
		})
		b.Run(ds.name+"/impl=Table", func(b *testing.B) {
			var tbl *Table[struct{}]
			var start, end runtime.MemStats
			for b.Loop() {
				runtime.GC()
				runtime.ReadMemStats(&start)
				tbl = new(Table[struct{}])
				for _, pfx := range ds.routes {
					tbl.Insert(pfx, struct{}{})
				}
				runtime.GC()
				runtime.ReadMemStats(&end)
			}
			b.ReportMetric(float64(end.HeapAlloc-start.HeapAlloc)/float64(len(ds.routes)), "bytes/pfx")
			runtime.KeepAlive(tbl)
		})
	}
}
