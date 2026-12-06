package backlog_test

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
)

// releasedBefore is the shipped migration set before the backlog: every file
// sorting before 0004.
func releasedBefore(t *testing.T) fs.FS {
	t.Helper()
	set := fstest.MapFS{}
	entries, err := fs.ReadDir(db.Migrations(), ".")
	must(t, err)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") && e.Name() < "0004" {
			raw, err := fs.ReadFile(db.Migrations(), e.Name())
			must(t, err)
			set[e.Name()] = &fstest.MapFile{Data: raw, Mode: 0o444}
		}
	}
	if len(set) != 3 {
		t.Fatalf("found %d migrations before 0004, want the three released ones", len(set))
	}
	return set
}

// dump is every row of table as text, columns limited to cols, in rowid order.
func dump(t *testing.T, q *sql.DB, table string, cols []string) []string {
	t.Helper()
	rows, err := q.QueryContext(t.Context(), "SELECT "+strings.Join(cols, ",")+" FROM "+table+" ORDER BY rowid")
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		values := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		must(t, rows.Scan(ptrs...))
		out = append(out, encoded(t, values))
	}
	must(t, rows.Err())
	return out
}

func columns(t *testing.T, q *sql.DB, table string) []string {
	t.Helper()
	rows, err := q.QueryContext(t.Context(), "SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		must(t, rows.Scan(&name))
		out = append(out, name)
	}
	must(t, rows.Err())
	return out
}

// TestForwardMigrationKeepsEveryRow pins AC-1's migration: a database made by
// the released migrations, holding tasks in every released state with their
// runs, gates and events, upgrades through store.Migrate with foreign keys on
// as the daemon opens it; every row of every table keeps every released
// column's value, foreign keys and integrity hold, no task is archived or
// labelled, and the tasks table now takes the backlog state while still
// refusing an unknown one.
func TestForwardMigrationKeepsEveryRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "faro.db")
	backups := filepath.Join(t.TempDir(), "backups")
	old := pool(t, path, "")
	write(t, old, "PRAGMA journal_mode=WAL")
	must(t, store.Migrate(t.Context(), old, releasedBefore(t), ""))
	shipped.SeedVocabulary(t, old)
	f := &fixture{db: old, peer: old, cfg: example[contract.Config](t, "config.example"), types: map[contract.Key]worktype.Declaration{}}
	f.apply(t, 1, shipped.WorkTypes(t))
	for i, state := range []string{"queued", "running", "blocked", "done", "cancelled"} {
		f.seed(t, old, row{n: 10 + i, state: state, title: "Released " + state})
	}
	tables := []string{"events", "tasks", "stage_runs", "gates", "work_types"}
	before := map[string][]string{}
	cols := map[string][]string{}
	for _, table := range tables {
		cols[table] = columns(t, old, table)
		before[table] = dump(t, old, table, cols[table])
	}
	want(t, len(before["tasks"]), 5)
	must(t, old.Close())

	upgraded, err := store.OpenWriter(t.Context(), path)
	must(t, err)
	t.Cleanup(func() { _ = upgraded.Close() })
	must(t, store.Migrate(t.Context(), upgraded, db.Migrations(), backups))
	for _, table := range tables {
		after := dump(t, upgraded, table, cols[table])
		if !slices.Equal(after, before[table]) {
			t.Errorf("%s changed in the migration:\n before %q\n after  %q", table, before[table], after)
		}
	}
	want(t, scalar[string](t, upgraded, "PRAGMA integrity_check"), "ok")
	if n := scalar[int](t, upgraded, "SELECT count(*) FROM pragma_foreign_key_check"); n != 0 {
		t.Fatalf("%d foreign key violations after the migration", n)
	}
	want(t, scalar[int](t, upgraded, "SELECT count(*) FROM tasks WHERE archived_at IS NOT NULL"), 0)
	want(t, scalar[int](t, upgraded, "SELECT count(*) FROM task_labels"), 0)
	write(t, upgraded, "UPDATE tasks SET state='backlog' WHERE state='queued'")
	if _, err := upgraded.ExecContext(t.Context(), "UPDATE tasks SET state='bogus' WHERE state='backlog'"); err == nil {
		t.Fatal("the migrated tasks table accepts an unknown state")
	}
}
