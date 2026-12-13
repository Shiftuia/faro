package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A release reads the paths a run recorded or, when it ended before it recorded any, the ones its stored
// start_job assigned, from the document's own fields: a stored job that predates today's schema is
// still read, and a run whose release failed for good is offered no more.
func TestEndedRwMainWorkspacesReadsRecordedPathsAndSkipsAFailedRelease(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := OpenWriter(ctx, filepath.Join(dir, "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := Migrate(ctx, db, shippedMigrations(), filepath.Join(dir, "backup")); err != nil {
		t.Fatal(err)
	}
	const ts = "'2026-01-01T00:00:00.000000000Z'"
	id := func(n string) string { return "'" + strings.Repeat(n, 36) + "'" }
	old := func(workspace string) string { // a job document that predates every field today's schema requires
		return `'{"job":{"workspace_kind":"rw-main","paths":{"workspace":"` + workspace + `","temp_root":"/tmp/faro"}}}'`
	}
	run := func(n string, seq int, recorded string, payload, extra string) []string {
		return []string{
			"INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, ended_at, stop_cause" + recorded + ") VALUES (" +
				id(n) + ", " + id("t") + ", 's" + n + "', 'execute', 1, 'stopped', " + string(rune('0'+seq)) + ", " + ts + ", " + ts + ", 'cancel'" + extra + ")",
			"INSERT INTO outbox (id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, created_at) VALUES (" +
				"'" + strings.Repeat("o", 35) + n + "'" + ", 'start_job', " + id("t") + ", " + id(n) + ", " + id("e") + ", " + payload + ", 'pending', " + ts + ")",
		}
	}
	seed := []string{
		"INSERT INTO ref_event_kinds VALUES ('task.submitted', 'fixture', 1)",
		"INSERT INTO ref_stage_kinds VALUES ('execute', 'fixture', 1)",
		"INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("e") + ", " + ts + ", 'task.submitted', 'system', 'faro', '{}')",
		"INSERT INTO work_types VALUES (" + strings.Repeat("'a'||", 63) + "'a', 'wt', 1, '{}', " + id("e") + ")",
		"INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at) VALUES (" +
			id("t") + ", 1, 'human', 'o', 'k', " + strings.Repeat("'b'||", 63) + "'b', '{}', 'title', " + strings.Repeat("'a'||", 63) + "'a', 'p2', 'S', 'running', " + ts + ", 1, " + ts + ", " + ts + ")",
	}
	// 1 started and recorded its paths; 2 ended in Prepare, before it recorded any; 3 failed its release for good.
	for _, rows := range [][]string{
		run("1", 1, ", workspace_path, temp_dir", old("/w/stale"), ", '/w/one', '/tmp/faro/one'"),
		run("2", 2, "", old("/w/two"), ""),
		run("3", 3, ", release_failed", old("/w/three"), ", 'owner unreadable'"),
	} {
		seed = append(seed, rows...)
	}
	for _, q := range seed {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %.60s: %v", q, err)
		}
	}

	got, err := New(db).EndedRwMainWorkspaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d runs offered, want the two whose release has not failed: %+v", len(got), got)
	}
	if got[0].Workspace != "/w/one" || !got[0].TempDir.Valid || got[0].TempDir.String != "/tmp/faro/one" || got[0].TempRoot != "/tmp/faro" {
		t.Errorf("a started run's own recorded paths were not read: %+v", got[0])
	}
	if got[1].Workspace != "/w/two" || got[1].TempDir.Valid {
		t.Errorf("a run that ended before it recorded paths is not released from its start_job's workspace: %+v", got[1])
	}
}
