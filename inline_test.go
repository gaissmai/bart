// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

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
// was not inlined. Two rules:
//
//  1. No function calls the small helper packages bitset, sparse, art,
//     lpm and allot, except the calls in allowedCalls with their reason.
//  2. The hot functions in hotFuncs call nothing of this module at all,
//     the whole trie walk is inlined into them.
func TestInlinedHotPath(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skipf("the inlining is only verified on amd64 and arm64, not on %s", runtime.GOARCH)
	}
	if testing.Short() {
		t.Skip("rebuilds the package, skipped with -short")
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not found in PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// -a: the compiler prints the assembly only when it compiles, a build
	// from the cache prints nothing
	out := filepath.Join(t.TempDir(), "bart.a")
	cmd := exec.CommandContext(ctx, goTool, "build", "-a", "-gcflags=-S", "-o", out, ".")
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
	module := regexp.MustCompile(`^(bart|nodes|bitset|sparse|art|lpm|allot)\.`)
	for _, hot := range hotFuncs {
		callees, ok := calls[hot]
		if !ok {
			t.Errorf("%s: no assembly found", hot)
			continue
		}
		for _, callee := range callees {
			// the call of itself is the restart after the stack has grown
			if module.MatchString(callee) && callee != hot {
				t.Errorf("%s calls %s, it should be inlined", hot, callee)
			}
		}
	}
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
		// the iterator closures of sparse.All and AllPtr, in the not
		// inlined copies of sparse and in Stats, Dump and Clone
		regexp.MustCompile(`^sparse\.\(\*Array256\)\.All(Ptr)?\.|\.(statsRec|dumpRec|Clone)\.`),
		"range-over-func in sparse.All, only used off the hot path",
	},
}

// hotFuncs are the lookups that must be one inlined trie walk.
var hotFuncs = []string{
	"bart.(*Table).Contains",
	"bart.(*Table).Lookup",
}

// parseCalls maps every function of the assembly to the functions it
// calls, both with short names: without the module path and without the
// generic type arguments, e.g. sparse.(*Array256).InsertAt.
func parseCalls(asm string) map[string][]string {
	text := regexp.MustCompile(`\tTEXT\t(.*?)\(SB\)`)
	call := regexp.MustCompile(`\tCALL\t(.*?)\(SB\)`)

	calls := map[string][]string{}
	caller := ""
	for line := range strings.SplitSeq(asm, "\n") {
		if m := text.FindStringSubmatch(line); m != nil {
			// generic functions appear once per shape, with the same short
			// name: collect the calls of all instances
			caller = shortName(m[1])
			if _, ok := calls[caller]; !ok {
				calls[caller] = nil
			}
			continue
		}
		if m := call.FindStringSubmatch(line); m != nil && caller != "" {
			calls[caller] = append(calls[caller], shortName(m[1]))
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
