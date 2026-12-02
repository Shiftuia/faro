package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// RetainedBrokerRuns must return ref-only records from the single stage_runs
// reference query without loading full broker.Run state, decoding stored
// observations or start jobs, or introducing a partial broker.Run loader
// (ADR 0031).
func TestRetainedBrokerRunsStructureIsRefOnly(t *testing.T) {
	checkBrokerRetainedRefType(t)
	checkEngineRetainedRefOnlyPath(t)
}

func checkBrokerRetainedRefType(t *testing.T) {
	t.Helper()
	files := parseProductionGoFiles(t, "../broker")
	structs := map[string]*ast.StructType{}
	var journal *ast.InterfaceType
	for _, f := range files {
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if st, ok := ts.Type.(*ast.StructType); ok {
					structs[ts.Name.Name] = st
				}
				if ts.Name.Name == "Journal" {
					if iface, ok := ts.Type.(*ast.InterfaceType); ok {
						journal = iface
					}
				}
			}
		}
	}
	if journal == nil {
		t.Fatal("missing broker.Journal interface")
	}
	var retainedMethod *ast.FuncType
	for _, field := range journal.Methods.List {
		for _, name := range field.Names {
			if name.Name == "RetainedBrokerRuns" {
				ft, ok := field.Type.(*ast.FuncType)
				if !ok {
					t.Fatal("broker.Journal.RetainedBrokerRuns is not a method")
				}
				retainedMethod = ft
			}
		}
	}
	if retainedMethod == nil {
		t.Fatal("missing broker.Journal.RetainedBrokerRuns method")
	}
	results := flattenFieldTypes(retainedMethod.Results)
	if len(results) != 2 || exprTypeName(results[1]) != "error" {
		t.Fatalf("broker.Journal.RetainedBrokerRuns must return ([]<ref>, error), got %d results", len(results))
	}
	slice, ok := results[0].(*ast.ArrayType)
	if !ok || slice.Len != nil {
		t.Fatalf("broker.Journal.RetainedBrokerRuns first result = %s, want slice of ref-only struct", exprTypeName(results[0]))
	}
	elemIdent, ok := slice.Elt.(*ast.Ident)
	if !ok {
		t.Fatalf("broker.Journal.RetainedBrokerRuns slice element = %s, want named struct in package broker", exprTypeName(slice.Elt))
	}
	if elemIdent.Name == "Run" {
		t.Errorf("broker.Journal.RetainedBrokerRuns must return a dedicated ref-only type, not []broker.Run")
		return
	}
	st, ok := structs[elemIdent.Name]
	if !ok {
		t.Fatalf("broker.%s is not a struct defined in package broker", elemIdent.Name)
	}
	var uuidCount, refCount, intCount int
	for _, field := range st.Fields.List {
		count := max(1, len(field.Names))
		typ := exprTypeName(field.Type)
		switch typ {
		case "contract.UUID":
			uuidCount += count
		case "contract.BrokerRef":
			refCount += count
		case "int":
			intCount += count
		default:
			t.Errorf("ref-only record broker.%s must not carry field of type %s", elemIdent.Name, typ)
		}
	}
	if uuidCount != 1 || refCount != 1 || intCount > 1 {
		t.Errorf("ref-only record broker.%s has (UUID=%d, BrokerRef=%d, int=%d), want (1, 1, 0..1)",
			elemIdent.Name, uuidCount, refCount, intCount)
	}
}

