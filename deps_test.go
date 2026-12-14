// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package bart_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoUnsafe verifies that no non-test Go source file in this module
// (excluding internal/tests) imports the unsafe package.
func TestNoUnsafe(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	checked := 0

	walkErr := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != "." && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata") {
				return filepath.SkipDir
			}
			if filepath.ToSlash(path) == "internal/tests" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}

		f, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		checked++

		for _, imp := range f.Imports {
			importPath, unquoteErr := strconv.Unquote(imp.Path.Value)
			if unquoteErr != nil {
				return unquoteErr
			}
			if importPath == "unsafe" {
				t.Errorf("%s imports unsafe", path)
			}
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walking module files: %v", walkErr)
	}
	if checked == 0 {
		t.Fatal("no non-test Go files were checked")
	}
}
