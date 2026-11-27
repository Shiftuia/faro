package acceptance_test

// Source-level checks: no Go file of the module imports regexp; the contract package declares every schema enum as
// a typed set of string constants (for `exhaustive`); the types package carries no validator; the decoder registry
// uses jsonschema/v6 with a refusing regexp engine; and the pure core imports no IO, clock, randomness, network,
// filesystem, exec or database package. All parse Go source with go/parser or ask `go list`; none can be switched
// off in a lint config.

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func hasPathPrefix(p, prefix string) bool { return p == prefix || strings.HasPrefix(p, prefix+"/") }

// goFiles parses every .go file under a repo directory (slash path), walking as the go command does: it skips
// "."- and "_"-prefixed directories, testdata, vendor and nested modules. withTests selects _test.go files too.
func goFiles(t *testing.T, rel string, withTests bool) map[string]*ast.File {
	t.Helper()
	root := filepath.Join(repoRoot, filepath.FromSlash(rel))
	fset := token.NewFileSet()
	out := map[string]*ast.File{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			if _, statErr := os.Stat(filepath.Join(p, "go.mod")); statErr == nil && p != filepath.Clean(repoRoot) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || (!withTests && strings.HasSuffix(p, "_test.go")) {
			return nil
		}
		f, perr := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if perr != nil {
			t.Errorf("parse %s: %v", p, perr)
			return nil
		}
		r, _ := filepath.Rel(filepath.Clean(repoRoot), p)
		out[filepath.ToSlash(r)] = f
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", rel, err)
	}
	return out
}

func importsOf(f *ast.File) []string {
	var out []string
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// TestNoGoFileImportsRegexp: no .go file of the module, tests included, imports regexp or a package below it.
// Spec: NFR-19 (no regexp import in the module, tests included); AGENTS.md ("No regex anywhere").
func TestNoGoFileImportsRegexp(t *testing.T) {
	files := goFiles(t, ".", true)
	seen := map[string]bool{}
	for rel, f := range files {
		top, _, _ := strings.Cut(rel, "/")
		seen[top] = true
		for _, p := range importsOf(f) {
			if hasPathPrefix(p, "regexp") {
				t.Errorf("%s imports %q (NFR-19)", rel, p)
			}
		}
	}
	for _, dir := range []string{"acceptance", "contract"} {
		if !seen[dir] {
			t.Errorf("no Go file found under %s/; the walk is broken or the package is missing", dir)
		}
	}
	t.Logf("checked %d Go files", len(files))
}

// typedStringConstants returns, for each named type declared in package contract (and any of its subpackages but
// decode), the set of string constants declared with that type (`const X T = "v"` or `const X = T("v")`).
func typedStringConstants(t *testing.T) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for rel, f := range goFiles(t, "contract", false) {
		if strings.HasPrefix(rel, "contract/decode/") {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, val := range vs.Values {
					typ := ""
					if id, ok := vs.Type.(*ast.Ident); ok {
						typ = id.Name
					}
					var lit *ast.BasicLit
					switch v := val.(type) {
					case *ast.BasicLit:
						lit = v
					case *ast.CallExpr:
						if id, ok := v.Fun.(*ast.Ident); ok && len(v.Args) == 1 {
							if b, ok := v.Args[0].(*ast.BasicLit); ok {
								typ, lit = id.Name, b
							}
						}
					}
					if typ == "" || lit == nil || lit.Kind != token.STRING {
						continue
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						continue
					}
					key := dir + "." + typ
					if out[key] == nil {
						out[key] = map[string]bool{}
					}
					out[key][s] = true
				}
			}
		}
	}
	return out
}

