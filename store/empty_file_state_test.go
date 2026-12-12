package store

import (
	"context"
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// emptyFileStateDir is every file of dir with its bytes and mode.
func emptyFileStateDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = info.Mode().String() + "\x00" + string(data)
	}
	return out
}

// INV-23: a file without schema objects is empty only while it carries neither a fingerprint nor
// the epoch mark. One unmarked but stamped, marked but never stamped, or marked by another
// application is refused untouched, both where serve opens it and by a direct migration.
func TestAnEmptyFileWithAnyMigrationStateIsRefusedUntouched(t *testing.T) {
	ctx := context.Background()
	for name, pragma := range map[string]string{
		"foreign fingerprint":        "PRAGMA user_version=42",
		"marked without fingerprint": "PRAGMA application_id=" + strconv.FormatUint(uint64(applicationID), 10),
		"foreign application":        "PRAGMA application_id=7",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "faro.db")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if _, err := db.ExecContext(ctx, pragma); err != nil {
				t.Fatal(err)
			}
			before := emptyFileStateDir(t, dir)

			if err := MigrateUp(ctx, db); err == nil {
				t.Error("MigrateUp accepted the file")
			}
			if writer, err := OpenWriter(ctx, path); err == nil {
				_ = writer.Close()
				t.Error("OpenWriter accepted the file")
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if after := emptyFileStateDir(t, dir); !maps.Equal(before, after) {
				t.Error("the refused file or its sidecars changed")
			}
		})
	}
}
