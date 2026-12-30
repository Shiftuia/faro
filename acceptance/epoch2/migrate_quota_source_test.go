package epoch2_test

import (
	"database/sql"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/store"
)

// migrationsBefore builds the pre-upgrade database from the shipped files.
func migrationsBefore(t *testing.T, firstExcluded string) fs.FS {
	t.Helper()
	entries, err := fs.ReadDir(db.Migrations(), ".")
	must(t, err)
	out := fstest.MapFS{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") || e.Name() >= firstExcluded {
			continue
		}
		raw, err := fs.ReadFile(db.Migrations(), e.Name())
		must(t, err)
		out[e.Name()] = &fstest.MapFile{Data: raw, Mode: 0o444}
	}
	return out
}

// seed0013QuotaRows writes one valid task/run and three quota rows (default, gemini, claude_gpt) in a 0013 database.
func seed0013QuotaRows(t *testing.T, w *sql.DB, runID string) {
	t.Helper()
	ctx := t.Context()
	ts := "2026-12-15T07:00:00.000000000Z"
	sha := strings.Repeat("a", 64)
	evID := "0193a1b2-0000-7000-8000-000000000001"
	taskID := "0193a1b2-0000-7000-8000-000000000002"
	stmts := []struct {
		q    string
		args []any
	}{
		{"INSERT INTO ref_event_kinds(value,origin,added_seq) VALUES('config.applied','test',1)", nil},
		{"INSERT INTO ref_stage_kinds(value,origin,added_seq) VALUES('execute','test',1)", nil},
		{"INSERT INTO ref_failure_classes(value,origin,added_seq) VALUES('limit','test',1)", nil},
		{"INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'config.applied','system','faro','{}')", []any{evID, ts}},
		{"INSERT INTO work_types(sha256,name,version,declaration_json,applied_event_id) VALUES(?,'research',1,'{}',?)", []any{sha, evID}},
		{`INSERT INTO tasks(id,seq,source_kind,source_id,idempotency_key,submit_sha256,spec_json,title,work_type_sha256,priority_class,tier,state,enqueued_at,enqueue_seq,created_at,updated_at)
		  VALUES(?,1,'human','owner','k1',?,'{}','t',?,'p2','S','running',?,1,?,?)`, []any{taskID, sha, sha, ts, ts, ts}},
		{`INSERT INTO stage_runs(id,task_id,stage,kind,attempt,state,created_seq,failure_class,created_at,ended_at) VALUES(?,?,'execute','execute',1,'failed',1,'limit',?,?)`, []any{runID, taskID, ts, ts}},
	}
	for _, s := range stmts {
		_, err := w.ExecContext(ctx, s.q, s.args...)
		must(t, err)
	}
	for _, row := range []struct{ acct, pool, win string }{
		{"codex-a", "default", "five_hour"},
		{"agy-varya", "gemini", "limit"},
		{"agy-varya", "claude_gpt", "limit"},
	} {
		_, err := w.ExecContext(ctx, `INSERT INTO quota_observations(account_id,pool,window_name,status,used_pct,resets_at,observed_at,stage_run_id)
			VALUES(?,?,?,'rejected',NULL,NULL,?,?)`, row.acct, row.pool, row.win, ts, runID)
		must(t, err)
		_, err = w.ExecContext(ctx, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,stage_run_id)
			VALUES(?,?,?,'rejected',NULL,NULL,?,?)`, row.acct, row.pool, row.win, ts, runID)
		must(t, err)
	}
}

// Task 58870 (AC-2): migrating a 0013 database to 0014 adds source ('turn'|'probe') and nullable stage_run_id with
// CHECK ((source='turn') = (stage_run_id IS NOT NULL)), preserves all quota_observations history as source='turn'
// (including claude_gpt), drops renamed pool claude_gpt from current quota_windows, and keeps the observation index.
func TestMigration0014AddsQuotaSourceAndDropsClaudeGPTCurrentWindows(t *testing.T) {
	path, backups := dataDir(t)
	must(t, migrate(t, path, migrationsBefore(t, "0014"), backups))
	runID := "0193a1b2-0000-7000-8000-000000000003"
	w, err := store.OpenWriter(t.Context(), path)
	must(t, err)
	seed0013QuotaRows(t, w, runID)
	must(t, w.Close())

	must(t, migrate(t, path, db.Migrations(), backups))

	w, err = store.OpenWriter(t.Context(), path)
	must(t, err)
	t.Cleanup(func() { _ = w.Close() })

	// History in quota_observations stays verbatim with source='turn'.
	equal(t, scalar[int](t, w, "SELECT count(*) FROM quota_observations"), 3)
	equal(t, scalar[int](t, w, "SELECT count(*) FROM quota_observations WHERE source='turn' AND stage_run_id=?", runID), 3)
	equal(t, scalar[int](t, w, "SELECT count(*) FROM quota_observations WHERE pool='claude_gpt'"), 1)

	// Current quota_windows drops renamed pool claude_gpt and marks the rest source='turn'.
	equal(t, scalar[int](t, w, "SELECT count(*) FROM quota_windows"), 2)
	equal(t, scalar[int](t, w, "SELECT count(*) FROM quota_windows WHERE source='turn' AND stage_run_id=?", runID), 2)
	equal(t, scalar[int](t, w, "SELECT count(*) FROM quota_windows WHERE pool='claude_gpt'"), 0)

	// Index quota_observations_window survives the table rebuild.
	equal(t, scalar[int](t, w, "SELECT count(*) FROM sqlite_master WHERE type='index' AND name='quota_observations_window'"), 1)

	// Probe rows allow NULL stage_run_id and enforce CHECK ((source='turn') = (stage_run_id IS NOT NULL)).
	ts := "2026-12-15T09:44:00.000000000Z"
	_, err = w.ExecContext(t.Context(), `INSERT INTO quota_observations(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
		VALUES('agy-varya','gemini','weekly','allowed',17.3,NULL,?,'probe',NULL)`, ts)
	must(t, err)
	_, err = w.ExecContext(t.Context(), `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
		VALUES('agy-varya','gemini','weekly','allowed',17.3,NULL,?,'probe',NULL)`, ts)
	must(t, err)

	for _, bad := range []struct {
		name   string
		source string
		run    any
	}{
		{"probe with stage_run_id", "probe", runID},
		{"turn with null stage_run_id", "turn", nil},
		{"unknown source", "manual", nil},
	} {
		t.Run(bad.name, func(t *testing.T) {
			if _, err := w.ExecContext(t.Context(), `INSERT INTO quota_observations(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
				VALUES('agy-varya','gemini','5h','allowed',NULL,NULL,?,?,?)`, ts, bad.source, bad.run); err == nil {
				t.Errorf("quota_observations accepted %s", bad.name)
			}
			if _, err := w.ExecContext(t.Context(), `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
				VALUES('agy-varya','gemini','5h','allowed',NULL,NULL,?,?,?)`, ts, bad.source, bad.run); err == nil {
				t.Errorf("quota_windows accepted %s", bad.name)
			}
		})
	}
}

// An old rejected window would keep a retired pool visible and affect routing.
func TestMigrationRetiresOnlyCurrentThirdPartyWindows(t *testing.T) {
	path, backups := dataDir(t)
	must(t, migrate(t, path, migrationsBefore(t, "0025"), backups))
	w, err := store.OpenWriter(t.Context(), path)
	must(t, err)
	for _, table := range []string{"quota_windows", "quota_observations"} {
		for _, pool := range []string{"gemini", "3p"} {
			_, err := w.ExecContext(t.Context(), `INSERT INTO `+table+`
				(account_id,pool,window_name,status,used_pct,observed_at,source)
				VALUES('agy-varya',?,'weekly','rejected',100,'2026-12-15T09:44:00.000000000Z','probe')`, pool)
			must(t, err)
		}
	}
	must(t, w.Close())
	must(t, migrate(t, path, db.Migrations(), backups))
	q := inspect(t, path)
	equal(t, scalar[int](t, q, "SELECT count(*) FROM quota_windows WHERE pool='3p'"), 0)
	equal(t, scalar[int](t, q, "SELECT count(*) FROM quota_windows WHERE pool='gemini' AND status='rejected'"), 1)
	for _, pool := range []string{"gemini", "3p"} {
		equal(t, scalar[int](t, q, "SELECT count(*) FROM quota_observations WHERE pool=? AND status='rejected'", pool), 1)
	}
}