// reachableStringEnums returns every string enum a registry message can carry outside conditional rules: from the
// node of each required registry key it walks properties, items, additionalProperties, anyOf, oneOf and faro $refs;
// it skips allOf, if/then/else, not and dependent* (whose enums only narrow a typed field) and hostres $ids (typed in
// contractv1). Values are sorted and joined by ","; null is dropped.
func reachableStringEnums(t *testing.T) map[string]string {
	t.Helper()
	schemas, vendored := loadSchemas(t), loadVendored(t)
	skip := map[string]bool{"allOf": true, "if": true, "then": true, "else": true, "not": true, "dependentRequired": true,
		"dependentSchemas": true, "$defs": true, "$ref": true, "enum": true, "const": true, "default": true, "examples": true}
	visited := map[string]bool{}
	out := map[string]string{}
	var walk func(file string, node any, where string, isMap bool)
	walk = func(file string, node any, where string, isMap bool) {
		switch n := node.(type) {
		case map[string]any:
			if isMap {
				for _, k := range slices.Sorted(maps.Keys(n)) {
					walk(file, n[k], where+"/"+k, false)
				}
				return
			}
			if ref, ok := n["$ref"].(string); ok && !strings.HasPrefix(ref, hostresIDBase) {
				key, target, err := resolveRef(schemas, vendored, file, ref)
				if err != nil {
					t.Errorf("%s: %v", where, err)
				} else if !visited[key] {
					visited[key] = true
					f, _, _ := strings.Cut(key, "#")
					walk(f, target, key, false)
				}
			}
			if list, ok := n["enum"].([]any); ok {
				var vals []string
				for _, v := range list {
					if s, isString := v.(string); isString {
						vals = append(vals, s)
					}
				}
				if len(vals) > 0 {
					slices.Sort(vals)
					k := strings.Join(vals, ",")
					if _, dup := out[k]; !dup {
						out[k] = where
					}
				}
			}
			for _, k := range slices.Sorted(maps.Keys(n)) {
				if skip[k] || strings.HasPrefix(k, "x-") {
					continue
				}
				walk(file, n[k], where+"/"+k, k == "properties" || k == "patternProperties")
			}
		case []any:
			for i, v := range n {
				walk(file, v, where+"/"+strconv.Itoa(i), false)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(requiredKeys(t))) {
		node, err := resolveKey(schemas, key)
		if err != nil {
			continue // TestRegistryCoversTheContract reports it
		}
		file, _, _ := schemaKeyFile(key)
		walk(file, node, key, false)
	}
	return out
}

// TestSchemaEnumsAreTypedConstants: for every string enum a message can carry, package contract declares a named
// type whose string constants are exactly the enum values, so `exhaustive` can check every switch over it. Any type
// name is accepted. Spec: NFR-7; ADR-0003 §5 (generated kind → type table, `exhaustive` covers every switch);
// brief f3-01a (`exhaustive`).
func TestSchemaEnumsAreTypedConstants(t *testing.T) {
	enums := reachableStringEnums(t)
	if len(enums) < 30 {
		t.Fatalf("found only %d string enums; the walk is broken", len(enums))
	}
	consts := typedStringConstants(t)
	for _, values := range slices.Sorted(maps.Keys(enums)) {
		want := strings.Split(values, ",")
		found := false
		for _, set := range consts {
			if len(set) == len(want) && allIn(want, set) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("no type in package contract has exactly the string constants %v (enum at %s)", want, enums[values])
		}
	}
}

func allIn(values []string, set map[string]bool) bool {
	for _, v := range values {
		if !set[v] {
			return false
		}
	}
	return true
}

// impure are import paths (and everything below them) that the generated types and the core must not import
// directly. Spec: NFR-6; ADR-0001 §1 (contract may import nothing; core/* only contract and lower core/*).
var impure = []string{"os", "io/fs", "io/ioutil", "net", "database", "math/rand", "crypto/rand", "regexp", "syscall",
	"path/filepath", "log", "embed", "plugin", "unsafe"}

func isImpure(p string) bool {
	if strings.Contains(p, "jsonschema") || hasPathPrefix(p, "modernc.org") {
		return true
	}
	for _, bad := range impure {
		if hasPathPrefix(p, bad) {
			return true
		}
	}
	return false
}

// TestContractTypesCarryNoValidator: the non-test files of package contract (the generated types the core may
// import) import no validator, regexp, IO, filesystem, network, database or randomness package, and not the decoder
// registry; validation lives in contract/decode. So the core can import the types without the validator.
// Spec: ADR-0001 §1 (`contract`: may import nothing); NFR-6; hostres review 0007 (enum leaf free of the validator).
func TestContractTypesCarryNoValidator(t *testing.T) {
	n := 0
	for rel, f := range goFiles(t, "contract", false) {
		if strings.HasPrefix(rel, "contract/decode/") {
			continue
		}
		n++
		for _, p := range importsOf(f) {
			if isImpure(p) || hasPathPrefix(p, decodePkg) {
				t.Errorf("%s imports %s; the generated types must stay free of validators and IO", rel, p)
			}
		}
	}
	if n == 0 {
		t.Fatal("package contract has no non-test Go files")
	}
}

// TestDecoderIsASchemaValidatorThatRefusesRegex: package contract/decode imports
// github.com/santhosh-tekuri/jsonschema/v6 (a schema validator, not hand-written rules) and installs a regexp engine
// (UseRegexpEngine) on its compiler, so a regex keyword can never compile. Spec: brief f3-01a (hostres lessons: a
// schema validator; a refusing regexp engine); ADR-0003 §7 (runtime validation: jsonschema/v6); NFR-19.
func TestDecoderIsASchemaValidatorThatRefusesRegex(t *testing.T) {
	files := goFiles(t, "contract/decode", false)
	if len(files) == 0 {
		t.Fatal("package contract/decode has no non-test Go files")
	}
	validator, engine := false, false
	for _, f := range files {
		validator = validator || slices.Contains(importsOf(f), "github.com/santhosh-tekuri/jsonschema/v6")
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "UseRegexpEngine" {
				engine = true
			}
			return true
		})
	}
	if !validator {
		t.Error("contract/decode does not import github.com/santhosh-tekuri/jsonschema/v6")
	}
	if !engine {
		t.Error("contract/decode never calls UseRegexpEngine; install an engine that refuses every regex")
	}
}

