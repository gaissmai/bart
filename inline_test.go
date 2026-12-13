// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart_test

import (
	"context"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// hotFuncs are the lookups that must be one inlined trie walk.
var hotFuncs = []string{
	"bart.(*Table).Contains",
	"bart.(*Table).Lookup",
	"bart.(*Frozen).Contains",
	"bart.(*Frozen).Lookup",
}

// allowedCalls are the calls into the helper packages that may stay real
// calls, with the reason.
var allowedCalls = map[string]struct {
	callers *regexp.Regexp
	reason  string
}{
	"sparse.(*Array256).InsertAt": {
		regexp.MustCompile(`.`),
		"write path, shifts the items, too large to inline",
	},
	"sparse.(*Array256).DeleteAt": {
		regexp.MustCompile(`.`),
		"write path, shifts the items, too large to inline",
	},
	"sparse.(*Array256).DeleteMany": {
		regexp.MustCompile(`.`),
		"write path of AggregatePersist, too large to inline",
	},
	"bitset.(*BitSet256).AllEnumerate": {
		// the iterator closures of sparse.All and AllPtr, also promoted
		// through nodes.Prefixes, in the not inlined copies of sparse
		// and in Stats, Dump (nodeView.DumpSlots), Clone and the test
		// helper CheckInvariants
		regexp.MustCompile(`^(sparse\.\(\*Array256\)|nodes\.\(\*Prefixes\))\.All(Ptr)?\.|\.(statsRec|DumpSlots|Clone|CheckInvariants)\.`),
		"range-over-func in sparse.All, only used off the hot path",
	},
}

// TestInlinedHotPath checks the machine code of this package: are the
// helpers of the hot path really inlined where they are used?
//
// "can inline" in the package of a helper is not enough. Whether a call is
// inlined is decided at each call site: in a large caller the compiler
// only inlines very small functions (cost <= 20), all others become a
// real CALL. The generic code of internal/nodes is compiled here, where
// Table instantiates it, so only the code of this package shows the
// truth.
//
// The test builds the package with -gcflags=-S and reads the assembly:
//
//	TEXT  github.com/gaissmai/bart.(*Table[go.shape.int]).Lookup(SB) ...
//	...
//	CALL  github.com/gaissmai/bart/internal/sparse.(*Array256[...]).InsertAt(SB)
//
// Every TEXT line starts a function, every CALL inside it is a call that
// was not inlined. An indirect call, through a register (a closure, a
// method value, an interface method, a dictionary of generic code), has
// no symbol; it appears as "indirect CX". Two rules:
//
//  1. No function calls the small helper packages bitset, sparse, art,
//     lpm and allot, except the calls in allowedCalls with their reason.
//  2. The hot functions in hotFuncs call nothing but the runtime (panics,
//     stack growth) and math/bits (the POPCNT fallback for GOAMD64=v1):
//     the whole trie walk is inlined into them, the leaf check too, see
//     nodes.Leaf. An indirect call is never allowed there.
func TestInlinedHotPath(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skipf("the inlining is only verified on amd64 and arm64, not on %s", runtime.GOARCH)
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not found in PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Without -o go build replays the compiler output from the build cache,
	// with -o a cached build prints nothing.
	cmd := exec.CommandContext(ctx, goTool, "build", "-gcflags=-S", ".")
	asm, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", cmd, err, asm)
	}

	calls := parseCalls(string(asm))
	if len(calls) < 100 {
		t.Fatalf("only %d functions in the assembly, did the compiler output change?", len(calls))
	}

	// rule 1
	helper := regexp.MustCompile(`^(bitset|sparse|art|lpm|allot)\.`)
	for caller, callees := range calls {
		for _, callee := range callees {
			if !helper.MatchString(callee) {
				continue
			}
			if allowed, ok := allowedCalls[callee]; ok && allowed.callers.MatchString(caller) {
				continue
			}
			t.Errorf("%s is not inlined in %s", callee, caller)
		}
	}

	// rule 2
	allowed := regexp.MustCompile(`^(runtime\.|math/bits\.)`)
	for _, hot := range hotFuncs {
		callees, ok := calls[hot]
		if !ok {
			t.Errorf("%s: no assembly found", hot)
			continue
		}
		for _, callee := range callees {
			if !allowed.MatchString(callee) {
				t.Errorf("%s calls %s, it should be inlined", hot, callee)
			}
		}
	}
}

