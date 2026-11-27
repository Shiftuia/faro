package step3_test

// Source checks of the step-3 packages. Step 1's TestCoreIsPure already bounds the closure of ./core/... (no os, fmt,
// encoding/json, clock, randomness); this adds what step 3 introduces: the three packages exist, core/task and
// core/graph import nothing outside the standard library, contract and core, and the loader does no IO (it parses
// bytes it is given). Spec: NFR-6; ADR-0001 §1; brief f3-03a ("the work-type loader parses only from bytes").

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/Shiftuia/faro"

func nonTestImports(t *testing.T, rel string) map[string][]string {
	t.Helper()
	dir := filepath.Join(repoRoot, filepath.FromSlash(rel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("package %s: %v", rel, err)
	}
	out := map[string][]string{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s/%s: %v", rel, e.Name(), err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			out[e.Name()] = append(out[e.Name()], p)
		}
	}
	if len(out) == 0 {
		t.Fatalf("package %s has no Go files", rel)
	}
	return out
}

func TestPackagesArePure(t *testing.T) {
	for _, pkg := range []string{"core/task", "core/graph"} {
		for file, imports := range nonTestImports(t, pkg) {
			for _, p := range imports {
				std := !strings.Contains(strings.SplitN(p, "/", 2)[0], ".")
				faro := p == modulePath+"/contract" || strings.HasPrefix(p, modulePath+"/core/")
				banned := p == "fmt" || p == "encoding/json" || p == "os" || strings.HasPrefix(p, "math/rand") ||
					p == "crypto/rand" || p == "regexp" || p == "reflect" || p == "unsafe" || strings.HasPrefix(p, "net") ||
					p == "io/fs" || p == "log" || strings.HasPrefix(p, "log/")
				allowed := std || faro
				if !allowed || banned {
					t.Errorf("%s/%s imports %q (core imports only the standard library without IO, contract and core, NFR-6)", pkg, file, p)
				}
			}
		}
	}
	for file, imports := range nonTestImports(t, "worktype") {
		for _, p := range imports {
			if p == "os" || p == "io/fs" || p == "path/filepath" || strings.HasPrefix(p, "net") || p == "embed" || p == "os/exec" {
				t.Errorf("worktype/%s imports %q; the loader parses only the bytes it is given", file, p)
			}
		}
	}
	cmd := exec.Command("go", "list", "-deps", "./core/task", "./core/graph")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	for _, p := range strings.Fields(string(out)) {
		if p == modulePath+"/contract/decode" || p == modulePath+"/worktype" || strings.Contains(p, "jsonschema") {
			t.Errorf("core depends on %s; validation and loading stay outside the pure core", p)
		}
	}
}
