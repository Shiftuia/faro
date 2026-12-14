package engine

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/notify"
)

// A quota probe is hidden from every task list, so the digest must not count
// its cancelled end or its cost, nor call an old open one stuck: a quiet day
// stays "faro: тихо" however many probes ran.
func TestDigestIgnoresQuotaProbes(t *testing.T) {
	db := historyDB(t, storedDeclaration(t, func(_, _ map[string]any) {}))
	for _, q := range []string{
		`INSERT INTO ref_event_kinds(value, origin, added_seq) VALUES ('stage_run.created', 'fixture', 1)`,
		`INSERT INTO ref_outcome_codes(value, origin, added_seq) VALUES ('cancelled', 'fixture', 1)`,
		`INSERT INTO ref_stage_kinds(value, origin, added_seq) VALUES ('execute', 'fixture', 1)`,
		`INSERT INTO events(id, ts, kind, task_id, actor_kind, actor_id, payload_json)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000011', '2026-12-12T20:00:00.000000000Z', 'stage_run.created', '` + historyTask + `', 'system', 'engine', '{}')`,
		`INSERT INTO stage_runs(id, task_id, stage, kind, attempt, created_seq, state, created_at, ended_at)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000021', '` + historyTask + `', 'implement', 'execute', 1,
 (SELECT seq FROM events WHERE id = '0193a1b2-c3d4-7e5f-8a9b-000000000011'), 'stopped', '2026-12-12T20:00:00.000000000Z', '2026-12-12T20:01:00.000000000Z')`,
		`INSERT INTO invocations(stage_run_id, n, kind, started_at, ended_at, terminal_event, input_tokens, output_tokens,
 cache_read_tokens, cache_write_tokens, cost_usd, usage_partial, stdout_sha256, stdout_bytes, stderr_sha256, stderr_bytes, event_id)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000021', 1, 'initial', '2026-12-12T20:00:00.000000000Z', '2026-12-12T20:01:00.000000000Z', 1,
 0, 0, 0, 0, '3.00', 0, '` + `0000000000000000000000000000000000000000000000000000000000000000', 0,
 '0000000000000000000000000000000000000000000000000000000000000000', 0, '0193a1b2-c3d4-7e5f-8a9b-000000000011')`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	slot := time.Date(2026, 12, 13, 7, 0, 0, 0, time.UTC)
	e := engineOver(t, db, &slot)
	text := func() string {
		var d notify.Digest
		err := e.commit(t.Context(), func(w *writer) (err error) {
			d, err = w.digestFacts(t.Context(), slot, 96)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return notify.RenderDigest(d)
	}
	set := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), q, historyTask); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	set(`UPDATE tasks SET state = 'cancelled', outcome_code = 'cancelled', outcome_json = '{}', closed_at = '2026-12-12T20:01:00.000000000Z' WHERE id = ?`)
	if got := text(); got == "faro: тихо" {
		t.Fatalf("control: an ordinary cancelled task with a cost left the day quiet")
	}
	set(`INSERT INTO task_labels(task_id, label) VALUES (?, 'faro:probe:codex-a')`)
	if got := text(); got != "faro: тихо" {
		t.Errorf("a cancelled probe with a cost: %q, want a quiet day", got)
	}

	set(`UPDATE tasks SET state = 'queued', outcome_code = NULL, outcome_json = NULL, closed_at = NULL, enqueued_at = '2026-12-01T00:00:00.000000000Z' WHERE id = ?`)
	if got := text(); got != "faro: тихо" {
		t.Errorf("an old open probe: %q, want a quiet day", got)
	}
}
