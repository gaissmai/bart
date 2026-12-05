// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart

import (
	"io"
	"iter"
	"math/rand/v2"
	"net/netip"
	"runtime"
	"testing"
)

// tableBench is the common interface of Table and Table for the
// side by side benchmarks.
//
// The sub-benchmark names use the key=value form, e.g.
// BenchmarkTableFullMatch/ip=4/op=Lookup/impl=Table, so that benchstat
// can put Table and Table into columns:
//
//	go test -run='^$' -bench=Table -count=10 . > bench.txt
//	benchstat -col /impl bench.txt
type tableBench interface {
	Insert(netip.Prefix, bool)
	Delete(netip.Prefix)
	Contains(netip.Addr) bool
	Lookup(netip.Addr) (bool, bool)
	AllSorted() iter.Seq2[netip.Prefix, bool]
	Fprint(io.Writer) error
	LookupPrefix(netip.Prefix) (bool, bool)
	LookupPrefixLPM(netip.Prefix) (netip.Prefix, bool, bool)
	Supernets(netip.Prefix) iter.Seq2[netip.Prefix, bool]
	Subnets(netip.Prefix) iter.Seq2[netip.Prefix, bool]
	OverlapsPrefix(netip.Prefix) bool
	All() iter.Seq2[netip.Prefix, bool]
}

func tableImpls() []struct {
	name string
	mk   func() tableBench
} {
	return []struct {
		name string
		mk   func() tableBench
	}{
		{"legacy", func() tableBench { return new(legacyTable[bool]) }},
		{"Table", func() tableBench { return new(Table[bool]) }},
	}
}

// hostPairs6 returns 100_000 random IPv6 host routes, in pairs that differ
// only in the last bit: the worst case for legacyTable without internal path
// compression.
func hostPairs6() []netip.Prefix {
	const n = 100_000
	prng := rand.New(rand.NewPCG(1, 2))
	out := make([]netip.Prefix, 0, n)
	for len(out) < n {
		var a [16]byte
		for i := range a {
			a[i] = byte(prng.Uint32())
		}
		out = append(out, netip.PrefixFrom(netip.AddrFrom16(a), 128))
		a[15] ^= 1
		out = append(out, netip.PrefixFrom(netip.AddrFrom16(a), 128))
	}
	return out
}

func BenchmarkTableFullMatch(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
		ips    []netip.Addr
	}{
		{"ip=4", tier1.routes4(), tier1.matchIP4()},
		{"ip=6", tier1.routes6(), tier1.matchIP6()},
	} {
		for _, impl := range tableImpls() {
			tbl := impl.mk()
			for _, pfx := range ds.routes {
				tbl.Insert(pfx, true)
			}
			b.Run(ds.name+"/op=Contains/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.Contains(ds.ips[i&mask])
				}
			})
			b.Run(ds.name+"/op=Lookup/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.Lookup(ds.ips[i&mask])
				}
			})
		}
	}
}

func BenchmarkTableFullMiss(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
		ips    []netip.Addr
	}{
		{"ip=4", tier1.routes4(), tier1.missIP4()},
		{"ip=6", tier1.routes6(), tier1.missIP6()},
	} {
		for _, impl := range tableImpls() {
			tbl := impl.mk()
			for _, pfx := range ds.routes {
				tbl.Insert(pfx, true)
			}
			b.Run(ds.name+"/op=Contains/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.Contains(ds.ips[i&mask])
				}
			})
			b.Run(ds.name+"/op=Lookup/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.Lookup(ds.ips[i&mask])
				}
			})
		}
	}
}

func BenchmarkTableWorstCase(b *testing.B) {
	routes := hostPairs6()
	prng := rand.New(rand.NewPCG(3, 3))
	ips := make([]netip.Addr, n)
	for i := range ips {
		ips[i] = randomAddrIn(prng, netip.PrefixFrom(routes[prng.IntN(len(routes))].Addr(), 120))
	}

	for _, impl := range tableImpls() {
		tbl := impl.mk()
		for _, pfx := range routes {
			tbl.Insert(pfx, true)
		}
		b.Run("op=Contains/impl="+impl.name, func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				tbl.Contains(ips[i&mask])
			}
		})
		b.Run("op=Lookup/impl="+impl.name, func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				tbl.Lookup(ips[i&mask])
			}
		})
	}
}

