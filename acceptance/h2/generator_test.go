package h2_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Mutate only schema inputs in temporary directories and invoke the same
// generator as make contracts. The valid control establishes that a nonzero
// exit in either negative case belongs to the mutation.
func checkGateGenerator(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "contractgen")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./internal/contractgen")
	build.Dir = "../.."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build contractgen: %v\n%s", err, output)
	}
	paths, err := filepath.Glob("../../contracts/*.v?.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		name, file, old, replacement string
	}{
		{"valid control", "", "", ""},
		{"unsupported requires", "event", `"extend_budget_s": {`, `"future_answer_field": {"type":"boolean"}, "extend_budget_s": {`},
		{"gate option order disagrees with enum", "gate", `["cancel", "retry", "extend_budget", "rebase_retry", "one_more_traversal"]`, `["retry", "cancel", "extend_budget", "rebase_retry", "one_more_traversal"]`},
	} {
		t.Run(probe.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "contracts"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, module := range []string{"go.mod", "go.sum"} {
				writeFixture(t, filepath.Join(dir, module), repoFile(t, module))
			}
			for _, path := range paths {
				file := filepath.Base(path)
				contents := string(repoFile(t, "contracts/"+file))
				if file == probe.file+".v1.json" {
					if !strings.Contains(contents, probe.old) {
						t.Fatalf("cannot locate %q in %s", probe.old, file)
					}
					contents = strings.Replace(contents, probe.old, probe.replacement, 1)
				}
				if file == "gate.v1.json" && probe.file == "event" {
					const requires = `"requires": ["extend_budget_s"]`
					if !strings.Contains(contents, requires) {
						t.Fatal("cannot locate extend_budget requires in gate contract")
					}
					contents = strings.Replace(contents, requires, `"requires": ["future_answer_field"]`, 1)
				}
				writeFixture(t, filepath.Join(dir, "contracts", file), []byte(contents))
			}
			cmd := exec.CommandContext(t.Context(), binary)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if probe.file == "" {
				if err != nil {
					t.Fatalf("generate with unmodified contracts: %v\n%s", err, out)
				}
				return
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Errorf("want contractgen to reject %s, got %v\n%s", probe.name, err, out)
			}
		})
	}
}

func writeFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// N4 identified separate handwritten byte scans. Either caller can delegate
// or use generated validation from a common source.
func checkKeyRuleOwnership(t *testing.T) {
	hasScan := func(path, name string) bool {
		t.Helper()
		file, err := parser.ParseFile(token.NewFileSet(), path, repoFile(t, path), 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != name {
				continue
			}
			found := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n.(type) {
				case *ast.ForStmt, *ast.RangeStmt:
					found = true
				}
				return !found
			})
			return found
		}
		return false
	}
	if hasScan("core/task/ended.go", "validKey") && hasScan("internal/contractgen/main.go", "validContractKey") {
		t.Error("core/task and contractgen still implement separate handwritten scans for the key rule")
	}
}