func checkEngineRetainedRefOnlyPath(t *testing.T) {
	t.Helper()
	files := parseProductionGoFiles(t, ".")
	pkgFuncs := map[string]*ast.FuncDecl{}
	var retainedMethod *ast.FuncDecl
	var runProducers []string

	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Name.Name == "loadRunRef" {
				t.Errorf("engine must not keep partial loader %s", fn.Name.Name)
			}
			if fn.Recv == nil {
				pkgFuncs[fn.Name.Name] = fn
			} else if recvBaseType(fn.Recv) == "Engine" && fn.Name.Name == "RetainedBrokerRuns" {
				retainedMethod = fn
			}
			if constructsBrokerRun(fn.Body) {
				runProducers = append(runProducers, funcLabel(fn))
				for _, paramType := range flattenFieldTypes(fn.Type.Params) {
					if exprTypeName(paramType) == "bool" {
						t.Errorf("broker.Run producer %s must not take a bool decode-skip flag", funcLabel(fn))
					}
				}
			}
		}
	}
	if retainedMethod == nil {
		t.Fatal("missing (*Engine).RetainedBrokerRuns method")
	}
	if !slices.Equal(runProducers, []string{"loadCapacityRun"}) {
		t.Errorf("engine broker.Run producers = %v, want single unflagged producer [loadCapacityRun]", runProducers)
	}

	// Walk every intra-package function and selector reachable from
	// (*Engine).RetainedBrokerRuns so an indirect helper cannot hide a
	// BrokerRun query or observation/job decode.
	visitedFuncs := map[string]bool{}
	seenCalls := map[string]bool{}
	var walk func(body *ast.BlockStmt)
	walk = func(body *ast.BlockStmt) {
		ast.Inspect(body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				name := calledName(x.Fun)
				if name != "" {
					seenCalls[name] = true
					if callee, ok := pkgFuncs[name]; ok && !visitedFuncs[name] {
						visitedFuncs[name] = true
						walk(callee.Body)
					}
				}
			case *ast.Ident:
				if callee, ok := pkgFuncs[x.Name]; ok && !visitedFuncs[x.Name] {
					seenCalls[x.Name] = true
					visitedFuncs[x.Name] = true
					walk(callee.Body)
				}
			}
			return true
		})
	}
	walk(retainedMethod.Body)

	for _, required := range []string{"RetainedBrokerRuns", "storedRef"} {
		if !seenCalls[required] {
			t.Errorf("(*Engine).RetainedBrokerRuns must reach %s", required)
		}
	}
	forbidden := []string{
		"BrokerRun",
		"loadCapacityRun",
		"loadRun",
		"loadRunRef",
		"storedObservation",
		"validObservation",
		"decodeStored",
		"validPayload",
	}
	for _, name := range forbidden {
		if seenCalls[name] {
			t.Errorf("(*Engine).RetainedBrokerRuns must not reach %s", name)
		}
	}
}

func parseProductionGoFiles(t *testing.T, dir string) []*ast.File {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", filepath.Join(dir, name), err)
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Fatalf("no production Go files found in %s", dir)
	}
	return files
}

func flattenFieldTypes(list *ast.FieldList) []ast.Expr {
	if list == nil {
		return nil
	}
	var out []ast.Expr
	for _, field := range list.List {
		count := max(1, len(field.Names))
		for range count {
			out = append(out, field.Type)
		}
	}
	return out
}

func exprTypeName(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprTypeName(x.X) + "." + x.Sel.Name
	case *ast.StarExpr:
		return "*" + exprTypeName(x.X)
	case *ast.ArrayType:
		if x.Len == nil {
			return "[]" + exprTypeName(x.Elt)
		}
		return "[...]" + exprTypeName(x.Elt)
	default:
		return "<other>"
	}
}

func recvBaseType(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	t := recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	return exprTypeName(t)
}

func funcLabel(fn *ast.FuncDecl) string {
	if fn.Recv == nil {
		return fn.Name.Name
	}
	return recvBaseType(fn.Recv) + "." + fn.Name.Name
}

func constructsBrokerRun(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if ok && len(lit.Elts) > 0 && exprTypeName(lit.Type) == "broker.Run" {
			found = true
			return false
		}
		return true
	})
	return found
}

func calledName(fun ast.Expr) string {
	switch x := fun.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.IndexExpr:
		return calledName(x.X)
	case *ast.IndexListExpr:
		return calledName(x.X)
	default:
		return ""
	}
}
