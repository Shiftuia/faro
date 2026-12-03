package kfix_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	osexec "os/exec"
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

// AC-6: validContractKey is the shared rule plus a '<' '>' ban, nothing else. The unexported functions are
// compiled in a temporary module from their real source text and checked against one boundary table.
func TestContractKeyIsSharedRulePlusAngleBan(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	core := strings.Replace(generatedFuncSource(t, "core/task", "validKey"), "func validKey(", "func coreKey(", 1)
	contractKey := funcSource(t, "internal/contractgen/main.go", "validContractKey")
	var shared string
	if raw, err := os.ReadFile("../../internal/contractgen/keyrule.go"); err == nil {
		shared = string(raw)
	} else {
		t.Fatalf("internal/contractgen/keyrule.go: %v", err)
	}
	write("go.mod", "module keyrule\n\ngo 1.22\n")
	write("shared.go", shared)
	write("contract.go", "package main\n\nimport (\n\t\"strings\"\n\t\"unicode/utf8\"\n)\n\nvar (\n\t_ = strings.Contains\n\t_ = utf8.ValidString\n)\n\nfunc main() {}\n\n"+contractKey+"\n\n"+core+"\n")
	write("rule_test.go", `package main

import (
	"strings"
	"testing"
)

func TestRule(t *testing.T) {
	long := strings.Repeat("a", 64)
	runes := strings.Repeat("é", 64)
	for _, tc := range []struct {
		name, in string
		base     bool // validKey / coreKey
		contract bool // validContractKey
	}{
		{"empty", "", false, false},
		{"one", "a", true, true},
		{"64 bytes", long, true, true},
		{"65 bytes", long + "a", false, false},
		{"64 runes", runes, true, true},
		{"65 runes", runes + "é", false, false},
		{"space", "a b", false, false},
		{"leading space", " a", false, false},
		{"nul", "a\x00", false, false},
		{"tab", "a\tb", false, false},
		{"newline", "a\nb", false, false},
		{"0x20 only", " ", false, false},
		{"0x21", "!", true, true},
		{"del", "a\x7f", false, false},
		{"0x7e", "~", true, true},
		{"invalid utf8", "a\xff", false, false},
		{"lt", "a<b", true, false},
		{"gt", "a>b", true, false},
		{"sentinel", "<none>", true, false},
		{"lone lt", "<", true, false},
		{"unicode", "кл-ю_1.2", true, true},
		{"nbsp is not ASCII space", "a b", true, true},
	} {
		if got := validKey(tc.in); got != tc.base {
			t.Errorf("validKey(%s) = %v, want %v", tc.name, got, tc.base)
		}
		if got := coreKey(tc.in); got != tc.base {
			t.Errorf("core validKey(%s) = %v, want %v", tc.name, got, tc.base)
		}
		if got := validContractKey(tc.in); got != tc.contract {
			t.Errorf("validContractKey(%s) = %v, want %v", tc.name, got, tc.contract)
		}
	}
}
`)
	cmd := osexec.CommandContext(t.Context(), "go", "test", "-count=1", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=mod")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("key rule table failed: %v\n%s", err, out)
	}
}
