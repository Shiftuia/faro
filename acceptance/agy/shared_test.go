package agy_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/codexcli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// runnerAdapters are the CLI Runner adapters, by directory under adapters/: every adapter whose production
// files assert the port (var _ worker.Runner = ...), so a new CLI's adapter is held to the shared runner without
// a list kept here.
func runnerAdapters(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..", "..", "adapters")
	entries, err := os.ReadDir(root)
	must(t, err)
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		files, err := filepath.Glob(filepath.Join(root, entry.Name(), "*.go"))
		must(t, err)
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			must(t, err)
			if assertsRunner(file) {
				out = append(out, entry.Name())
				break
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("no adapter under adapters/ asserts worker.Runner")
	}
	return out
}

// assertsRunner reports a top-level `var _ worker.Runner = ...` in file.
func assertsRunner(file *ast.File) bool {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || value.Names[0].Name != "_" {
				continue
			}
			if sel, ok := value.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Runner" {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "worker" {
					return true
				}
			}
		}
	}
	return false
}

// The runners share one runtime environment, the one Claude and Codex turns took before it was
// shared: what a program needs to run and nothing that carries a credential or chooses an
// account or provider. Claude and Codex turns inherit exactly it; agy sets HOME itself.
func TestRunnersShareOneRuntimeEnvironment(t *testing.T) {
	want := []string{"HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "PATH", "SHELL", "TERM", "TMPDIR", "TZ", "USER"}
	if !slices.Equal(worker.RuntimeEnv, want) {
		t.Fatalf("worker.RuntimeEnv = %q, want %q", worker.RuntimeEnv, want)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	a := newAccount(t, root)

	claudeJob := agyJob(t, filepath.Join(root, "claude"), a, "opus")
	claudeJob.Spec.Agent.Route.CLI = contract.CLISubscription
	claudeJob.Spec.Agent.TokenFile = contract.AbsPath(filepath.Join(root, "secrets.env"))
	claudeTurn, err := claudecli.New().Turn(worker.Invocation{Job: claudeJob, Runner: claudecli.New(), Stdin: []byte(prompt)})
	must(t, err)

	codexJob := agyJob(t, filepath.Join(root, "codex"), a, "gpt-5.2-codex")
	codexJob.Spec.Agent.Route.CLI = contract.CLICodex
	codexJob.Spec.Agent.TokenFile = contract.AbsPath(filepath.Join(root, "codex-home", "auth.json"))
	codexTurn, err := codexcli.New().Turn(worker.Invocation{Job: codexJob, Runner: codexcli.New(), Stdin: []byte(prompt)})
	must(t, err)

	for name, inherit := range map[string][]string{"claude": claudeTurn.Inherit(), "codex": codexTurn.Inherit()} {
		if !slices.Equal(inherit, worker.RuntimeEnv) {
			t.Errorf("%s turn inherits %q, want worker.RuntimeEnv", name, inherit)
		}
	}
	if mounts := claudeTurn.Mounts(); len(mounts) != 0 {
		t.Errorf("a Claude turn, whose token is handed over by value, mounts %q", mounts)
	}
	if mounts := codexTurn.Mounts(); !slices.Equal(mounts, []string{filepath.Join(root, "codex-home")}) {
		t.Errorf("a Codex turn mounts %q, want its CODEX_HOME", mounts)
	}
	if claudecli.New().NamesOwnSessions() || !codexcli.New().NamesOwnSessions() || !agycli.New().NamesOwnSessions() {
		t.Error("NamesOwnSessions: want false for Claude, true for Codex and agy")
	}
}

// Every CLI Runner adapter starts and watches its process through the one shared runner,
// worker.RunCLI, and takes its environment from worker.RuntimeEnv: none frames its own process
// group, supervision loop or list of inherited variables, so a fix to one reaches every one.
func TestRunnerAdaptersRunTheirCLIThroughTheSharedRunner(t *testing.T) {
	for _, adapter := range runnerAdapters(t) {
		t.Run(adapter, func(t *testing.T) {
			dir := filepath.Join("..", "..", "adapters", adapter)
			entries, err := os.ReadDir(dir)
			must(t, err)
			used := map[string]bool{}
			fset := token.NewFileSet()
			parsed := 0
			for _, entry := range entries {
				name := entry.Name()
				if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
					continue
				}
				file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
				must(t, err)
				parsed++
				ast.Inspect(file, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.SelectorExpr:
						if pkg, ok := n.X.(*ast.Ident); ok && pkg.Name == "worker" {
							used["worker."+n.Sel.Name] = true
						}
						if n.Sel.Name == "Setpgid" {
							used["Setpgid"] = true
						}
					case *ast.KeyValueExpr:
						if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Setpgid" {
							used["Setpgid"] = true
						}
					case *ast.ValueSpec:
						for _, id := range n.Names {
							if strings.EqualFold(id.Name, "runtimeEnv") {
								used["runtimeEnv"] = true
							}
						}
					}
					return true
				})
			}
			if parsed == 0 {
				t.Fatalf("no Go source in %s", dir)
			}
			for _, want := range []string{"worker.RunCLI", "worker.RuntimeEnv"} {
				if !used[want] {
					t.Errorf("adapters/%s does not use %s", adapter, want)
				}
			}
			for _, own := range []string{"worker.Supervise", "Setpgid", "runtimeEnv"} {
				if used[own] {
					t.Errorf("adapters/%s keeps its own %s instead of the shared runner", adapter, own)
				}
			}
		})
	}
}
