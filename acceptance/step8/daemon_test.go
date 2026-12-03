package step8_test

import (
	"bytes"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const faroImport = "github.com/Shiftuia/faro/"

// AC-6. Check the executable's call path and then run that same daemon
// composition with the fixture's broker transport, systemd and process ports.
func TestProductionEntrypointRunsWorkerLifecycle(t *testing.T) {
	root, err := filepath.Abs("../..")
	must(t, err)
	dir := filepath.Join(root, "cmd", "faro")
	main, err := parseEntrypoint(dir)
	if err != nil {
		t.Fatalf("read Faro's production entrypoint at cmd/faro: %v", err)
	}
	if !reachableCalls(main, "main")["runDaemon"] {
		t.Fatal("cmd/faro main must reach the runDaemon composition exercised by this test")
	}
	calls := reachableCalls(main, "runDaemon")
	for _, constructor := range []string{
		faroImport + "engine.NewWithBroker",
		faroImport + "adapters/hostres.New",
		faroImport + "worker.New",
	} {
		if !calls[constructor] {
			t.Errorf("daemon composition does not reach %s", constructor)
		}
	}
	t.Run("lifecycle", func(t *testing.T) { runDaemonOverlay(t, root, dir, "TestDaemonComposition") })
}

// K-63. Run the worker recovery fault through the daemon composition.
func TestDaemonWorkerRecoveryPrecedesBind(t *testing.T) {
	root, err := filepath.Abs("../..")
	must(t, err)
	runDaemonOverlay(t, root, filepath.Join(root, "cmd", "faro"), "TestWorkerRecoveryPrecedesBind",
		"testdata/daemon_recovery_test.go")
}

// K-26. Supply the fake host ports and leave repo checkout to the daemon's
// production composition. Run it in a child so a missing port cannot abort
// the rest of the suite.
func TestPrepareChecksOutPinnedRepo(t *testing.T) {
	root, err := filepath.Abs("../..")
	must(t, err)
	runDaemonOverlay(t, root, filepath.Join(root, "cmd", "faro"), "TestDaemonRepoCheckout",
		"repo_prepare_test.go", "testdata/repo_checkout_test.go")
}

func TestProductionDaemonRepoPrepareRegressions(t *testing.T) {
	root, err := filepath.Abs("../..")
	must(t, err)
	for _, name := range []string{
		"TestDaemonPassesPinnedSHAToCheckout",
		"TestDaemonFetchesBeforePinningRepo",
		"TestDaemonFetchUpdatesOnlyItsDestination",
		"TestDaemonReportsGitFetchTimeout",
		"TestDaemonReconcilesLeftoverPins",
	} {
		t.Run(name, func(t *testing.T) {
			runDaemonOverlay(t, root, filepath.Join(root, "cmd", "faro"), name,
				"repo_prepare_test.go", "repo_git_test.go", "testdata/repo_regressions_test.go")
		})
	}
}

func parseEntrypoint(dir string) ([]*ast.File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var source []*ast.File
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		match, err := build.Default.MatchFile(dir, name)
		if err != nil {
			return nil, err
		}
		if match {
			file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
			if err != nil {
				return nil, err
			}
			if file.Name.Name == "main" {
				source = append(source, file)
			}
		}
	}
	return source, nil
}

