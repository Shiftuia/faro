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
// import) import no validator, regexp, IO, filesystem, network, database, randomness or reflect package, not the
// decoder registry, and not hostres contractv1 (only its leaves contractv1/types and contractv1/enum); validation
// lives in contract/decode. So the core can import the types without the validator.
// Spec: ADR-0001 §1 (`contract`: may import nothing); NFR-6; brief f3-01a2 (hostres $ids map to contractv1/types).
func TestContractTypesCarryNoValidator(t *testing.T) {
	n := 0
	for rel, f := range goFiles(t, "contract", false) {
		if strings.HasPrefix(rel, "contract/decode/") {
			continue
		}
		n++
		for _, p := range importsOf(f) {
			if isImpure(p) || p == "reflect" || hasPathPrefix(p, decodePkg) || p == hostresValidator {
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

// coreTimeSymbols are the only package-level symbols of package time the core may use freely (review 0005 R1-9,
// tightened by review 0006 R2-3): types, units, month and weekday constants, layout constants, UTC, FixedZone and
// ParseDuration. Two constructors are allowed only with an explicit `time.UTC` location argument (utcOnlyCalls).
// Everything else is refused:
//   - the clock and timers (Now, Since, Until, Sleep, After, Tick, NewTimer ...): time enters the core only as input;
//   - anything that resolves the Local zone: LoadLocation, Local, Unix, UnixMilli, UnixMicro (they return Local
//     times) and Parse (it uses Local when the input's offset matches it). Initialising Local reads $TZ and
//     /etc/localtime, so the core would touch the filesystem (NFR-6) and its output would depend on the host zone
//     (NFR-8 determinism, NFR-12 UTC only);
//   - a selector named Local on any value (t.Local() and the method value t.Local);
//   - a dot import of time.
var coreTimeSymbols = []string{
	"Time", "Duration", "Month", "Weekday", "Location",
	"Nanosecond", "Microsecond", "Millisecond", "Second", "Minute", "Hour",
	"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December",
	"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
	"UTC", "ParseDuration", "FixedZone",
	"RFC3339", "RFC3339Nano", "DateTime", "DateOnly", "TimeOnly",
}

// utcOnlyCalls are allowed only as direct calls whose location argument (the last one) is `time.UTC`:
// time.Date(y, mo, d, h, mi, s, ns, time.UTC) and time.ParseInLocation(layout, value, time.UTC).
var utcOnlyCalls = []string{"Date", "ParseInLocation"}

// timeViolations returns the forbidden uses of package time in one parsed file (see coreTimeSymbols). The local
// name of the time import is resolved, so an alias does not hide a call.
func timeViolations(f *ast.File) []string {
	var out []string
	timeName := ""
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "time" {
			timeName = "time"
			if imp.Name != nil {
				timeName = imp.Name.Name
			}
		}
	}
	if timeName == "." {
		return []string{"a dot import of time"}
	}
	isTime := func(e ast.Expr, sym string) bool {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok || timeName == "" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && id.Name == timeName && (sym == "" || sel.Sel.Name == sym)
	}
	allowed := map[ast.Node]bool{} // time.Date / time.ParseInLocation selectors of a UTC call
	ast.Inspect(f, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && len(c.Args) > 0 && isTime(c.Args[len(c.Args)-1], "UTC") {
			for _, sym := range utcOnlyCalls {
				if isTime(c.Fun, sym) {
					allowed[c.Fun] = true
				}
			}
		}
		return true
	})
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch {
		case isTime(sel, ""):
			name := sel.Sel.Name
			if slices.Contains(coreTimeSymbols, name) || allowed[sel] {
				return true
			}
			if slices.Contains(utcOnlyCalls, name) {
				out = append(out, "time."+name+" without an explicit time.UTC location")
			} else {
				out = append(out, "time."+name)
			}
		case sel.Sel.Name == "Local":
			out = append(out, "a .Local selector (host zone)")
		}
		return true
	})
	return out
}

