package h2_test

import (
	"database/sql"
	"testing"
)

// INV-7
func TestH2_AC_1_CanonicalTimestamps(t *testing.T) {
	t.Run("every timestamp column", checkTimestampDDL)
	t.Run("whole-second wire to core to SQLite", checkCoreTimestamps)
	t.Run("SQLite query boundaries", checkTimestampQueries)
}

func gateRow(t *testing.T, db *sql.DB, taskID string) {
	t.Helper()
	event := eventRow(t, db, 80, "gate.opened", at, "{}")
	execSQL(t, db, `INSERT INTO gates (id, task_id, kind, state, question, options_json, default_option,
		allowed_actors_json, context_json, opened_event_id, opened_at, closed_at)
		VALUES (?, ?, 'decision', 'cancelled', 'Continue?', '[]', 'cancel', '["maintainer"]', '{}', ?, ?, ?)`, uuid(81), taskID, event, at, at)
}

func checkTimestampDDL(t *testing.T) {
	db := database(t)
	task := taskRow(t, db)
	execSQL(t, db, "UPDATE tasks SET state = 'cancelled', outcome_code = 'cancelled', outcome_json = '{}', closed_at = ?", at)
	run := runRow(t, db, 3, task, "failed", at)
	invocationRow(t, db, run, 1, nil)
	gateRow(t, db, task)
	switchRow(t, db, 5, nextNS, nil)
	cmd := commandRow(t, db, 6, "run_maintenance", "pending", nil, 0, nextNS, scheduleGC)
	execSQL(t, db, "UPDATE outbox SET state = 'done', done_at = ? WHERE id = ?", at, cmd)
	execSQL(t, db, "INSERT INTO broker_cursor (host_id, instance_id, seq, updated_at) VALUES ('test', ?, 0, ?)", uuid(7), at)
	for _, table := range []struct {
		name    string
		columns []string
	}{
		{"events", []string{"ts"}},
		{"outbox", []string{"created_at", "not_before", "dispatched_at", "done_at"}},
		{"tasks", []string{"enqueued_at", "created_at", "updated_at", "closed_at"}},
		{"stage_runs", []string{"created_at", "started_at", "ended_at", "retry_after"}},
		{"invocations", []string{"started_at", "ended_at"}},
		{"gates", []string{"deadline", "opened_at", "closed_at"}},
		{"switches", []string{"created_at", "expires_at", "superseded_at"}},
		{"broker_cursor", []string{"updated_at"}},
	} {
		for _, name := range table.columns {
			t.Run(table.name+"."+name, func(t *testing.T) {
				update := "UPDATE " + table.name + " SET " + name + " = ?"
				execSQL(t, db, update, nextNS)
				for _, invalid := range []string{
					wholeSecond, "2026-11-26T10:00:00.5Z", "2026-11-26T10:00:00+00:00",
					"2026-11-26T10:00:00.000000000X", "2026-11-26 10:00:00.000000000Z", "2026-11-26T10:00:00,000000000Z",
				} {
					expectConstraint(t, db, checkConstraint, update, invalid)
				}
				execSQL(t, db, update, at)
			})
		}
	}
}

