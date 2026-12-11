package step10_test

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// processGlobals are the calls that change what every test in the process shares, so a test making one cannot
// run beside another. TestMain alone fixes the environment, once, before any test.
var processGlobals = map[string]bool{"Setenv": true, "Unsetenv": true, "Clearenv": true, "Chdir": true}

// The ordinary suite runs in parallel: every test and subtest of the default build starts with t.Parallel(), and
// none changes the process environment or working directory. The one exception is a test that captures the
// process-wide logger (captureWarnings or slog.SetDefault), which production code logs to; it and its subtests
// run alone, before the parallel ones. Build-tagged files (realproc, step10b_placement) drive the host and stay
// serial.
func TestEveryStep10TestRunsInParallel(t *testing.T) {
	t.Parallel()
	names, err := filepath.Glob("*_test.go")
	must(t, err)
	fset := token.NewFileSet()
	var tests int
	for _, name := range names {
		file, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
		must(t, err)
		if buildTagged(file) {
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Name.Name != "runWithGitOnlyPath" {
				for _, call := range globalCalls(fn.Body) {
					t.Errorf("%s: %s changes the process environment shared by parallel tests", fset.Position(call.Pos()), fn.Name.Name)
				}
			}
			param := testingParam(fn.Type)
			if fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || param == "" {
				continue
			}
			tests++
			serial := capturesLogger(fn.Body)
			if starts := startsParallel(fn.Body, param); starts == serial {
				t.Errorf("%s: %s starts parallel %v, want %v (it captures the process logger: %v)",
					fset.Position(fn.Pos()), fn.Name.Name, starts, !serial, serial)
			}
			for _, sub := range subtests(fn.Body) {
				if starts := startsParallel(sub.Body, testingParam(sub.Type)); starts == serial {
					t.Errorf("%s: a subtest of %s starts parallel %v, want %v", fset.Position(sub.Pos()), fn.Name.Name, starts, !serial)
				}
			}
		}
	}
	if tests < 100 {
		t.Fatalf("found %d tests, want the whole suite", tests)
	}
}

func buildTagged(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() >= file.Package {
			break
		}
		for _, c := range group.List {
			if constraint.IsGoBuild(c.Text) {
				return true
			}
		}
	}
	return false
}

// testingParam is the name of a function's one *testing.T parameter, or empty.
func testingParam(fn *ast.FuncType) string {
	if fn.Params == nil || len(fn.Params.List) != 1 || len(fn.Params.List[0].Names) != 1 {
		return ""
	}
	star, ok := fn.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return ""
	}
	if sel, ok := star.X.(*ast.SelectorExpr); !ok || sel.Sel.Name != "T" {
		return ""
	}
	return fn.Params.List[0].Names[0].Name
}

func startsParallel(body *ast.BlockStmt, param string) bool {
	if param == "" || len(body.List) == 0 {
		return false
	}
	stmt, ok := body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := stmt.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Parallel" {
		return false
	}
	recv, ok := sel.X.(*ast.Ident)
	return ok && recv.Name == param
}

// subtests are the function literals a body hands to a Run call as its test.
func subtests(body *ast.BlockStmt) []*ast.FuncLit {
	var out []*ast.FuncLit
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Run" {
			return true
		}
		if lit, ok := call.Args[1].(*ast.FuncLit); ok && testingParam(lit.Type) != "" {
			out = append(out, lit)
		}
		return true
	})
	return out
}

func capturesLogger(body *ast.BlockStmt) bool {
	var found bool
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			found = found || fun.Name == "captureWarnings"
		case *ast.SelectorExpr:
			found = found || fun.Sel.Name == "SetDefault"
		}
		return true
	})
	return found
}

func globalCalls(body *ast.BlockStmt) []*ast.CallExpr {
	var out []*ast.CallExpr
	ast.Inspect(body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && processGlobals[sel.Sel.Name] {
				out = append(out, call)
			}
		}
		return true
	})
	return out
}
