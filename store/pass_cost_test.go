package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"modernc.org/sqlite"
)

// The capacity pass runs BrokerWork once a second and BrokerRun once a second per open run, for as long as the
// daemon lives, while the outbox keeps every command it ever ran. Their cost is counted as the database pages a
// call reads (page-cache hits plus misses on one connection), which is deterministic for one database and one
// plan, unlike wall time: it must not grow with the ended runs' history (task 16927).
func TestCapacityQueriesReadPagesIndependentOfHistory(t *testing.T) {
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
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	const ts = "'2026-01-01T00:00:00.000000000Z'"
	id := func(n string) string { return "'" + strings.Repeat(n, 36) + "'" }
	exec := func(q string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %.60s: %v", q, err)
		}
	}
	exec("INSERT INTO ref_event_kinds VALUES ('task.submitted', 'fixture', 1)")
	exec("INSERT INTO ref_stage_kinds VALUES ('execute', 'fixture', 1)")
	exec("INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (" + id("e") + ", " + ts + ", 'task.submitted', 'system', 'faro', '{}')")
	exec("INSERT INTO work_types VALUES (" + strings.Repeat("'a'||", 63) + "'a', 'wt', 1, '{}', " + id("e") + ")")
	exec("INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at) VALUES (" +
		id("t") + ", 1, 'human', 'o', 'k', " + strings.Repeat("'b'||", 63) + "'b', '{}', 'title', " + strings.Repeat("'a'||", 63) + "'a', 'p2', 'S', 'running', " + ts + ", 1, " + ts + ", " + ts + ")")
	// One open run whose claimed start_job awaits its reservation.
	exec("INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, started_at, broker_pending) VALUES (" +
		id("r") + ", " + id("t") + ", 'open', 'execute', 1, 'running', 1, " + ts + ", " + ts + ", 1)")
	exec("INSERT INTO outbox (id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, attempts, created_at) VALUES (" +
		id("o") + ", 'start_job', " + id("t") + ", " + id("r") + ", " + id("e") + ", '{}', 'dispatched', 1, " + ts + ")")

	counters := func(reset bool) int {
		t.Helper()
		total := 0
		if err := conn.Raw(func(driverConn any) error {
			for _, op := range []sqlite.DBStatusOp{sqlite.DBStatusCacheHit, sqlite.DBStatusCacheMiss} {
				n, _, err := driverConn.(sqlite.DBStatus).Status(op, reset)
				if err != nil {
					return err
				}
				total += n
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return total
	}
	pages := func(call func()) int {
		t.Helper()
		counters(true)
		call()
		return counters(false)
	}
	q := New(conn)
	work := func() {
		ids, err := q.BrokerWork(ctx)
		if err != nil || len(ids) != 1 || ids[0] != strings.Repeat("r", 36) {
			t.Fatalf("BrokerWork = %v, %v, want only the open run", ids, err)
		}
	}
	run := func() {
		if _, err := q.BrokerRun(ctx, strings.Repeat("r", 36)); err != nil {
			t.Fatal(err)
		}
	}
	work()
	run()
	workEmpty, runEmpty := pages(work), pages(run)

	const history = 400
	exec(fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, ended_at, stop_cause)
SELECT printf('%%036d', i), %s, 's' || i, 'execute', 1, 'stopped', i + 1, %s, %s, 'cancel' FROM n`, history, id("t"), ts, ts))
	exec(fmt.Sprintf(`INSERT INTO outbox (id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, attempts, created_at, done_at)
SELECT 'h' || substr(id, 2), 'start_job', task_id, id, %s, %s, 'done', 1, created_at, created_at FROM stage_runs WHERE stage <> 'open'`,
		id("e"), "'"+`{"job":"`+strings.Repeat("b", 3000)+`"}'`))
	work()
	run()
	workLong, runLong := pages(work), pages(run)

	const slack = 16 // the deeper b-trees of the same lookups
	for name, p := range map[string][2]int{"BrokerWork": {workEmpty, workLong}, "BrokerRun": {runEmpty, runLong}} {
		t.Logf("%s: %d pages over an empty history, %d over %d ended runs", name, p[0], p[1], history)
		if p[1] > p[0]+slack {
			t.Errorf("%s reads %d pages over %d ended runs, %d over none: its cost grows with the history", name, p[1], history, p[0])
		}
	}
}