// BenchmarkTableMapped compares lookups on the tier1 IPv4 routes, all
// mapped into IPv6. Every query passes the common path ::ffff: of 12
// octets: in Table a chain of nodes, in Table a single jump.
func BenchmarkTableMapped(b *testing.B) {
	routes := mapRoutes4in6(tier1.routes4())
	for _, ds := range []struct {
		name string
		ips  []netip.Addr
	}{
		{"probe=match", mapAddrs4in6(tier1.matchIP4())},
		{"probe=miss", mapAddrs4in6(tier1.missIP4())},
	} {
		for _, impl := range tableImpls() {
			tbl := impl.mk()
			for _, pfx := range routes {
				tbl.Insert(pfx, true)
			}
			b.Run(ds.name+"/op=Contains/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.Contains(ds.ips[i&mask])
				}
			})
			b.Run(ds.name+"/op=Lookup/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.Lookup(ds.ips[i&mask])
				}
			})
		}
	}
}

func BenchmarkTableInsert(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"data=tier1-4", tier1.routes4()},
		{"data=tier1-6", tier1.routes6()},
		{"data=hostpairs-6", hostPairs6()},
		{"data=tier1-4in6", mapRoutes4in6(tier1.routes4())},
	} {
		for _, impl := range tableImpls() {
			b.Run(ds.name+"/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					tbl := impl.mk()
					for _, pfx := range ds.routes {
						tbl.Insert(pfx, true)
					}
				}
			})
		}
	}
}

// BenchmarkTableFlap inserts and deletes a neighbor of an existing IPv6
// host route, e.g. a flapping route.
func BenchmarkTableFlap(b *testing.B) {
	p1 := mpp("2001:db8::1/128")
	p2 := mpp("2001:db8::2/128")
	for _, impl := range tableImpls() {
		b.Run("impl="+impl.name, func(b *testing.B) {
			tbl := impl.mk()
			tbl.Insert(p1, true)
			b.ReportAllocs()
			for b.Loop() {
				tbl.Insert(p2, true)
				tbl.Delete(p2)
			}
		})
	}
}

// BenchmarkTableMem reports the heap bytes per prefix as unit bytes/pfx.
// Its sec/op is the time to build the table including two GCs, use the
// Insert benchmark for the build time.
func BenchmarkTableMem(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"data=tier1-4", tier1.routes4()},
		{"data=tier1-6", tier1.routes6()},
		{"data=hostpairs-6", hostPairs6()},
		{"data=tier1-4in6", mapRoutes4in6(tier1.routes4())},
	} {
		for _, impl := range tableImpls() {
			b.Run(ds.name+"/impl="+impl.name, func(b *testing.B) {
				var tbl tableBench
				var startMem, endMem runtime.MemStats
				for b.Loop() {
					runtime.GC()
					runtime.ReadMemStats(&startMem)
					tbl = impl.mk()
					for _, pfx := range ds.routes {
						tbl.Insert(pfx, true)
					}
					runtime.GC()
					runtime.ReadMemStats(&endMem)
				}
				b.ReportMetric(float64(endMem.HeapAlloc-startMem.HeapAlloc)/float64(len(ds.routes)), "bytes/pfx")
				runtime.KeepAlive(tbl)
			})
		}
	}
}

// BenchmarkTableAllSorted iterates the full tier1 table in sorted order.
func BenchmarkTableAllSorted(b *testing.B) {
	for _, impl := range tableImpls() {
		tbl := impl.mk()
		for _, pfx := range tier1.routes4() {
			tbl.Insert(pfx, true)
		}
		for _, pfx := range tier1.routes6() {
			tbl.Insert(pfx, true)
		}
		b.Run("impl="+impl.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for range tbl.AllSorted() {
				}
			}
		})
	}
}

// BenchmarkTableFprint writes the full tier1 table as hierarchical tree.
func BenchmarkTableFprint(b *testing.B) {
	for _, impl := range tableImpls() {
		tbl := impl.mk()
		for _, pfx := range tier1.routes4() {
			tbl.Insert(pfx, true)
		}
		for _, pfx := range tier1.routes6() {
			tbl.Insert(pfx, true)
		}
		b.Run("impl="+impl.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = tbl.Fprint(io.Discard)
			}
		})
	}
}

// BenchmarkTablePersist updates and deletes random existing prefixes of
// the full tier1 tables persistently. The receiver stays the same, so each
// operation copies a fresh path.
func BenchmarkTablePersist(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=4", tier1.routes4()},
		{"ip=6", tier1.routes6()},
	} {
		t1, t2 := new(legacyTable[bool]), new(Table[bool])
		for _, pfx := range ds.routes {
			t1.Insert(pfx, true)
			t2.Insert(pfx, true)
		}
		prng := rand.New(rand.NewPCG(4, 4))
		pfxs := make([]netip.Prefix, 1<<10)
		for i := range pfxs {
			pfxs[i] = ds.routes[prng.IntN(len(ds.routes))]
		}

		b.Run(ds.name+"/op=InsertPersist/impl=legacy", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				_ = t1.InsertPersist(pfxs[i&(1<<10-1)], false)
			}
		})
		b.Run(ds.name+"/op=InsertPersist/impl=Table", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				_ = t2.InsertPersist(pfxs[i&(1<<10-1)], false)
			}
		})
		b.Run(ds.name+"/op=DeletePersist/impl=legacy", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				_ = t1.DeletePersist(pfxs[i&(1<<10-1)])
			}
		})
		b.Run(ds.name+"/op=DeletePersist/impl=Table", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				_ = t2.DeletePersist(pfxs[i&(1<<10-1)])
			}
		})
	}
}

