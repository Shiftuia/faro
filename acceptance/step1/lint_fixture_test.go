package acceptance_test

// Review 0005 R1-5: `exhaustive` must fail a switch over a faro enum that omits a value, even when the switch has a
// `default` (FR-14, NFR-7: adding an enum value must break every switch that does not handle it). The test lints a
// fixture in a copy of the tracked tree with the repository's own golangci-lint config.

import (
	"errors"
	"go/ast"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// copyTrackedTree copies the tracked files (work-tree contents, no .git) into a temporary directory.
func copyTrackedTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	ls := exec.Command("git", "ls-files", "-z", "--cached")
	ls.Dir = root
	listing, err := ls.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	dir := t.TempDir()
	for _, rel := range strings.Split(string(listing), "\x00") {
		if rel == "" {
			continue
		}
		src := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(src)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// enumConstants finds the type in package contract whose string constants are exactly values, and returns its name
// and the constant name of each value.
func enumConstants(t *testing.T, values []string) (string, map[string]string) {
	t.Helper()
	byType := map[string]map[string]string{} // type -> value -> const name
	for _, f := range goFiles(t, "contract", false) {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != len(vs.Values) {
					continue
				}
				for i, val := range vs.Values {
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
					if byType[typ] == nil {
						byType[typ] = map[string]string{}
					}
					byType[typ][s] = vs.Names[i].Name
				}
			}
		}
	}
	for typ, consts := range byType {
		if len(consts) != len(values) {
			continue
		}
		all := true
		for _, v := range values {
			_, ok := consts[v]
			all = all && ok
		}
		if all {
			return typ, consts
		}
	}
	t.Fatalf("package contract has no type with exactly the constants %v", values)
	return "", nil
}

// exhaustiveFixture is a switch over typ with the given cases and a default.
func exhaustiveFixture(pkg, typ string, cases []string) string {
	var b strings.Builder
	b.WriteString("package " + pkg + "\n\nimport \"github.com/Shiftuia/faro/contract\"\n\n")
	b.WriteString("// ExhaustiveFixture is an acceptance fixture (review 0005 R1-5).\n")
	b.WriteString("func ExhaustiveFixture(s contract." + typ + ") int {\n\tswitch s {\n")
	for i, c := range cases {
		b.WriteString("\tcase contract." + c + ":\n\t\treturn " + strconv.Itoa(i+1) + "\n")
	}
	b.WriteString("\tdefault:\n\t\treturn 0\n\t}\n}\n")
	return b.String()
}

// TestExhaustiveIgnoresDefault: in a copy of the tracked tree, a core switch over the task-state enum that lists all
// values but one and has a `default` fails `golangci-lint run --enable-only exhaustive` with the repository config;
// the same switch listing every value passes (control). Skipped with -short or without golangci-lint.
// Spec: review 0005 R1-5; NFR-7; FR-14.
func TestExhaustiveIgnoresDefault(t *testing.T) {
	if testing.Short() {
		t.Skip("runs golangci-lint in a copy of the tree; skipped with -short")
	}
	for _, tool := range []string{"git", "golangci-lint"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH: %v", tool, err)
		}
	}
	values, _ := stringList(dig(loadSchemas(t)["common.v1.json"], "$defs", "task_state", "enum"))
	slices.Sort(values)
	typ, consts := enumConstants(t, values)
	var names []string
	for _, v := range values {
		names = append(names, consts[v])
	}
	dir := copyTrackedTree(t)
	// The fixture is its own package under core/ with a fixed name, so it never mixes package names with the core
	// packages of the tree (amendment 3c).
	const pkg = "zzexhaustivefixture"
	fixtureDir := filepath.Join(dir, "core", pkg)
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lint := func(cases []string) (string, error) {
		fixture := filepath.Join(fixtureDir, "fixture.go")
		if err := os.WriteFile(fixture, []byte(exhaustiveFixture(pkg, typ, cases)), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("golangci-lint", "run", "--enable-only", "exhaustive", "./core/...")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := lint(names); err != nil {
		t.Fatalf("control: a switch over every %s value fails lint (the fixture setup is broken): %v\n%s", typ, err, out)
	}
	out, err := lint(names[1:])
	if err == nil {
		t.Errorf("a switch over %s without %s but with a default passes exhaustive; set default-signifies-exhaustive: false", typ, names[0])
	} else if !strings.Contains(out, "missing") {
		t.Errorf("golangci-lint failed, but not on the missing case:\n%s", out)
	}
}
