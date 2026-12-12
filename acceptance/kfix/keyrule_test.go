package kfix_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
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

func funcSource(t *testing.T, path, name string) string {
	t.Helper()
	fset, file := parseSrc(t, path)
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
			var b bytes.Buffer
			if err := printer.Fprint(&b, fset, fn); err != nil {
				t.Fatal(err)
			}
			return b.String()
		}
	}
	t.Fatalf("%s has no func %s", path, name)
	return ""
}

// generatedFuncSource is the source of the function name defined in the one generated file of dir (a *_gen.go
// file) that defines it.
func generatedFuncSource(t *testing.T, dir, name string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("../..", dir, "*_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, f := range files {
		rel := filepath.ToSlash(filepath.Join(dir, filepath.Base(f)))
		_, file := parseSrc(t, rel)
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
				found = append(found, rel)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("generated files of %s defining %s = %v, want one", dir, name, found)
	}
	return funcSource(t, found[0], name)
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

// AC-6: core/task's generated validKey (the envelope question's option ids) is emitted from the single source,
// byte for byte.
func TestGeneratedValidKeyMatchesSource(t *testing.T) {
	src := funcSource(t, "internal/contractgen/keyrule.go", "validKey")
	gen := generatedFuncSource(t, "core/task", "validKey")
	if src != gen {
		t.Errorf("generated validKey differs from the generator's single source:\n--- source\n%s\n--- generated\n%s", src, gen)
	}
}