// timeCheckCases are sources the core's time check must flag (true) or accept (false).
var timeCheckCases = map[string]bool{
	"package core\nimport tm \"time\"\nvar _, _ = tm.LoadLocation(\"Europe/Berlin\")\n":                                    true,
	"package core\nimport \"time\"\nvar _ = time.Now()\n":                                                                  true,
	"package core\nimport \"time\"\nvar _ = time.Local\n":                                                                  true,
	"package core\nimport \"time\"\nfunc f(x time.Time) time.Time { return x.Local() }\n":                                  true,
	"package core\nimport \"time\"\nfunc f(x time.Time) func() time.Time { return x.Local }\n":                             true,
	"package core\nimport . \"time\"\nvar _ = Second\n":                                                                    true,
	"package core\nimport \"time\"\nvar _ = time.Unix(0, 0).UTC()\n":                                                       true,
	"package core\nimport \"time\"\nvar _ = time.UnixMilli(0).UTC()\n":                                                     true,
	"package core\nimport \"time\"\nvar _ = time.UnixMicro(0)\n":                                                           true,
	"package core\nimport \"time\"\nvar _, _ = time.Parse(time.RFC3339, \"x\")\n":                                          true,
	"package core\nimport \"time\"\nvar _ = time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)\n":                               true,
	"package core\nimport \"time\"\nfunc f(l *time.Location) time.Time { return time.Date(1, 1, 1, 0, 0, 0, 0, l) }\n":     true,
	"package core\nimport \"time\"\nvar _ = time.Date\n":                                                                   true,
	"package core\nimport \"time\"\nvar _ = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC).Add(5 * time.Second)\n": false,
	"package core\nimport tm \"time\"\nvar _, _ = tm.ParseInLocation(tm.RFC3339Nano, \"x\", tm.UTC)\n":                     false,
	"package core\nimport \"time\"\nfunc f(x time.Time) int64 { return x.UTC().UnixMilli() }\n":                            false,
	"package core\nimport \"time\"\nvar _, _ = time.ParseDuration(\"5s\")\n":                                               false,
}

// TestTimeCheckCatchesForbiddenUses: the core's time check refuses the clock, the Local zone in every form (Unix*,
// Parse, Local, a Date or ParseInLocation without time.UTC, the method value x.Local) and a dot import, and accepts
// pure UTC uses. Spec: review 0005 R1-9 (a negative case for LoadLocation); review 0006 R2-3; NFR-6; NFR-8; NFR-12.
func TestTimeCheckCatchesForbiddenUses(t *testing.T) {
	for src, flagged := range timeCheckCases {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
		if err != nil {
			t.Fatalf("parse %q: %v", src, err)
		}
		if got := timeViolations(f); (len(got) > 0) != flagged {
			t.Errorf("timeViolations(%q) = %v, want flagged=%v", src, got, flagged)
		}
	}
}

// listedPkg is one line of `go list -deps -f '{{.Standard}} {{.ImportPath}}'`.
type listedPkg struct {
	path     string
	standard bool
}

// goListDeps returns the transitive dependencies of a package pattern (the matched packages included), offline.
func goListDeps(t *testing.T, pattern string) []listedPkg {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go not on PATH: %v", err)
	}
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.Standard}} {{.ImportPath}}", pattern)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps %s: %v\n%s", pattern, err, stderr.String())
	}
	var pkgs []listedPkg
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		std, path, ok := strings.Cut(line, " ")
		if ok {
			pkgs = append(pkgs, listedPkg{path, std == "true"})
		}
	}
	return pkgs
}

// contractClosureBans are the standard packages (and everything below them) that must not appear in the closure of
// the generated types: IO, filesystem, network, regex, randomness and reflection (brief f3-01a2). A name containing
// "jsonschema" is banned too.
var contractClosureBans = []string{"os", "io/fs", "net", "regexp", "math/rand", "reflect"}