// TestParseCalls: direct calls with short names, indirect calls with
// their operand.
func TestParseCalls(t *testing.T) {
	t.Parallel()
	asm := strings.Join([]string{
		"\tTEXT\tgithub.com/gaissmai/bart.(*Table[go.shape.int]).Lookup(SB), ABIInternal, $40-48",
		"\t0x0010 00016 (table.go:1)\tCALL\tgithub.com/gaissmai/bart/internal/sparse.(*Array256[go.shape.struct {}]).InsertAt(SB)",
		"\t0x0020 00032 (table.go:2)\tCALL\tCX",
		"\t0x0030 00048 (table.go:3)\tCALL\t(R2)",
		"\tTEXT\tgithub.com/gaissmai/bart.(*Lite).Insert(SB), ABIInternal, $0-0",
		// the wrapper forwards to the shape body: not recorded
		"\tTEXT\tgithub.com/gaissmai/bart.(*Table[int]).Contains(SB), DUPOK|WRAPPER|ABIInternal, $48-32",
		"\t0x0040 00064 (table.go:4)\tCALL\tgithub.com/gaissmai/bart.(*Table[go.shape.int]).Contains(SB)",
		// the shape body calls itself: recorded, a real recursion
		"\tTEXT\tgithub.com/gaissmai/bart.(*Frozen[go.shape.int]).Lookup(SB), DUPOK|ABIInternal, $40-48",
		"\t0x0050 00080 (frozen.go:5)\tCALL\tgithub.com/gaissmai/bart.(*Frozen[go.shape.int]).Lookup(SB)",
	}, "\n")
	calls := parseCalls(asm)
	want := []string{"sparse.(*Array256).InsertAt", "indirect CX", "indirect (R2)"}
	if got := calls["bart.(*Table).Lookup"]; !slices.Equal(got, want) {
		t.Errorf("Lookup calls %q, want %q", got, want)
	}
	if got, ok := calls["bart.(*Lite).Insert"]; !ok || len(got) != 0 {
		t.Errorf("Insert calls %q, %v, want none, true", got, ok)
	}
	if got, ok := calls["bart.(*Table).Contains"]; !ok || len(got) != 0 {
		t.Errorf("the wrapper of Contains calls %q, %v, want none, true", got, ok)
	}
	if got := calls["bart.(*Frozen).Lookup"]; !slices.Equal(got, []string{"bart.(*Frozen).Lookup"}) {
		t.Errorf("Frozen.Lookup calls %q, want itself", got)
	}
}

// parseCalls maps every function of the assembly to the functions it
// calls, both with short names: without the module path and without the
// generic type arguments, e.g. sparse.(*Array256).InsertAt. An indirect
// call is recorded as "indirect" and its operand, e.g. "indirect CX" on
// amd64 or "indirect (R2)" on arm64.
func parseCalls(asm string) map[string][]string {
	text := regexp.MustCompile(`\tTEXT\t(.*?)\(SB\)(.*)`)
	call := regexp.MustCompile(`\tCALL\t(.*?)\(SB\)`) // symbols may contain spaces
	indirect := regexp.MustCompile(`\tCALL\t(\S+)`)

	calls := map[string][]string{}
	caller, wrapper := "", false
	for line := range strings.SplitSeq(asm, "\n") {
		if m := text.FindStringSubmatch(line); m != nil {
			// generic functions appear once per shape, with the same short
			// name: collect the calls of all instances
			caller = shortName(m[1])
			wrapper = strings.Contains(m[2], "WRAPPER")
			if _, ok := calls[caller]; !ok {
				calls[caller] = nil
			}
			continue
		}
		if caller == "" {
			continue
		}
		if m := call.FindStringSubmatch(line); m != nil {
			callee := shortName(m[1])
			// A compiler-generated wrapper, e.g. (*Table[int]).Lookup,
			// forwards to the shape body (*Table[go.shape.int]).Lookup,
			// both have the same short name. That call is not recorded;
			// a call of itself from anywhere else is, a real recursion.
			if wrapper && callee == caller {
				continue
			}
			calls[caller] = append(calls[caller], callee)
		} else if m := indirect.FindStringSubmatch(line); m != nil {
			calls[caller] = append(calls[caller], "indirect "+m[1])
		}
	}
	return calls
}

var typeArgs = regexp.MustCompile(`\[[^\[\]]*\]`)

func shortName(sym string) string {
	sym = strings.ReplaceAll(sym, "github.com/gaissmai/bart/internal/", "")
	sym = strings.ReplaceAll(sym, "github.com/gaissmai/bart.", "bart.")
	// remove the type arguments from the inside out, they can be nested
	for typeArgs.MatchString(sym) {
		sym = typeArgs.ReplaceAllString(sym, "")
	}
	return sym
}
