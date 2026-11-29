package step5_test

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Shiftuia/faro/store"
)

// Method names carry a leading dot to distinguish them from package functions.
func storeCalls(t *testing.T) map[string][]string {
	t.Helper()
	const dir = "../../store"
	pkg, err := build.Default.ImportDir(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string][]string{}
	for _, name := range pkg.GoFiles {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		if ast.IsGenerated(file) {
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil {
				name = "." + name
			}
			targets := calls[name]
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				// Include function and method values passed to a shared query helper.
				for _, expr := range append([]ast.Expr{call.Fun}, call.Args...) {
					switch f := expr.(type) {
					case *ast.Ident:
						targets = append(targets, f.Name)
					case *ast.SelectorExpr:
						targets = append(targets, "."+f.Sel.Name)
					}
				}
				return true
			})
			calls[name] = targets
		}
	}
	return calls
}

// INV-7
func TestSoleTimestampCodec(t *testing.T) {
	calls := storeCalls(t)
	for _, method := range []string{"SwitchRows", "NextDeadline", "DispatchableCommands", "ClaimCommandAttempt",
		"HealthCounts", "InsightCost", "InsightRunTimes", "InsightWaits", "InsightFailureRate"} {
		if !reachesCall(calls, "."+method, "CanonicalTS", map[string]bool{}) {
			t.Errorf("store.%s has no call path to CanonicalTS", method)
		}
	}
}

func TestStoreQueryBoundary(t *testing.T) {
	queries := reflect.TypeFor[store.Queries]()
	if field, ok := queries.FieldByName("Queries"); ok && field.IsExported() {
		t.Errorf("store.New(tx).Queries exposes raw sqlc methods such as NextDeadline")
	}
	if method, ok := reflect.PointerTo(queries).MethodByName("WithTx"); ok {
		if method.Type.NumOut() != 1 || method.Type.Out(0) != reflect.PointerTo(queries) {
			t.Errorf("store.New(tx).WithTx exposes a handle outside the store timestamp wrappers")
		}
	}
}

func reachesCall(calls map[string][]string, name, target string, seen map[string]bool) bool {
	if seen[name] {
		return false
	}
	seen[name] = true
	for _, next := range calls[name] {
		if next == target || reachesCall(calls, next, target, seen) {
			return true
		}
	}
	return false
}
