package store

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLCGeneratedBindingsMatchPinnedGenerator(t *testing.T) {
	const version = "v1.31.1"
	sqlc, err := exec.LookPath("sqlc")
	if err != nil {
		t.Fatalf("sqlc %s is required on PATH: %v", version, err)
	}
	out, err := exec.CommandContext(t.Context(), sqlc, "version").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != version {
		t.Fatalf("want sqlc %s, got %q (%v)", version, out, err)
	}

	// Generate from the repo inputs in isolation so a failed check leaves the
	// bindings in the worktree available for diagnosis.
	root := t.TempDir()
	if err := os.CopyFS(filepath.Join(root, "db"), os.DirFS("../db")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sqlc.yaml"), readSQLCFile(t, "../sqlc.yaml"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), sqlc, "generate")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlc generate: %v\n%s", err, out)
	}

	const checkedIn = "internal/sqlcgen"
	regenerated := filepath.Join(root, "store", checkedIn)
	want, err := os.ReadDir(regenerated)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 {
		t.Fatal("sqlc generated no bindings")
	}
	generated := make(map[string]bool, len(want))
	for _, entry := range want {
		name := entry.Name()
		generated[name] = true
		if !bytes.Equal(readSQLCFile(t, filepath.Join(checkedIn, name)), readSQLCFile(t, filepath.Join(regenerated, name))) {
			t.Errorf("%s differs from sqlc %s output; run sqlc generate", name, version)
		}
	}
	have, err := os.ReadDir(checkedIn)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range have {
		name := entry.Name()
		// doc.go is the handwritten package description.
		if name != "doc.go" && !generated[name] {
			t.Errorf("%s is absent from sqlc %s output", name, version)
		}
	}
}

func readSQLCFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
