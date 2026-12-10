// Package shipped builds acceptance fixtures from what the repository ships: the work-type declarations under
// config/work-types and the documents under contracts/examples. A data change is then made once, in the shipped file.
package shipped

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
