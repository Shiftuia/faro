package harvest_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// withExact sets the request's exactly matched protected paths. The field is set by name so the rest of the suite
// runs before the harvest has it.
func withExact(t *testing.T, req *harvest.Request, paths []contract.RelPath) {
	t.Helper()
	field := reflect.ValueOf(req).Elem().FieldByName("ProtectedExact")
	if !field.IsValid() || field.Type() != reflect.TypeOf(paths) {
		t.Fatal("harvest.Request has no ProtectedExact []contract.RelPath")
	}
	field.Set(reflect.ValueOf(paths))
}

// An exactly protected path, the tests an earlier run wrote, is refused as a whole path: an edit, a deletion or a
// rename away from it; the same name elsewhere in the tree, or a nested path's last element at the root, is ordinary
// work, unlike a contract entry without a slash.
func TestHarvestRefusesAnExactProtectedPathOnly(t *testing.T) {
	tests := map[string]string{"pkg/foo_test.go": "package pkg\n", "bar_test.go": "package main\n"}
	exact := []contract.RelPath{"bar_test.go", "pkg/foo_test.go"}
	for _, tc := range []struct {
		name, path string
		edit       func(t *testing.T, ws string)
	}{
		{"an edit", "pkg/foo_test.go", func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"pkg/foo_test.go": "package pkg // weakened\n"})
		}},
		{"a deletion", "bar_test.go", func(t *testing.T, ws string) {
			must(t, os.Remove(filepath.Join(ws, "bar_test.go")))
		}},
		{"a rename away", "pkg/foo_test.go", func(t *testing.T, ws string) {
			must(t, os.Rename(filepath.Join(ws, "pkg", "foo_test.go"), filepath.Join(ws, "pkg", "moved_test.go")))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tests)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			tc.edit(t, f.ws)
			req := f.request(t)
			withExact(t, &req, exact)
			out, err := harvest.Harvest(livewait.Context(t), req)
			r := refused(t, f, out, err, contract.FailureClassPermissionViolation, "protected")
			if r.Path != tc.path {
				t.Errorf("refusal names %q, want %q", r.Path, tc.path)
			}
		})
	}

	t.Run("namesakes elsewhere", func(t *testing.T) {
		f := newFixture(t, tests)
		writeFiles(t, f.ws, map[string]string{"sub/bar_test.go": "package sub\n", "foo_test.go": "package main\n",
			"pkg/x/bar_test.go": "package x\n", "src/main.go": "package main // allowed\n"})
		req := f.request(t)
		withExact(t, &req, exact)
		out, err := harvest.Harvest(livewait.Context(t), req)
		if err != nil || out == nil {
			t.Fatalf("harvest of namesakes of exactly protected paths = %+v, %v; want them recorded", out, err)
		}
		tree := treeOf(t, f.clone, string(out.Commit))
		for _, name := range []string{"sub/bar_test.go", "foo_test.go", "pkg/x/bar_test.go"} {
			if _, ok := tree[name]; !ok {
				t.Errorf("the commit lacks %s", name)
			}
		}
	})
}