// BenchmarkTableTxn: a batch of 1000 updates of existing prefixes, as a
// chain of persistent inserts and as one transaction. In place on a
// Table for reference; this destroys nothing, the values only change.
func BenchmarkTableTxn(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=4", tier1.routes4()},
		{"ip=6", tier1.routes6()},
	} {
		base := new(Table[int])
		for i, pfx := range ds.routes {
			base.Insert(pfx, i)
		}
		for _, batch := range []struct {
			name string
			pfxs []netip.Prefix
		}{
			// random prefixes from the whole table
			{"batch=random", func() []netip.Prefix {
				prng := rand.New(rand.NewPCG(5, 5))
				pfxs := make([]netip.Prefix, 1000)
				for i := range pfxs {
					pfxs[i] = ds.routes[prng.IntN(len(ds.routes))]
				}
				return pfxs
			}()},
			// neighbours in sorted order, like the routes of one peer
			{"batch=sorted", func() []netip.Prefix {
				pfxs := make([]netip.Prefix, 0, 1000)
				for pfx := range base.AllSorted() {
					pfxs = append(pfxs, pfx)
					if len(pfxs) == 1000 {
						break
					}
				}
				return pfxs
			}()},
		} {
			b.Run(ds.name+"/"+batch.name+"/mode=persist", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					pt := base
					for i, pfx := range batch.pfxs {
						pt = pt.InsertPersist(pfx, -i)
					}
				}
			})
			b.Run(ds.name+"/"+batch.name+"/mode=txn", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					tx := base.Txn()
					for i, pfx := range batch.pfxs {
						tx.Insert(pfx, -i)
					}
					_ = tx.Commit()
				}
			})
			b.Run(ds.name+"/"+batch.name+"/mode=inplace", func(b *testing.B) {
				tbl := base.Clone()
				b.ReportAllocs()
				for b.Loop() {
					for i, pfx := range batch.pfxs {
						tbl.Insert(pfx, -i)
					}
				}
			})
		}
	}
}

// BenchmarkTableLookupPrefix: queries are the routes themselves with a
// random length, i.e. sub- and supernets of stored routes, and the worst
// case with IPv6 host pairs, where the queries hit the long paths.
func BenchmarkTableLookupPrefix(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=4", tier1.routes4()},
		{"ip=6", tier1.routes6()},
		{"ip=6worst", hostPairs6()},
	} {
		prng := rand.New(rand.NewPCG(8, 8))
		queries := make([]netip.Prefix, n)
		for i := range queries {
			r := ds.routes[prng.IntN(len(ds.routes))]
			bits := r.Bits()
			if ds.name != "ip=6worst" {
				bits = prng.IntN(r.Addr().BitLen() + 1)
			}
			queries[i], _ = randomAddrIn(prng, r).Prefix(bits)
		}

		for _, impl := range tableImpls() {
			tbl := impl.mk()
			for _, pfx := range ds.routes {
				tbl.Insert(pfx, true)
			}
			b.Run(ds.name+"/op=LookupPrefix/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.LookupPrefix(queries[i&mask])
				}
			})
			b.Run(ds.name+"/op=LookupPrefixLPM/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.LookupPrefixLPM(queries[i&mask])
				}
			})
		}
	}
}

// BenchmarkTableSuperSub: Supernets for the routes themselves (a few
// supernets each), Subnets for the routes shortened by up to 8 bits (a
// few subnets each), and the worst case with IPv6 host pairs.
func BenchmarkTableSuperSub(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=4", tier1.routes4()},
		{"ip=6", tier1.routes6()},
		{"ip=6worst", hostPairs6()},
	} {
		prng := rand.New(rand.NewPCG(10, 10))
		supers := make([]netip.Prefix, n)
		subs := make([]netip.Prefix, n)
		for i := range n {
			r := ds.routes[prng.IntN(len(ds.routes))]
			supers[i] = r
			subs[i], _ = r.Addr().Prefix(r.Bits() - prng.IntN(min(r.Bits(), 8)+1))
		}

		for _, impl := range tableImpls() {
			tbl := impl.mk()
			for _, pfx := range ds.routes {
				tbl.Insert(pfx, true)
			}
			b.Run(ds.name+"/op=Supernets/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					for range tbl.Supernets(supers[i&mask]) {
					}
				}
			})
			b.Run(ds.name+"/op=Subnets/impl="+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					for range tbl.Subnets(subs[i&mask]) {
					}
				}
			})
		}
	}
}

