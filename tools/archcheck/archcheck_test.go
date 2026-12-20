package archcheck_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	faro    = "github.com/Shiftuia/faro"
	hostres = "github.com/Shiftuia/hostres"
)

type layerRule struct {
	from    string
	allow   []string
	closure bool
}

// Standard-library dependencies are unrestricted here. The core purity test
// separately restricts IO, clocks and randomness.
var layers = []layerRule{
	{from: faro + "/core", allow: []string{faro + "/core", faro + "/contract", faro + "/broker"}, closure: true},
	{from: faro + "/engine", allow: []string{
		faro + "/engine", faro + "/core", faro + "/contract", faro + "/broker", faro + "/store", faro + "/notify",
		// A declaration's result schemas are parsed once at config load; the engine registers and rebuilds them.
		faro + "/resultschema",
	}},
}

var restrictedImports = []struct {
	target, allowedFrom string
}{
	{target: hostres, allowedFrom: faro + "/adapters/hostres"},
	{target: faro + "/adapters", allowedFrom: faro + "/cmd/faro"},
}

type listedPackage struct {
	ImportPath     string
	Dir            string
	Standard       bool
	Imports        []string
	Deps           []string
	GoFiles        []string
	IgnoredGoFiles []string
}

func under(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func listPackages(t *testing.T, dir string) map[string]listedPackage {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-json", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list in %s: %v\n%s", dir, err, &stderr)
	}
	packages := map[string]listedPackage{}
	stream := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg listedPackage
		err := stream.Decode(&pkg)
		if err == io.EOF {
			return packages
		}
		if err != nil {
			t.Fatalf("decode go list stream: %v", err)
		}
		packages[pkg.ImportPath] = pkg
	}
}

func allowed(path string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool { return under(path, prefix) })
}

func violations(packages map[string]listedPackage) []string {
	var bad []string
	for path, pkg := range packages {
		for _, rule := range restrictedImports {
			// Hostres can import its own packages. The reservation applies to consumers.
			if under(path, rule.allowedFrom) || (rule.target == hostres && under(path, hostres)) {
				continue
			}
			for _, dep := range pkg.Imports {
				if under(dep, rule.target) {
					bad = append(bad, fmt.Sprintf("%s imports %s (reserved for %s)", path, dep, rule.allowedFrom))
				}
			}
		}
		for _, layer := range layers {
			if !under(path, layer.from) {
				continue
			}
			deps, relation := pkg.Imports, "imports"
			if layer.closure {
				deps, relation = pkg.Deps, "depends on"
			}
			for _, dep := range deps {
				if !packages[dep].Standard && !allowed(dep, layer.allow) {
					bad = append(bad, fmt.Sprintf("%s %s %s (outside %s layer)", path, relation, dep, layer.from))
				}
			}
		}
	}
	slices.Sort(bad)
	return bad
}

// TestFaroLayers checks the actual production package graph.
// INV-1
func TestFaroLayers(t *testing.T) {
	packages := listPackages(t, "../..")
	for _, prefix := range []string{faro + "/core", faro + "/engine"} {
		present := false
		for path := range packages {
			present = present || under(path, prefix)
		}
		if !present {
			t.Fatalf("go list found no packages under %s", prefix)
		}
	}
	for _, failure := range violations(packages) {
		t.Error(failure)
	}
}

// TestLayerFixture exercises the same decoder and rules as the repository check.
func TestLayerFixture(t *testing.T) {
	const root = "testdata/fixture"
	packages := listPackages(t, root)
	const bridge = "example.com/bridge"
	reserved := hostres + "/contractv1"
	if !slices.Contains(packages[faro+"/dispatch"].Imports, bridge) ||
		!slices.Contains(packages[bridge].Imports, reserved) {
		t.Fatal("fixture did not reach the reserved import through the outside module")
	}
	got := violations(packages)
	want := []string{
		bridge + " imports " + reserved + " (reserved for " + faro + "/adapters/hostres)",
		faro + "/api imports " + faro + "/adapters/hostres (reserved for " + faro + "/cmd/faro)",
		faro + "/contract imports " + hostres + "/contractv1 (reserved for " + faro + "/adapters/hostres)",
		faro + "/core/task depends on " + faro + "/store (outside " + faro + "/core layer)",
		faro + "/core/task depends on " + hostres + "/contractv1 (outside " + faro + "/core layer)",
		faro + "/engine imports " + faro + "/adapters/hostres (outside " + faro + "/engine layer)",
		faro + "/engine imports " + faro + "/adapters/hostres (reserved for " + faro + "/cmd/faro)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("violations = %q, want %q", got, want)
	}
}

// adapterNames are tool names that only their adapter may spell (ADR 0030):
// the runner owns its secret names and the broker adapter its executable, so
// neither reaches a package that composes or configures them generically.
var adapterNames = []struct{ from, name string }{
	{faro + "/config", "CLAUDE_"},
	{faro + "/adapters/podman", "CLAUDE_"},
	{faro + "/worker", "hostres"},
}

