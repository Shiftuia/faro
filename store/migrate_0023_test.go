package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// Migration 0023 rebuilds gates to allow kind 'action' and carry notes_json, keeping every open and
// resolved gate row, its foreign keys and both indexes intact on a populated database.
func TestMigrate0023KeepsOpenAndResolvedGatesAndAllowsActionNotes(t *testing.T) {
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
	if len(files) < 23 {
		t.Fatalf("%d migrations shipped, want at least 23 including 0023 gates rebuild", len(files))
	}
	older := fstest.MapFS{}
	for _, f := range files[:22] {
		older[f.name] = &fstest.MapFile{Data: f.data}
	}
	if err := Migrate(ctx, db, older, ""); err != nil {
		t.Fatalf("migrate through 0022: %v", err)
	}

	const ts = "'2026-12-25T00:00:00.000000000Z'"
	id := func(c string) string { return "'" + strings.Repeat(c, 36) + "'" }
	sha := func(c string) string { return "'" + strings.Repeat(c, 64) + "'" }
	seed := []string{
		"INSERT INTO ref_event_kinds VALUES ('task.submitted', 'fixture', 1)",
		"INSERT INTO ref_event_kinds VALUES ('gate.opened', 'fixture', 1)",
		"INSERT INTO ref_event_kinds VALUES ('gate.answered', 'fixture', 1)",
		"INSERT INTO ref_stage_kinds VALUES ('execute', 'fixture', 1)",
		"INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("e") + ", " + ts + ", 'task.submitted', 'system', 'faro', '{}')",
		"INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("f") + ", " + ts + ", 'gate.opened', 'system', 'faro', '{}')",
		"INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("g") + ", " + ts + ", 'gate.opened', 'system', 'faro', '{}')",
		"INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("h") + ", " + ts + ", 'gate.answered', 'human', 'owner', '{}')",
		"INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("i") + ", " + ts + ", 'gate.opened', 'system', 'faro', '{}')",
		"INSERT INTO work_types VALUES (" + sha("a") + ", 'wt', 1, '{}', " + id("e") + ")",
		"INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at) VALUES (" +
			id("t") + ", 1, 'human', 'owner', 'k1', " + sha("b") + ", '{}', 'open task', " + sha("a") + ", 'p2', 'S', 'blocked', " + ts + ", 1, " + ts + ", " + ts + ")",
		"INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at) VALUES (" +
			id("u") + ", 2, 'human', 'owner', 'k2', " + sha("c") + ", '{}', 'other task', " + sha("a") + ", 'p2', 'S', 'blocked', " + ts + ", 2, " + ts + ", " + ts + ")",
		"INSERT INTO gates (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, allowed_actors_json, context_json, opened_event_id, opened_at) VALUES (" +
			id("1") + ", " + id("t") + ", NULL, 'decision', 'open', 'Pick one?', '[]', 'cancel', NULL, '[\"owner\"]', '{\"source\":\"agent_blocked\"}', " + id("f") + ", " + ts + ")",
		"INSERT INTO gates (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, allowed_actors_json, context_json, opened_event_id, opened_at, answer_option, answer_actor_kind, answer_actor_id, answer_reason, answer_event_id, closed_at) VALUES (" +
			id("2") + ", " + id("u") + ", NULL, 'failure', 'resolved', 'Failed.', '[]', 'cancel', NULL, '[\"owner\"]', '{\"source\":\"retry_ladder\"}', " + id("g") + ", " + ts + ", 'cancel', 'human', 'owner', 'stop', " + id("h") + ", " + ts + ")",
	}
	for _, q := range seed {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %.60s: %v", q, err)
		}
	}

	if err := Migrate(ctx, db, shippedMigrations(), filepath.Join(dir, "backup")); err != nil {
		t.Fatalf("upgrade through 0023: %v", err)
	}

	var openNotes, resolvedOpt, resolvedNotes string
	if err := db.QueryRowContext(ctx, "SELECT notes_json FROM gates WHERE id = "+id("1")).Scan(&openNotes); err != nil || openNotes != "[]" {
		t.Fatalf("open gate notes_json = %q (%v), want []", openNotes, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT answer_option, notes_json FROM gates WHERE id = "+id("2")).Scan(&resolvedOpt, &resolvedNotes); err != nil || resolvedOpt != "cancel" || resolvedNotes != "[]" {
		t.Fatalf("resolved gate = (%q, %q, %v), want (cancel, [])", resolvedOpt, resolvedNotes, err)
	}

	// Unique open-gate index still blocks a second open gate for task t.
	if _, err := db.ExecContext(ctx, "INSERT INTO gates (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, allowed_actors_json, context_json, opened_event_id, opened_at, notes_json) VALUES ("+
		id("3")+", "+id("t")+", NULL, 'action', 'open', 'Dup?', '[]', 'cancel', NULL, '[\"owner\"]', '{\"source\":\"human_stage\"}', "+id("i")+", "+ts+", '[]')"); err == nil {
		t.Error("second open gate on same task succeeded: gates_one_open index missing")
	}

	// Inserting an action gate with notes succeeds on task u (whose old gate is resolved).
	if _, err := db.ExecContext(ctx, "INSERT INTO gates (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, allowed_actors_json, context_json, opened_event_id, opened_at, notes_json) VALUES ("+
		id("4")+", "+id("u")+", NULL, 'action', 'open', 'Do it.', '[]', 'cancel', NULL, '[\"owner\"]', '{\"source\":\"human_stage\"}', "+id("i")+", "+ts+", '[{\"actor\":{\"kind\":\"human\",\"id\":\"owner\"},\"reason\":\"note\",\"at\":\"2026-12-25T00:00:00.000000000Z\",\"event_id\":\""+strings.Repeat("h", 36)+"\"}]')"); err != nil {
		t.Fatalf("insert action gate with notes failed: %v", err)
	}

	var fkViolations int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&fkViolations); err != nil || fkViolations != 0 {
		t.Fatalf("foreign key check = %d (%v), want 0", fkViolations, err)
	}
}
