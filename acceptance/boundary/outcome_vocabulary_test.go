package boundary_test

import (
	"encoding/json"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// executeOutcomeNames are the outcomes of every shipped declaration's execute stages, read from the status enums of
// the result schemas they name, but done and blocked, which every execute stage has.
func executeOutcomeNames(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join(repoRoot, "config", "work-types")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var d struct {
			Stages []struct {
				Agent *struct {
					ResultSchema string `json:"result_schema"`
				} `json:"agent"`
			} `json:"stages"`
		}
		readJSONFile(t, filepath.Join(dir, entry.Name()), &d)
		for _, s := range d.Stages {
			if s.Agent == nil {
				continue
			}
			var schema struct {
				Properties struct {
					Status struct {
						Enum []string `json:"enum"`
					} `json:"status"`
				} `json:"properties"`
			}
			readJSONFile(t, filepath.Join(dir, "schemas", strings.TrimPrefix(s.Agent.ResultSchema, "faro/")+".json"), &schema)
			for _, name := range schema.Properties.Status.Enum {
				if name != "done" && name != "blocked" && !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
	}
	return names
}

func readJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// outcomeLiterals is every string literal of the production Go under dir (its test files, testdata and the
// conformance kits aside) that is exactly one of names, as "path:line name".
func outcomeLiterals(t *testing.T, dir string, names []string) []string {
	t.Helper()
	var found []string
	root := filepath.Join(repoRoot, dir)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && (entry.Name() == "testdata" || slices.ContainsFunc(conformanceKits, func(kit string) bool {
				return path == filepath.Join(repoRoot, kit)
			})) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file := token.NewFileSet().AddFile(path, -1, len(source))
		var lexer scanner.Scanner
		lexer.Init(file, source, nil, 0)
		for {
			pos, kind, literal := lexer.Scan()
			if kind == token.EOF {
				return nil
			}
			if kind != token.STRING {
				continue
			}
			if value, err := strconv.Unquote(literal); err == nil && slices.Contains(names, value) {
				found = append(found, path+":"+strconv.Itoa(file.PositionFor(pos, false).Line)+" "+value)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// An execute stage's outcomes mean what its declared rules say: the graph, the worker and the harvest never spell an
// outcome name but done and blocked (test_wrong, test_right, no_tests, rerun, recheck, approve, changes, declined), so
// a new outcome, or one renamed, needs a declaration and no Go change there.
func TestExecuteOutcomeNamesStayData(t *testing.T) {
	names := executeOutcomeNames(t)
	for _, want := range []string{"test_wrong", "test_right", "no_tests", "rerun", "recheck", "declined"} {
		if !slices.Contains(names, want) {
			t.Fatalf("outcome names %q lack %q: the shipped declarations were not read", names, want)
		}
	}
	for _, dir := range []string{filepath.Join("core", "graph"), "worker", "harvest"} {
		t.Run(dir, func(t *testing.T) {
			for _, finding := range outcomeLiterals(t, dir, names) {
				t.Error(finding + ": an outcome name spelt in Go")
			}
		})
	}
}
