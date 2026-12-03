package epoch2_test

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/store"

	_ "modernc.org/sqlite"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t testing.TB, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func scalar[T any](t testing.TB, q interface {
	QueryRow(string, ...any) *sql.Row
}, query string, args ...any) T {
	t.Helper()
	var v T
	must(t, q.QueryRow(query, args...).Scan(&v))
	return v
}

// faroApplicationID is "FARO" as a big-endian uint32: the mark of a database from epoch 2 on.
const faroApplicationID = 0x4641524F

// schemaQuery lists every schema object, so two dumps are equal exactly when the schema is.
const schemaQuery = `SELECT coalesce(group_concat(type || ' ' || name || ' ' || coalesce(sql, ''), char(10)), '')
	FROM (SELECT type, name, sql FROM sqlite_schema ORDER BY name)`

// embedded is the shipped 0001 migration, the base of every test-only migration set.
func embedded(t testing.TB) []byte {
	t.Helper()
	raw, err := fs.ReadFile(db.Migrations(), "0001_init.sql")
	must(t, err)
	return raw
}

// migrations is a test-only migration set: the shipped 0001 followed by extra files, keyed by file name.
func migrations(t testing.TB, extra map[string]string) fs.FS {
	t.Helper()
	set := fstest.MapFS{"0001_init.sql": {Data: embedded(t), Mode: 0o444}}
	for name, body := range extra {
		set[name] = &fstest.MapFile{Data: []byte(body), Mode: 0o444}
	}
	return set
}

const (
	notes     = "CREATE TABLE test_notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL) STRICT;\n"
	more      = "CREATE TABLE test_more (id INTEGER PRIMARY KEY) STRICT;\n"
	breaksAt2 = more + "INSERT INTO test_missing (id) VALUES (1);\n"
)

// dataDir is a database path in a fresh directory and an empty backup directory beside it.
func dataDir(t testing.TB) (path, backups string) {
	t.Helper()
	dir := t.TempDir()
	backups = filepath.Join(dir, "backups")
	must(t, os.Mkdir(backups, 0o700))
	return filepath.Join(dir, "faro.db"), backups
}

// migrate opens path as the writer does and applies set; the handle is closed before it returns, as a stop
// would close it.
func migrate(t testing.TB, path string, set fs.FS, backups string) error {
	t.Helper()
	w, err := store.OpenWriter(t.Context(), path)
	if err != nil {
		return err
	}
	defer func() { must(t, w.Close()) }()
	return store.Migrate(t.Context(), w, set, backups)
}

// inspect opens path read-only without touching it.
func inspect(t testing.TB, path string) *sql.DB {
	t.Helper()
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	h, err := sql.Open("sqlite", u.String())
	must(t, err)
	h.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

// state is what a migration may change: the schema, its fingerprint and the epoch mark.
type state struct {
	schema      string
	version     int64
	application int64
}

func stateOf(t testing.TB, path string) state {
	t.Helper()
	h := inspect(t, path)
	s := state{
		schema:      scalar[string](t, h, schemaQuery),
		version:     scalar[int64](t, h, "PRAGMA user_version"),
		application: scalar[int64](t, h, "PRAGMA application_id"),
	}
	must(t, h.Close())
	return s
}

// backupsIn lists the regular files of the backup directory.
func backupsIn(t testing.TB, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// epochOne writes the recorded epoch-1 database (an empty schema created by the epoch-1 store at 52b0ed0,
// cleanly closed in WAL mode) to a fresh path.
func epochOne(t testing.TB) string {
	t.Helper()
	compressed, err := os.ReadFile(filepath.Join("testdata", "epoch1.db.gz"))
	must(t, err)
	r, err := gzip.NewReader(bytes.NewReader(compressed))
	must(t, err)
	raw, err := io.ReadAll(r)
	must(t, err)
	path, _ := dataDir(t)
	must(t, os.WriteFile(path, raw, 0o600))
	return path
}

// files maps a database and each sidecar that exists to its bytes.
func files(t testing.TB, path string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		raw, err := os.ReadFile(path + suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		must(t, err)
		out[suffix] = string(raw)
	}
	return out
}
