package boundary_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// notifierAdapters are the packages of the Notifier adapters serve builds:
// every package under adapters whose production files import the Notifier
// port's package notify, so a new sink is held to the rule without a list
// kept here.
func notifierAdapters(t *testing.T) []string {
	t.Helper()
	const module = "github.com/Shiftuia/faro"
	root := filepath.Join(repoRoot, "adapters")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		files, err := filepath.Glob(filepath.Join(root, e.Name(), "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(files, func(file string) bool {
			if strings.HasSuffix(file, "_test.go") {
				return false
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			return slices.ContainsFunc(parsed.Imports, func(imp *ast.ImportSpec) bool {
				return imp.Path.Value == strconv.Quote(module+"/notify")
			})
		}) {
			out = append(out, module+"/adapters/"+e.Name())
		}
	}
	if len(out) == 0 {
		t.Fatal("no adapter under adapters/ imports the Notifier port")
	}
	return out
}

// callSite is one call in cmd/faro's production source: the function it sits
// in and its position.
type callSite struct {
	in  string
	pos token.Position
}

// productionCalls parses cmd/faro's non-test files and returns, for every
// called name, where it is called. A call through a notifier adapter's
// package is keyed "<package base>.<Name>" whatever the file imports it as.
func productionCalls(t *testing.T) map[string][]callSite {
	t.Helper()
	dir := filepath.Join(repoRoot, "cmd", "faro")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	notifiers := notifierAdapters(t)
	calls := map[string][]callSite{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		// adapters maps each notifier adapter's local name in this file to its package base.
		adapters := map[string]string{}
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !slices.Contains(notifiers, p) {
				continue
			}
			local := path.Base(p)
			if imp.Name != nil {
				local = imp.Name.Name
			}
			adapters[local] = path.Base(p)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				key := ""
				switch callee := call.Fun.(type) {
				case *ast.Ident:
					key = callee.Name
				case *ast.SelectorExpr:
					if x, ok := callee.X.(*ast.Ident); ok && adapters[x.Name] != "" {
						key = adapters[x.Name] + "." + callee.Sel.Name
					}
				}
				if key != "" {
					calls[key] = append(calls[key], callSite{in: fn.Name.Name, pos: fset.Position(call.Pos())})
				}
				return true
			})
		}
	}
	return calls
}

// TestServeBuildsItsNotifierOnceBeforeRegistering: `faro serve` reads each
// notifier's secret file (the chat's webhook address, the webhook sink's
// HMAC key) exactly once, through one constructor call per adapter, before it
// registers the build's vocabulary, and hands that one notifier to whichever
// serving path it takes. A second read after registration could refuse a
// start whose config.applied is already committed, whenever the owner
// replaces the file in between.
//
// Helpers may stand between the registering function and a constructor,
// such as the pre-database checks `faro config validate` shares: following
// the calls from the registering function, each function on the way makes
// exactly one call that leads to the constructor, and the registering
// function's call comes before its registration.
func TestServeBuildsItsNotifierOnceBeforeRegistering(t *testing.T) {
	calls := productionCalls(t)
	registered := calls["registerVocabulary"]
	if len(registered) != 1 {
		t.Fatalf("cmd/faro registers the vocabulary at %v; want exactly one", registered)
	}
	for _, adapter := range notifierAdapters(t) {
		constructor := path.Base(adapter) + ".New"
		t.Run(path.Base(adapter), func(t *testing.T) {
			if constructed := calls[constructor]; len(constructed) != 1 {
				t.Fatalf("cmd/faro constructs the notifier at %v; want exactly one", constructed)
			}
			requireBuiltBeforeRegistering(t, calls, constructor, registered[0])
		})
	}
}

// requireBuiltBeforeRegistering follows the calls from reg's function down to
// constructor: one call leading there per function on the way, the first
// before reg.
func requireBuiltBeforeRegistering(t *testing.T, calls map[string][]callSite, constructor string, reg callSite) {
	t.Helper()
	// builds holds the constructor and every function that reaches it.
	builds := map[string]bool{constructor: true}
	for grown := true; grown; {
		grown = false
		for name := range builds {
			for _, site := range calls[name] {
				if !builds[site.in] {
					builds[site.in], grown = true, true
				}
			}
		}
	}
	for fn, seen := reg.in, map[string]bool{}; fn != constructor; {
		if seen[fn] {
			t.Fatalf("the calls from %s to the notifier constructor loop through %s", reg.in, fn)
		}
		seen[fn] = true
		var next []callSite
		var callee string
		for name := range builds {
			for _, site := range calls[name] {
				if site.in == fn {
					next, callee = append(next, site), name
				}
			}
		}
		if len(next) != 1 {
			t.Fatalf("%s makes %d calls leading to the notifier constructor, at %v; want exactly one", fn, len(next), next)
		}
		if fn == reg.in && (next[0].pos.Filename != reg.pos.Filename || next[0].pos.Offset >= reg.pos.Offset) {
			t.Errorf("%s builds the notifier at %v, after registering at %v; want it built first", fn, next[0].pos, reg.pos)
		}
		fn = callee
	}
}
