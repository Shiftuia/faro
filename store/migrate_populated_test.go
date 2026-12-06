package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// A database of the previous release, holding runs that other rows name, upgrades to this build's schema
// with every row and reference intact, and keeps enforcing foreign keys afterwards.
func TestMigrateKeepsRowsAndReferencesOfAPopulatedDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := OpenWriter(ctx, filepath.Join(dir, "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	files, err := migrationFiles(shippedMigrations())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 4 {
		t.Fatalf("%d migrations shipped, want the 0004 rebuild this test upgrades over", len(files))
	}
	older := fstest.MapFS{}
	for _, f := range files[:3] {
		older[f.name] = &fstest.MapFile{Data: f.data}
	}
	if err := Migrate(ctx, db, older, ""); err != nil {
		t.Fatalf("migrate to the previous release: %v", err)
	}

	const ts = "'2026-01-01T00:00:00.000000000Z'"
	id := func(n string) string { return "'" + strings.Repeat(n, 36) + "'" }
	seed := []string{
		"INSERT INTO ref_event_kinds VALUES ('task.submitted', 'fixture', 1)",
		"INSERT INTO ref_stage_kinds VALUES ('execute', 'fixture', 1)",
		"INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("e") + ", " + ts + ", 'task.submitted', 'system', 'faro', '{}')",
		"INSERT INTO work_types VALUES (" + strings.Repeat("'a'||", 63) + "'a', 'wt', 1, '{}', " + id("e") + ")",
		"INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at) VALUES (" +
			id("t") + ", 1, 'human', 'o', 'k', " + strings.Repeat("'b'||", 63) + "'b', '{}', 'title', " + strings.Repeat("'a'||", 63) + "'a', 'p2', 'S', 'running', " + ts + ", 1, " + ts + ", " + ts + ")",
		"INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at) VALUES (" + id("1") + ", " + id("t") + ", 's', 'execute', 1, 'running', 1, " + ts + ")",
		"INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, resumed_from, created_at) VALUES (" + id("2") + ", " + id("t") + ", 's', 'execute', 2, 'waiting', 2, " + id("1") + ", " + ts + ")",
		"INSERT INTO outbox (id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, created_at) VALUES (" + id("o") + ", 'start_job', " + id("t") + ", " + id("1") + ", " + id("e") + ", '{}', 'pending', " + ts + ")",
	}
	for _, q := range seed {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %.60s: %v", q, err)
		}
	}

	if err := Migrate(ctx, db, shippedMigrations(), filepath.Join(dir, "backup")); err != nil {
		t.Fatalf("upgrade the populated database: %v", err)
	}

	count := func(q string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	if n := count("SELECT count(*) FROM stage_runs"); n != 2 {
		t.Errorf("%d runs after the upgrade, want 2", n)
	}
	if n := count("SELECT count(*) FROM stage_runs WHERE id = " + id("2") + " AND resumed_from = " + id("1")); n != 1 {
		t.Error("the run's resumed_from reference was lost")
	}
	if n := count("SELECT count(*) FROM outbox WHERE stage_run_id = " + id("1")); n != 1 {
		t.Error("the outbox row lost its run")
	}
	if n := count("SELECT count(*) FROM pragma_foreign_key_check"); n != 0 {
		t.Errorf("%d foreign key violations after the upgrade", n)
	}
	// Later writes on every pooled connection are still held to their references.
	if _, err := db.ExecContext(ctx, "DELETE FROM stage_runs WHERE id = "+id("1")); err == nil {
		t.Error("a run another row names was deleted: foreign keys are no longer enforced")
	}
}