// BenchmarkTableOverlapsPrefix: queries are addresses inside the routes
// with a random length, so mostly hits, found at different depths.
func BenchmarkTableOverlapsPrefix(b *testing.B) {
	for _, ds := range []struct {
		name   string
		routes []netip.Prefix
	}{
		{"ip=4", tier1.routes4()},
		{"ip=6", tier1.routes6()},
		{"ip=6worst", hostPairs6()},
	} {
		prng := rand.New(rand.NewPCG(12, 12))
		queries := make([]netip.Prefix, n)
		for i := range queries {
			r := ds.routes[prng.IntN(len(ds.routes))]
			queries[i], _ = randomAddrIn(prng, r).Prefix(prng.IntN(r.Addr().BitLen() + 1))
		}
		for _, impl := range tableImpls() {
			tbl := impl.mk()
			for _, pfx := range ds.routes {
				tbl.Insert(pfx, true)
			}
			b.Run(ds.name+"/op=OverlapsPrefix/impl="+impl.name, func(b *testing.B) {
				for i := 0; b.Loop(); i++ {
					tbl.OverlapsPrefix(queries[i&mask])
				}
			})
		}
	}
}

func BenchmarkTableAll(b *testing.B) {
	for _, impl := range tableImpls() {
		tbl := impl.mk()
		for _, pfx := range tier1.routes4() {
			tbl.Insert(pfx, true)
		}
		for _, pfx := range tier1.routes6() {
			tbl.Insert(pfx, true)
		}
		b.Run("op=All/impl="+impl.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for range tbl.All() {
				}
			}
		})
		b.Run("op=AllSorted/impl="+impl.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for range tbl.AllSorted() {
				}
			}
		})
	}
}

// BenchmarkTableEqual: two independently built equal tables, and two
// versions of one table that differ by one update.
func BenchmarkTableEqual(b *testing.B) {
	routes := append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)
	t1a, t1b := new(legacyTable[int]), new(legacyTable[int])
	t2a, t2b := new(Table[int]), new(Table[int])
	for i, p := range routes {
		t1a.Insert(p, i)
		t1b.Insert(p, i)
		t2a.Insert(p, i)
		t2b.Insert(p, i)
	}
	b.Run("op=Equal/impl=legacy", func(b *testing.B) {
		for b.Loop() {
			_ = t1a.Equal(t1b)
		}
	})
	b.Run("op=Equal/impl=Table", func(b *testing.B) {
		for b.Loop() {
			_ = t2a.Equal(t2b)
		}
	})

	v1 := t1a.InsertPersist(routes[1000], -1)
	v2 := t2a.InsertPersist(routes[1000], -1)
	b.Run("op=EqualVersions/impl=legacy", func(b *testing.B) {
		for b.Loop() {
			_ = t1a.Equal(v1)
		}
	})
	b.Run("op=EqualVersions/impl=Table", func(b *testing.B) {
		for b.Loop() {
			_ = t2a.Equal(v2)
		}
	})
}

// BenchmarkTableOverlaps: the full table against small tables of random
// routes, mostly overlapping, and of unrouted prefixes, not overlapping.
func BenchmarkTableOverlaps(b *testing.B) {
	routes := append(append([]netip.Prefix{}, tier1.routes4()...), tier1.routes6()...)
	big1, big2 := new(legacyTable[int]), new(Table[int])
	for i, p := range routes {
		big1.Insert(p, i)
		big2.Insert(p, i)
	}
	prng := rand.New(rand.NewPCG(14, 14))
	hit1, hit2 := new(legacyTable[int]), new(Table[int])
	for i := range 20 {
		p := routes[prng.IntN(len(routes))]
		hit1.Insert(p, i)
		hit2.Insert(p, i)
	}
	miss1, miss2 := new(legacyTable[int]), new(Table[int])
	for i, s := range []string{"2001:db8::/32", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "fd00::/8"} {
		miss1.Insert(mpp(s), i)
		miss2.Insert(mpp(s), i)
	}
	b.Run("op=OverlapsHit/impl=legacy", func(b *testing.B) {
		for b.Loop() {
			_ = big1.Overlaps(hit1)
		}
	})
	b.Run("op=OverlapsHit/impl=Table", func(b *testing.B) {
		for b.Loop() {
			_ = big2.Overlaps(hit2)
		}
	})
	b.Run("op=OverlapsMiss/impl=legacy", func(b *testing.B) {
		for b.Loop() {
			_ = big1.Overlaps(miss1)
		}
	})
	b.Run("op=OverlapsMiss/impl=Table", func(b *testing.B) {
		for b.Loop() {
			_ = big2.Overlaps(miss2)
		}
	})
}