// A disconnected function containing the expected calls must not satisfy the
// entrypoint check. Follow package-local helpers and resolve renamed imports.
func TestEntrypointCheckerFixture(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", `package main
import writer "github.com/Shiftuia/faro/engine"
import actual "github.com/Shiftuia/faro/worker"
func main() { launch() }
func launch() { runDaemon() }
func runDaemon() { writer.NewWithBroker() }
func unused() { actual.New() }
`, 0)
	must(t, err)
	calls := reachableCalls([]*ast.File{f}, "main")
	want(t, calls["runDaemon"], true)
	want(t, calls[faroImport+"engine.NewWithBroker"], true)
	want(t, calls[faroImport+"worker.New"], false)
}

type daemonFunction struct {
	body    *ast.BlockStmt
	imports map[string]string
}

func reachableCalls(files []*ast.File, entry string) map[string]bool {
	local := map[string]daemonFunction{}
	for _, file := range files {
		imports := map[string]string{}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			name := filepath.Base(path)
			if imp.Name != nil {
				name = imp.Name.Name
			}
			imports[name] = path
		}
		for _, decl := range file.Decls {
			if decl, ok := decl.(*ast.FuncDecl); ok && decl.Recv == nil && decl.Body != nil {
				local[decl.Name.Name] = daemonFunction{decl.Body, imports}
			}
		}
	}
	calls := map[string]bool{}
	var follow func(string)
	follow = func(name string) {
		if calls[name] {
			return
		}
		calls[name] = true
		fn, ok := local[name]
		if !ok {
			return
		}
		ast.Inspect(fn.body, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.CallExpr:
				switch target := n.Fun.(type) {
				case *ast.Ident:
					follow(target.Name)
				case *ast.SelectorExpr:
					if qual, ok := target.X.(*ast.Ident); ok && fn.imports[qual.Name] != "" {
						calls[fn.imports[qual.Name]+"."+target.Sel.Name] = true
					}
				}
			case *ast.KeyValueExpr:
				if target, ok := n.Value.(*ast.Ident); ok {
					if _, isLocal := local[target.Name]; isLocal {
						follow(target.Name)
					}
				}
			}
			return true
		})
	}
	follow(entry)
	return calls
}

func runDaemonOverlay(t *testing.T, root, dir, testName string, extraFiles ...string) {
	t.Helper()
	// cmd/faro is package main, so a regular acceptance import is unavailable.
	// Overlay only test files. The compiler uses the real daemon implementation.
	scratch := t.TempDir()
	replace := map[string]string{}
	add := func(path string, raw []byte) {
		backing := filepath.Join(scratch, filepath.Base(path))
		must(t, os.WriteFile(backing, raw, 0600))
		replace[filepath.Join(dir, path)] = backing
	}
	add("step8_export_test.go", []byte("package main\nvar Step8RunDaemon = runDaemon\n"))
	// Flatten the internal test broker beside the copied tests to retain Go's
	// internal package boundary.
	fake := read(t, "../internal/brokertest/fake.go")
	add("step8_fake_broker_test.go", bytes.Replace(fake, []byte("package brokertest"), []byte("package main_test"), 1))
	metrics := read(t, "../internal/brokertest/metrics.go")
	add("step8_metrics_broker_test.go", bytes.Replace(metrics, []byte("package brokertest"), []byte("package main_test"), 1))
	builder := read(t, "../internal/shipped/shipped.go")
	add("step8_shipped_test.go", bytes.Replace(builder, []byte("package shipped"), []byte("package main_test"), 1))
	vocabulary := read(t, "../internal/shipped/vocabulary.go")
	add("step8_vocabulary_test.go", bytes.Replace(vocabulary, []byte("package shipped"), []byte("package main_test"), 1))
	results := read(t, "../internal/shipped/results.go")
	add("step8_results_test.go", bytes.Replace(results, []byte("package shipped"), []byte("package main_test"), 1))
	waits := read(t, "../internal/livewait/livewait.go")
	add("step8_livewait_test.go", bytes.Replace(waits, []byte("package livewait"), []byte("package main_test"), 1))
	files := []string{
		"cancel_test.go", "commits_test.go", "harness_test.go",
		"hostres_test.go", "lifecycle_test.go", "recovery_test.go", "systemd_test.go",
		"testdata/daemon_lifecycle_test.go",
	}
	for _, file := range append(files, extraFiles...) {
		name := "step8_" + filepath.Base(file)
		raw := bytes.Replace(read(t, file), []byte("package step8_test"), []byte("package main_test"), 1)
		raw = bytes.Replace(raw, []byte("\n\t\""+faroImport+"acceptance/internal/brokertest\""), nil, 1)
		raw = bytes.ReplaceAll(raw, []byte("brokertest."), nil)
		raw = bytes.Replace(raw, []byte("\n\t\""+faroImport+"acceptance/internal/shipped\""), nil, 1)
		raw = bytes.ReplaceAll(raw, []byte("shipped."), nil)
		raw = bytes.Replace(raw, []byte("\n\t\""+faroImport+"acceptance/internal/livewait\""), nil, 1)
		raw = bytes.ReplaceAll(raw, []byte("livewait."), nil)
		raw = bytes.ReplaceAll(raw, []byte("../step7/testdata/"), []byte("../../acceptance/step7/testdata/"))
		add(name, raw)
	}
	overlay := filepath.Join(scratch, "overlay.json")
	must(t, os.WriteFile(overlay, encode(t, struct{ Replace map[string]string }{replace}), 0600))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-overlay", overlay,
		"-run", testName, "./cmd/faro")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("exercise production daemon %s: %v\n%s", testName, err, out)
	}
	if !bytes.Contains(out, []byte("=== RUN   "+testName)) {
		t.Fatalf("daemon fixture %s did not run:\n%s", testName, out)
	}
}