func checkTimestampQueries(t *testing.T) {
	// Try the old wire spellings on the exact columns each query compares. A
	// working migration keeps the canonical fixture. On HEAD the old writes
	// succeed and the named query observes the mixed-precision rows.
	const shortHalf = "2026-11-26T10:00:00.5Z"

	t.Run("SwitchRows", func(t *testing.T) {
		db := database(t)
		older := switchRow(t, db, 3, nil, halfSecond)
		expectConstraint(t, db, checkConstraint, "UPDATE switches SET superseded_at = ? WHERE id = ?", shortHalf, older)
		newer := switchRow(t, db, 4, nil, afterHalf)
		q, _ := namedSQL(t, "queue", "SwitchRows")
		rows := readRows(t, db, q, sql.Named("since", canonical(t, "2026-11-26T10:00:00.50Z")))
		equal(t, "strict pause history cutoff", column(t, rows, "id"), []any{newer})
	})
	t.Run("NextDeadline", func(t *testing.T) {
		// The current instant and three future deadlines on different owners.
		db := database(t)
		id := taskRow(t, db)
		switchRow(t, db, 3, nextNS, nil)
		run := runRow(t, db, 4, id, "waiting", nil)
		execSQL(t, db, "UPDATE stage_runs SET retry_after = ? WHERE id = ?", afterHalf, run)
		command := commandRow(t, db, 5, "run_maintenance", "pending", nil, 0, halfSecond, scheduleGC)
		expectConstraint(t, db, checkConstraint, "UPDATE outbox SET not_before = ? WHERE id = ?", shortHalf, command)
		gateRow(t, db, id)
		execSQL(t, db, "UPDATE gates SET state = 'open', closed_at = NULL, deadline = ?", at)
		q, _ := namedSQL(t, "queue", "NextDeadline")
		for _, p := range []struct{ now, want string }{
			{wholeSecond, nextNS}, {nextNS, halfSecond}, {"2026-11-26T10:00:00.5Z", afterHalf},
		} {
			row := oneRow(t, readRows(t, db, q, sql.Named("now", canonical(t, p.now))))
			equal(t, "next deadline after "+p.now, row["next_at"], p.want)
		}
	})
	t.Run("DispatchableCommands", func(t *testing.T) {
		db := database(t)
		eventRow(t, db, 1, "config.applied", at, "{}")
		commandRow(t, db, 3, "run_maintenance", "pending", nil, 0, afterHalf, `{"kind":"backup","trigger":"schedule"}`)
		due := commandRow(t, db, 4, "run_maintenance", "pending", nil, 0, halfSecond, scheduleGC)
		expectConstraint(t, db, checkConstraint, "UPDATE outbox SET not_before = ? WHERE id = ?", shortHalf, due)
		q, _ := namedSQL(t, "queue", "DispatchableCommands")
		rows := readRows(t, db, q, sql.Named("now", canonical(t, "2026-11-26T10:00:00.50Z")), sql.Named("max_rows", 10))
		equal(t, "inclusive due boundary", column(t, rows, "id"), []any{due})
	})
	t.Run("HealthCounts", func(t *testing.T) {
		db := database(t)
		boundEvent := eventRow(t, db, 1, "broker.event_imported", halfSecond, "{}")
		expectConstraint(t, db, checkConstraint, "UPDATE events SET ts = ? WHERE id = ?", shortHalf, boundEvent)
		eventRow(t, db, 2, "broker.event_imported", afterHalf, "{}")
		commandRow(t, db, 3, "run_maintenance", "pending", nil, 0, afterHalf, `{"kind":"backup","trigger":"schedule"}`)
		due := commandRow(t, db, 4, "run_maintenance", "pending", nil, 0, halfSecond, scheduleGC)
		expectConstraint(t, db, checkConstraint, "UPDATE outbox SET not_before = ? WHERE id = ?", shortHalf, due)
		q, _ := namedSQL(t, "read_api", "HealthCounts")
		bound := canonical(t, "2026-11-26T10:00:00.50Z")
		row := oneRow(t, readRows(t, db, q, sql.Named("now", bound), sql.Named("day_ago", bound)))
		equal(t, "due count at boundary", row["outbox_due"], int64(1))
		equal(t, "minimum due timestamp", row["outbox_oldest_due_at"], halfSecond)
		equal(t, "warning count after boundary", row["broker_warnings_24h"], int64(1))
	})
	t.Run("LastMaintenance", func(t *testing.T) {
		db := database(t)
		const payload = `{"kind":"run_maintenance","ok":true,"result":{"kind":"gc"}}`
		eventRow(t, db, 1, "command.finished", afterHalf, payload)
		older := eventRow(t, db, 2, "command.finished", at, payload)
		expectConstraint(t, db, checkConstraint, "UPDATE events SET ts = ? WHERE id = ?", wholeSecond, older)
		eventRow(t, db, 3, "command.finished", halfSecond, payload)
		q, _ := namedSQL(t, "read_api", "LastMaintenance")
		equal(t, "latest successful GC", oneRow(t, readRows(t, db, q))["at"], afterHalf)
	})

	db := database(t)
	id := taskRow(t, db)
	for i, ts := range []string{at, nextNS, halfSecond, afterHalf} {
		run := runRow(t, db, 10+i, id, "failed", ts)
		execSQL(t, db, "UPDATE stage_runs SET running_s = ? WHERE id = ?", 10+i, run)
		invocationRow(t, db, run, 1, nil)
		execSQL(t, db, "UPDATE invocations SET input_tokens = ? WHERE stage_run_id = ?", 10+i, run)
		event := eventRow(t, db, 20+i, "task.claimed", ts, `{"stage":"execute","waited_s":1,"wait":{"contention_s":1,"retry_backoff_s":0,"paused_s":0}}`)
		execSQL(t, db, "UPDATE events SET task_id = ? WHERE id = ?", id, event)
	}
	for _, p := range []struct {
		query, column string
		whole, half   int64
		legacyWrite   string
		legacyRow     string
	}{
		{"InsightCost", "input_tokens", 10, 12, "UPDATE stage_runs SET ended_at = ? WHERE id = ?", uuid(10)},
		{"InsightRunTimes", "running_s", 10, 12, "UPDATE stage_runs SET ended_at = ? WHERE id = ?", uuid(10)},
		{"InsightWaits", "decisions", 1, 1, "UPDATE events SET ts = ? WHERE id = ?", uuid(20)},
		{"InsightFailureRate", "runs", 1, 1, "UPDATE stage_runs SET ended_at = ? WHERE id = ?", uuid(10)},
	} {
		t.Run(p.query, func(t *testing.T) {
			q, _ := namedSQL(t, "read_api", p.query)
			expectConstraint(t, db, checkConstraint, p.legacyWrite, wholeSecond, p.legacyRow)
			for _, boundary := range []struct {
				from, to string
				want     int64
			}{
				{wholeSecond, wholeSecond, p.whole},
				{"2026-11-26T10:00:00.5Z", "2026-11-26T10:00:00.50Z", p.half},
			} {
				rows := readRows(t, db, q, sql.Named("from_ts", canonical(t, boundary.from)), sql.Named("to_ts", canonical(t, boundary.to)))
				equal(t, "inclusive exact instant at "+boundary.from, column(t, rows, p.column), []any{boundary.want})
			}
			execSQL(t, db, p.legacyWrite, at, p.legacyRow)
		})
	}
}
