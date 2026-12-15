// Package shipped builds acceptance fixtures from what the repository ships: the work-type declarations under
// config/work-types and the documents under contracts/examples. A data change is then made once, in the shipped file.
package shipped

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// Root is the module root, found from the test's working directory.
func Root(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's working directory")
		}
		dir = parent
	}
}

// Read returns a shipped file by its path from the module root.
func Read(t testing.TB, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(Root(t), filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Instance decodes the instance of the example contracts/examples/<name>.json.
func Instance[T any](t testing.TB, name string) T {
	t.Helper()
	var doc struct{ Instance T }
	if err := json.Unmarshal(Read(t, "contracts/examples/"+name+".json"), &doc); err != nil {
		t.Fatalf("example %s: %v", name, err)
	}
	return doc.Instance
}

// WorkTypesDir is the absolute path of the shipped work-type declarations.
func WorkTypesDir(t testing.TB) string {
	t.Helper()
	return filepath.Join(Root(t), "config", "work-types")
}

// WorkType is the shipped declaration config/work-types/<name>.json.
func WorkType(t testing.TB, name string) []byte {
	t.Helper()
	return Read(t, "config/work-types/"+name+".json")
}

// Released is the declaration name as version released it, frozen under acceptance/internal/shipped/released: what
// a task pinned to that version keeps running on after a newer version ships (dev.repo v8, whose implementer may not
// change the tests, beside v9, whose implementer may). dev.repo v8's copy declares no protected_edit return: its
// protected test return, the conversion of a test edit into test_wrong, is gone with the general protected handoff
// (task 20166), whose loader refuses a return rule no protected_return edge routes; v8 keeps its test protection and
// its test_return edge, so a protected test edit under it is refused permission_violation. Since task 48775 no released
// dev.repo loads (integrate no longer ends failed), so every copy carries v15's landing (a light integrate, its
// unchecked outcome to the merged_check stage) and is a fixture of the behaviour it pins, no longer a released bundle.
func Released(t testing.TB, name string, version int) []byte {
	t.Helper()
	return Read(t, releasedDir+"/"+name+".v"+strconv.Itoa(version)+".json")
}

// releasedDir holds the released declarations and, under schemas/, the result schemas they name that no shipped
// declaration names any more (the loader refuses a schema no declaration names, so those leave config/work-types).
const releasedDir = "acceptance/internal/shipped/released"

// ResultSchemaFile is the result schema file ("schemas/<file>", as the loader keys it): the shipped one, else the
// copy a released declaration keeps; it fails the test when neither exists.
func ResultSchemaFile(t testing.TB, file string) []byte {
	t.Helper()
	raw, ok := LookupResultSchema(t, file)
	if !ok {
		t.Fatalf("result schema %s is neither shipped nor kept for a released declaration", file)
	}
	return raw
}

// LookupResultSchema is ResultSchemaFile reporting false instead when neither exists.
func LookupResultSchema(t testing.TB, file string) ([]byte, bool) {
	t.Helper()
	for _, path := range []string{filepath.Join(WorkTypesDir(t), filepath.FromSlash(file)),
		filepath.Join(Root(t), filepath.FromSlash(releasedDir), filepath.FromSlash(file))} {
		raw, err := os.ReadFile(path)
		if err == nil {
			return raw, true
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	return nil, false
}

// AllWorkTypesReleased are AllWorkTypes with name's declaration replaced by Released(name, version), for a fixture
// that pins behaviour a newer shipped version changed: the result schemas are those the declarations then name, each
// shipped or, when no shipped declaration names it any more, the released copy.
func AllWorkTypesReleased(t testing.TB, name string, version int) map[string][]byte {
	t.Helper()
	files := AllWorkTypes(t)
	files[name+".json"] = Released(t, name, version)
	named := map[string]bool{}
	for file, raw := range files {
		if strings.Contains(file, "/") {
			continue
		}
		var decl struct {
			Stages []struct {
				Agent *struct {
					ResultSchema string `json:"result_schema"`
				} `json:"agent"`
			} `json:"stages"`
		}
		if err := json.Unmarshal(raw, &decl); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for _, s := range decl.Stages {
			if s.Agent != nil {
				named["schemas/"+strings.TrimPrefix(s.Agent.ResultSchema, "faro/")+".json"] = true
			}
		}
	}
	for file := range files {
		if strings.HasPrefix(file, "schemas/") && !named[file] {
			delete(files, file)
		}
	}
	for file := range named {
		if _, ok := files[file]; !ok {
			files[file] = ResultSchemaFile(t, file)
		}
	}
	return files
}

// DevPreview is the shipped dev.repo-lite turned into a preview naming the one gap "later": a preview for the tests
// of previews, which no longer ship one.
func DevPreview(t testing.TB) []byte {
	t.Helper()
	return Preview(t, "dev.repo-lite")
}

// Preview is the shipped declaration name turned into a preview naming the one gap "later".
func Preview(t testing.TB, name string) []byte {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(WorkType(t, name), &d); err != nil {
		t.Fatal(err)
	}
	d["status"], d["gaps"] = "preview", []any{"later"}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// PreviewWorkTypesDir is a fresh work_types_dir holding research, every other shipped declaration made a preview
// and every shipped result schema: the shipped set with the development types still previews, for a config fixture
// that holds research's bindings alone.
func PreviewWorkTypesDir(t testing.TB) string {
	t.Helper()
	files := AllWorkTypes(t)
	for file := range files {
		if name, ok := strings.CutSuffix(file, ".json"); ok && !strings.Contains(file, "/") && name != "research" {
			files[file] = Preview(t, name)
		}
	}
	dir := t.TempDir()
	WriteWorkTypes(t, dir, files)
	return dir
}

// WorkTypes are the shipped research declaration and the result schemas it names, keyed as the loader takes them:
// "research.json" and "schemas/<file>". Most fixtures need exactly the one type whose bindings they hold;
// AllWorkTypes adds dev.repo-lite.
func WorkTypes(t testing.TB) map[string][]byte {
	t.Helper()
	files := Schemas(t)
	files["research.json"] = WorkType(t, "research")
	return files
}

// AllWorkTypes are every shipped declaration and result schema, keyed as the loader takes them.
func AllWorkTypes(t testing.TB) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(WorkTypesDir(t))
	if err != nil {
		t.Fatal(err)
	}
	files := AllSchemas(t)
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".json"); ok && entry.Type().IsRegular() {
			files[entry.Name()] = WorkType(t, name)
		}
	}
	return files
}

// Remotes hands a worker each configured repo's declared remote, as the daemon does (ADR 0031).
func Remotes(cfg contract.Config) map[contract.Key]prepare.RepoRemote {
	remotes := make(map[contract.Key]prepare.RepoRemote, len(cfg.Repos))
	for _, repo := range cfg.Repos {
		remotes[repo.ID] = prepare.RepoRemote{ClonePath: repo.Path, Remote: repo.Remote}
	}
	return remotes
}