// TestAdapterNamesStayInTheirAdapter reads every production file of each
// package, whatever its build constraints, comments included.
func TestAdapterNamesStayInTheirAdapter(t *testing.T) {
	packages := listPackages(t, "../..")
	for _, rule := range adapterNames {
		files := 0
		for path, pkg := range packages {
			if !under(path, rule.from) {
				continue
			}
			files += scanNames(t, path, pkg, []string{rule.name})
		}
		if files == 0 {
			t.Errorf("go list found no production files under %s", rule.from)
		}
	}
}

// cliNames name the agent CLIs and the Claude vendor. Only each CLI's Runner
// adapter and the composition root that registers it by route cli may spell
// them (ADR 0030): the worker, the container runtime and every other package
// reach a CLI through the Runner port.
var cliNames = []string{"claude", "anthropic", "codex"}

// cliNameRoles may name a CLI besides the Runner adapters themselves: the
// composition root, the generated contract (it holds the Runner registry's
// typed keys, whose schema TestFaroVocabulary admits as whole registry values
// alone), the screenshot fixture (dev tooling that configures one account of
// every CLI so the accounts panel shows each) and the test-only trees, which
// are not production.
var cliNameRoles = []string{faro + "/contract", faro + "/cmd/faro", faro + "/internal/uishots", faro + "/acceptance", faro + "/tools"}

// TestCLINamesStayInTheRunnerAdapter reads every production file of the
// module outside the Runner adapters and the composition root, whatever its
// build constraints, comments included. A Runner adapter is a package under
// adapters that asserts it implements the port (var _ worker.Runner = ...),
// so a new CLI's adapter owns its names without a list kept here; an agy-like
// adapter may name another vendor's models it meters in a pool of its own.
func TestCLINamesStayInTheRunnerAdapter(t *testing.T) {
	packages := listPackages(t, "../..")
	owners := slices.Concat(runnerAdapters(t, packages), cliNameRoles)
	if len(owners) == len(cliNameRoles) {
		t.Fatal("go list found no Runner adapter under " + faro + "/adapters")
	}
	scanned := 0
	for path, pkg := range packages {
		if pkg.Standard || !under(path, faro) || allowed(path, owners) {
			continue
		}
		scanned += scanNames(t, path, pkg, cliNames)
	}
	if scanned == 0 {
		t.Error("go list found no production files outside the Runner adapters")
	}
}

// runnerAdapters are the packages under adapters whose production files
// assert the Runner port with a blank variable of type worker.Runner.
func runnerAdapters(t *testing.T, packages map[string]listedPackage) []string {
	t.Helper()
	var out []string
	for path, pkg := range packages {
		if !under(path, faro+"/adapters") {
			continue
		}
		for _, file := range pkg.GoFiles {
			parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(pkg.Dir, file), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			if assertsRunner(parsed) {
				out = append(out, path)
				break
			}
		}
	}
	slices.Sort(out)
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
			sel, ok := value.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Runner" {
				continue
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "worker" {
				return true
			}
		}
	}
	return false
}

// scanNames reports each line of pkg's production files that names one of
// names, case-insensitively, and returns how many files it read.
func scanNames(t *testing.T, path string, pkg listedPackage, names []string) int {
	t.Helper()
	files := 0
	for _, file := range slices.Concat(pkg.GoFiles, pkg.IgnoredGoFiles) {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		files++
		source, err := os.ReadFile(filepath.Join(pkg.Dir, file))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(strings.ToLower(string(source)), "\n") {
			for _, name := range names {
				if strings.Contains(line, strings.ToLower(name)) {
					t.Errorf("%s/%s:%d names %q, which belongs to its adapter", path, file, i+1, name)
				}
			}
		}
		for _, hit := range splitNames(t, file, source, names) {
			t.Errorf("%s/%s:%s, which belongs to its adapter", path, file, hit)
		}
	}
	return files
}

// splitNames reports each concatenation of string literals in source whose
// folded value names one of names, case-insensitively: a name split across
// literals is still that name.
func splitNames(t *testing.T, file string, source []byte, names []string) []string {
	t.Helper()
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file, source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	var hits []string
	ast.Inspect(parsed, func(n ast.Node) bool {
		sum, ok := n.(*ast.BinaryExpr)
		if !ok || sum.Op != token.ADD {
			return true
		}
		folded, ok := foldString(sum)
		if !ok {
			return true
		}
		for _, name := range names {
			if strings.Contains(strings.ToLower(folded), strings.ToLower(name)) {
				hits = append(hits, fmt.Sprintf("%d spells %q across literals", fset.Position(sum.Pos()).Line, name))
			}
		}
		// The operands are part of this sum: one report per concatenation.
		return false
	})
	return hits
}

// foldString is the value of a constant string expression built from
// literals, parentheses and +.
func foldString(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.ParenExpr:
		return foldString(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		x, okX := foldString(e.X)
		y, okY := foldString(e.Y)
		return x + y, okX && okY
	default:
		return "", false
	}
}

// The name scan sees through a literal split to dodge it.
func TestNameScanFoldsSplitLiterals(t *testing.T) {
	src := []byte("package p\n\nconst dir = \".cla\" + (\"ude\" + \"/\")\n\nvar ok = \"cl\" + \"aim\"\n")
	hits := splitNames(t, "p.go", src, cliNames)
	if len(hits) != 1 || !strings.HasPrefix(hits[0], "3 ") {
		t.Fatalf("split names %q, want one on line 3", hits)
	}
}
