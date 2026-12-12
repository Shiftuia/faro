package kfix_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseSrc(t *testing.T, path string) (*token.FileSet, *ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, repoFile(t, path), parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return fset, file
}

// AC-6: the key rule's byte test is written once. The generator also holds a copy as a string literal that it
// emits into core/task, so this is a plain text count over every non-generated, non-test source file of
// internal/contractgen and core/task rather than an AST walk.
func TestKeyRuleHasOneHandwrittenSource(t *testing.T) {
	const rule = "b <= 0x20 || b == 0x7f"
	var owners []string
	for _, dir := range []string{"internal/contractgen", "core/task"} {
		files, err := filepath.Glob(filepath.Join("../..", dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, "_gen.go") {
				continue
			}
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for range strings.Count(string(raw), rule) {
				owners = append(owners, filepath.Join(dir, filepath.Base(f)))
			}
		}
	}
	if len(owners) != 1 {
		t.Errorf("key-rule byte tests in hand-written files = %v, want exactly one", owners)
	}
}