// clockCalls are the time functions that read or wait on the wall clock; the core gets time only as an input.
var clockCalls = []string{"Now", "Since", "Until", "Sleep", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker"}

// TestCoreIsPure: at least one package exists under core/ (step 1 creates the root; steps 3–4 fill it). Its
// transitive dependencies (`go list -deps ./core/...`) hold no exec, signal, network, database, randomness or regexp
// package, no schema validator or SQLite driver, and no faro package outside core/ and contract/ (decode excluded);
// its non-test files import no impure package directly and call no wall-clock function of package time.
// Spec: NFR-6; ADR-0001 §1 (dependency table), §2 (pure core); AGENTS.md ("No IO, clock, or filesystem in core/");
// brief f3-01a ("core import bans tested with go list -deps, as hostres does for policy").
func TestCoreIsPure(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go not on PATH: %v", err)
	}
	cmd := exec.Command("go", "list", "-deps", "./core/...")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps ./core/...: %v\n%s", err, stderr.String())
	}
	deps := strings.Fields(string(out))
	core := 0
	for _, p := range deps {
		if hasPathPrefix(p, modulePath+"/core") {
			core++
		}
		bad := strings.Contains(p, "jsonschema") || hasPathPrefix(p, "modernc.org")
		for _, b := range []string{"os/exec", "os/signal", "net", "database", "math/rand", "crypto/rand", "regexp", "plugin"} {
			bad = bad || hasPathPrefix(p, b)
		}
		if hasPathPrefix(p, modulePath) && !hasPathPrefix(p, modulePath+"/core") && !hasPathPrefix(p, contractPkg) {
			bad = true
		}
		if hasPathPrefix(p, decodePkg) {
			bad = true
		}
		if bad {
			t.Errorf("the core depends on %s (NFR-6: no exec, network, database, randomness, regexp or validator)", p)
		}
	}
	if core == 0 {
		t.Fatalf("no package under core/ (go list -deps ./core/... listed none); step 1 creates the core root\n%s", stderr.String())
	}
	for rel, f := range goFiles(t, "core", false) {
		timeName := ""
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if isImpure(p) {
				t.Errorf("%s imports %s (NFR-6)", rel, p)
			}
			if p == "time" {
				timeName = "time"
				if imp.Name != nil {
					timeName = imp.Name.Name
				}
			}
		}
		if timeName == "" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == timeName && slices.Contains(clockCalls, sel.Sel.Name) {
					t.Errorf("%s calls time.%s; the core takes time only as an input (NFR-6, NFR-12)", rel, sel.Sel.Name)
				}
			}
			return true
		})
	}
}
