package boundary_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const notifierAdapter = "github.com/Shiftuia/faro/adapters/discord"

// callSite is one call in cmd/faro's production source: the function it sits
// in and its position.
type callSite struct {
	in  string
	pos token.Position
}

// productionCalls parses cmd/faro's non-test files and returns, for every
// called name, where it is called. A call through the notifier adapter's
// package is keyed "adapter.<Name>" whatever the file imports it as.
func productionCalls(t *testing.T) map[string][]callSite {
	t.Helper()
	dir := filepath.Join(repoRoot, "cmd", "faro")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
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
		adapter := ""
		for _, imp := range file.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == notifierAdapter {
				adapter = path.Base(p)
				if imp.Name != nil {
					adapter = imp.Name.Name
				}
			}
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
					if x, ok := callee.X.(*ast.Ident); ok && adapter != "" && x.Name == adapter {
						key = "adapter." + callee.Sel.Name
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

// TestServeBuildsItsNotifierOnceBeforeRegistering: `faro serve` reads the
// webhook file exactly once, through one constructor call, before it
// registers the build's vocabulary, and hands that one notifier to whichever
// serving path it takes. A second read after registration could refuse a
// start whose config.applied is already committed, whenever the owner
// replaces the file in between.
//
// Helpers may stand between the registering function and the constructor,
// such as the pre-database checks `faro config validate` shares: following
// the calls from the registering function, each function on the way makes
// exactly one call that leads to the constructor, and the registering
// function's call comes before its registration.
func TestServeBuildsItsNotifierOnceBeforeRegistering(t *testing.T) {
	calls := productionCalls(t)
	constructed := calls["adapter.New"]
	registered := calls["registerVocabulary"]
	if len(constructed) != 1 || len(registered) != 1 {
		t.Fatalf("cmd/faro constructs the notifier at %v and registers the vocabulary at %v; want exactly one of each",
			constructed, registered)
	}
	// builds holds the constructor and every function that reaches it.
	builds := map[string]bool{"adapter.New": true}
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
	reg := registered[0]
	for fn, seen := reg.in, map[string]bool{}; fn != "adapter.New"; {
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