// coreClosureBans are the standard packages ADR-0001 §1 forbids in core/* (os, os/exec, net, io/fs, database/*,
// math/rand, crypto/rand), plus regexp (NFR-19), applied to the whole closure.
var coreClosureBans = []string{"os", "io/fs", "net", "database", "math/rand", "crypto/rand", "regexp"}

func banned(p string, bans []string) bool {
	if strings.Contains(p, "jsonschema") {
		return true
	}
	for _, b := range bans {
		if hasPathPrefix(p, b) {
			return true
		}
	}
	return false
}

// isTypesPackage reports whether a non-standard package may sit in the closure of the generated types: faro's
// contract package or a subpackage of it other than decode, or a validator-free hostres leaf.
func isTypesPackage(p string) bool {
	return (hasPathPrefix(p, contractPkg) && !hasPathPrefix(p, decodePkg)) || p == hostresTypes || p == hostresEnum
}

// TestCoreIsPure bites from step 1 on, in two parts.
//   - The generated types: `go list -deps ./contract` holds no os, io/fs, net/..., regexp, math/rand, reflect or
//     jsonschema package; its only non-standard packages are faro's contract packages (decode excluded) and the
//     hostres leaves contractv1/types and contractv1/enum, and it does hold contractv1/types (the hostres $ids).
//   - The core: at least one package exists under core/ (step 1 creates the root; steps 3–4 fill it). Its closure
//     (`go list -deps ./core/...`) is limited to what ADR-0001 §1 allows core: the standard library without os,
//     io/fs, net, database, math/rand, crypto/rand and regexp; faro core/* packages; and contract with its closure
//     above. Its non-test files import no impure package directly and use only coreTimeSymbols of package time.
//
// Spec: NFR-6; ADR-0001 §1 (dependency table), §2 (pure core); AGENTS.md ("No IO, clock, or filesystem in core/");
// brief f3-01a ("core import bans tested with go list -deps"); brief f3-01a2 (TestCoreIsPure bites in step 1);
// hostres ADR-0003 §1 (models leaf).
func TestCoreIsPure(t *testing.T) {
	leaf := false
	for _, p := range goListDeps(t, "./contract") {
		if p.path == hostresTypes {
			leaf = true
		}
		if p.standard && banned(p.path, contractClosureBans) || !p.standard && (banned(p.path, nil) || !isTypesPackage(p.path)) {
			t.Errorf("the generated types (./contract) depend on %s; their closure must stay free of IO, regex, "+
				"randomness, reflection and validators (map hostres $ids to %s)", p.path, hostresTypes)
		}
	}
	if !leaf {
		t.Errorf("./contract does not depend on %s; faro's hostres $ids map to the hostres models leaf", hostresTypes)
	}
	core := 0
	for _, p := range goListDeps(t, "./core/...") {
		if hasPathPrefix(p.path, modulePath+"/core") {
			core++
			continue
		}
		if p.standard && banned(p.path, coreClosureBans) || !p.standard && (banned(p.path, nil) || !isTypesPackage(p.path)) {
			t.Errorf("the core depends on %s; ADR-0001 §1 allows only core/*, contract and the standard library "+
				"without os, io/fs, net, database, math/rand, crypto/rand and regexp", p.path)
		}
	}
	if core == 0 {
		t.Fatal("no package under core/ (go list -deps ./core/... listed none); step 1 creates the core root")
	}
	for rel, f := range goFiles(t, "core", false) {
		for _, imp := range f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); isImpure(p) {
				t.Errorf("%s imports %s (NFR-6)", rel, p)
			}
		}
		for _, v := range timeViolations(f) {
			t.Errorf("%s uses %s; the core may use only the pure symbols of package time (coreTimeSymbols; NFR-6, NFR-12)", rel, v)
		}
	}
}
