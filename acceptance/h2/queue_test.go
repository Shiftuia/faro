package h2_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract/decode"
)

const scheduleGC = `{"kind":"gc","trigger":"schedule"}`

// INV-8
func TestH2_AC_2_ExactCostUSDStorage(t *testing.T) {
	db := database(t)
	taskID := taskRow(t, db)
	run := runRow(t, db, 3, taskID, "failed", at)
	t.Run("TaskTotals without invocations", func(t *testing.T) {
		const runningS int64 = 120
		execSQL(t, db, "UPDATE stage_runs SET running_s = ? WHERE id = ?", runningS, run)
		q, _ := namedSQL(t, "read_api", "TaskTotals")
		row := oneRow(t, readRows(t, db, q, sql.Named("task_id", taskID)))
		equal(t, "task running seconds", row["running_s"], runningS)
		equal(t, "cost without invocations", row["cost_usd"], nil)
	})

	costs := []any{"0", "0.000000001", "9007199254740993", "1e400", nil}
	for i, cost := range costs {
		invocationRow(t, db, run, i+1, cost)
	}
	rows := readRows(t, db, "SELECT cost_usd, typeof(cost_usd) AS storage FROM invocations ORDER BY n")
	equal(t, "cost values", column(t, rows, "cost_usd"), costs)
	equal(t, "SQLite cost types", column(t, rows, "storage"), []any{"text", "text", "text", "text", "null"})
	expectConstraint(t, db, checkConstraint, insertInvocation, run, 6, at, "-0.01", hash, hash, uuid(1))

	for _, probe := range []struct {
		name string
		args []any
	}{
		{"TaskTotals", []any{sql.Named("task_id", taskID)}},
		{"InsightCost", []any{sql.Named("from_ts", at), sql.Named("to_ts", at)}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			q, _ := namedSQL(t, "read_api", probe.name)
			rows := readRows(t, db, q, probe.args...)
			got := map[any]int{}
			for _, cost := range column(t, rows, "cost_usd") {
				got[cost]++
			}
			for _, cost := range costs[:4] {
				equal(t, "raw occurrences of "+cost.(string), got[cost], 1)
			}
		})
	}
}

func TestH2_AC_4_PendingOnlyDispatchAndStartupRequeue(t *testing.T) {
	db := database(t)
	id := taskRow(t, db)
	busyRun := runRow(t, db, 3, id, "starting", nil)
	serialRun := runRow(t, db, 4, id, "running", nil)
	freshRun := runRow(t, db, 5, id, "starting", nil)
	waitingRun := runRow(t, db, 6, id, "waiting", nil)

	live := commandRow(t, db, 10, "start_job", "dispatched", busyRun, 1, nil, "{}")
	commandRow(t, db, 11, "start_job", "dispatched", serialRun, 2, nil, "{}")
	liveNotification := commandRow(t, db, 12, "send_notification", "dispatched", nil, 3, nil, "{}")
	commandRow(t, db, 13, "send_notification", "dispatched", nil, 1, nil, "{}")
	commandRow(t, db, 14, "send_notification", "dispatched", nil, 1, nil, "{}")
	commandRow(t, db, 15, "start_job", "pending", serialRun, 0, nil, "{}")
	stop := commandRow(t, db, 16, "stop_job", "pending", busyRun, 0, nil, "{}")
	start := commandRow(t, db, 17, "start_job", "pending", freshRun, 0, nil, "{}")
	notify := commandRow(t, db, 18, "send_notification", "pending", nil, 0, nil, "{}")
	closed := commandRow(t, db, 21, "send_notification", "pending", nil, 2, nil, "{}")
	execSQL(t, db, "UPDATE outbox SET state = 'done', done_at = ? WHERE id = ?", at, closed)
	for _, command := range []string{stop, start, notify, uuid(15)} {
		execSQL(t, db, "UPDATE outbox SET created_at = ? WHERE id = ?", nextNS, command)
	}
	q, _ := namedSQL(t, "queue", "DispatchableCommands")
	equal(t, "dispatch page", column(t, readRows(t, db, q, sql.Named("now", nextNS), sql.Named("max_rows", 3)), "id"), []any{stop, start, notify})

	q, _ = namedSQL(t, "read_api", "HealthCounts")
	counts := oneRow(t, readRows(t, db, q, sql.Named("now", nextNS), sql.Named("day_ago", at)))
	equal(t, "pending due count", counts["outbox_due"], int64(4))
	equal(t, "oldest pending due", counts["outbox_oldest_due_at"], nextNS)

	q, _ = namedSQL(t, "queue", "ClaimCommandAttempt")
	claim := func(id string, attempts int) int64 {
		return execSQL(t, db, q, sql.Named("id", id), sql.Named("seen_attempts", attempts), sql.Named("now", nextNS))
	}
	equal(t, "live notification reclaim", claim(liveNotification, 3), int64(0))
	// These rows model a selection made before a stop committed or the run changed state.
	blocked := commandRow(t, db, 19, "start_job", "pending", busyRun, 0, nil, "{}")
	waiting := commandRow(t, db, 20, "start_job", "pending", waitingRun, 0, nil, "{}")
	equal(t, "start with a stop", claim(blocked, 0), int64(0))
	equal(t, "start on a waiting run", claim(waiting, 0), int64(0))
	equal(t, "fresh start claim", claim(start, 0), int64(1))
	equal(t, "live start reclaim with matching attempt", claim(start, 1), int64(0))

	requeue, _ := namedSQL(t, "queue", "RequeueDispatchedCommands")
	execSQL(t, db, requeue)
	rows := readRows(t, db, "SELECT state, attempts FROM outbox WHERE id IN (?, ?, ?, ?) ORDER BY seq", live, liveNotification, notify, closed)
	equal(t, "requeued and untouched states", column(t, rows, "state"), []any{"pending", "pending", "pending", "done"})
	equal(t, "attempts retained", column(t, rows, "attempts"), []any{int64(1), int64(3), int64(0), int64(2)})
	equal(t, "remaining live commands", oneRow(t, readRows(t, db, "SELECT count(*) AS n FROM outbox WHERE state = 'dispatched'"))["n"], int64(0))
}

func TestH2_AC_5_MaintenanceCadenceAndDeferredCommands(t *testing.T) {
	t.Run("cadence anchor", func(t *testing.T) {
		desc, _ := field(schema(t, "config"), "properties", "maintenance", "description").(string)
		if !strings.Contains(desc, "command.finished") || !strings.Contains(desc, "ts") {
			t.Errorf("maintenance cadence must name command.finished.ts: %q", desc)
		}
	})
	t.Run("not_before on the wire", func(t *testing.T) {
		desc, _ := field(schema(t, "command"), "properties", "not_before", "description").(string)
		if strings.Contains(desc, "run_maintenance only") {
			t.Errorf("not_before documentation excludes send_notification: %q", desc)
		}
		record := readJSON[map[string]any](t, instance(t, "command.run-maintenance-gc"))
		for _, kind := range []string{"run_maintenance", "send_notification"} {
			if kind == "send_notification" {
				record["kind"] = kind
				record["payload"] = map[string]any{"notification_id": uuid(31), "adapter": "discord", "target": "alerts",
					"template": "alert", "about_event_id": uuid(1)}
			}
			if _, err := decode.DecodeWithLimit("faro/command.v1", jsonBytes(t, record), 0); err != nil {
				t.Errorf("%s with not_before: %v", kind, err)
			}
		}
	})
	t.Run("partial uniqueness and query", func(t *testing.T) {
		db := database(t)
		eventRow(t, db, 1, "config.applied", at, "{}")
		schedule := commandRow(t, db, 3, "run_maintenance", "pending", nil, 0, nextNS, scheduleGC)
		backup := commandRow(t, db, 4, "run_maintenance", "dispatched", nil, 1, nextNS, `{"kind":"backup","trigger":"schedule"}`)
		commandRow(t, db, 5, "run_maintenance", "pending", nil, 0, nil, `{"kind":"gc","trigger":"operator"}`)
		commandRow(t, db, 6, "run_maintenance", "pending", nil, 0, nil, `{"kind":"backup","trigger":"pre_migration"}`)
		expectConstraint(t, db, uniqueConstraint, insertCommand, uuid(7), "run_maintenance", nil, uuid(1), scheduleGC, "dispatched", 1, at, nextNS)
		q, _ := namedSQL(t, "queue", "OpenMaintenance")
		equal(t, "only scheduled commands", column(t, readRows(t, db, q), "id"), []any{schedule, backup})
		execSQL(t, db, "UPDATE outbox SET state = 'done', done_at = ? WHERE id = ?", nextNS, schedule)
		commandRow(t, db, 8, "run_maintenance", "pending", nil, 0, nextNS, scheduleGC)
		commandRow(t, db, 9, "send_notification", "pending", nil, 0, nextNS, "{}")
		expectConstraint(t, db, checkConstraint, insertCommand, uuid(10), "start_job", nil, uuid(1), "{}", "pending", 0, at, nextNS)
	})
}

func TestH2_AC_6_OpenLeasesAndPartialIndex(t *testing.T) {
	db := database(t)
	task := taskRow(t, db)
	runRow(t, db, 3, task, "starting", nil) // no recorded lease
	states := []string{"", "queued", "granted", "draining", "unknown", "released", "expired", "cancelled", "timed_out", "rejected", "revoked"}
	var open []any
	for i, state := range states {
		runState, endedAt := "starting", any(nil)
		if state == "draining" {
			runState, endedAt = "failed", at
		}
		run := runRow(t, db, 10+i, task, runState, endedAt)
		execSQL(t, db, "UPDATE stage_runs SET hostres_lease_id = ?, hostres_lease_seq = 1 WHERE id = ?", uuid(40+i), run)
		if state != "" {
			view := jsonBytes(t, map[string]string{"state": state})
			execSQL(t, db, "UPDATE stage_runs SET lease_json = ?, lease_gen = 0, lease_rev = 1 WHERE id = ?", string(view), run)
		}
		if i < 4 {
			open = append(open, run)
		}
	}
	q, _ := namedSQL(t, "queue", "OpenLeases")
	equal(t, "leases to poll", column(t, readRows(t, db, q), "id"), open)
	var usesIndex bool
	for _, detail := range column(t, readRows(t, db, "EXPLAIN QUERY PLAN "+q), "detail") {
		usesIndex = usesIndex || strings.Contains(detail.(string), "stage_runs_open_lease")
	}
	if !usesIndex {
		t.Error("OpenLeases query plan does not use stage_runs_open_lease")
	}
}

func TestH2_AC_7_FencedHostresCursorAndDurableRescan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "faro.db")
	db := openDB(t, path)
	execSQL(t, db, migration(t))
	const host = "acceptance-host"
	oldInstance, restoredInstance := uuid(40), uuid(41)
	if hasNamedSQL(t, "queue", "InitHostresCursor") {
		init, _ := namedSQL(t, "queue", "InitHostresCursor")
		execSQL(t, db, init, sql.Named("host_id", host), sql.Named("instance_id", oldInstance), sql.Named("seq", 12),
			sql.Named("now", at), sql.Named("updated_at", at))
	} else {
		t.Error("InitHostresCursor is missing; seeding the row to reproduce the advance and reset defects")
		execSQL(t, db, "INSERT INTO hostres_cursor (host_id, instance_id, seq, updated_at) VALUES (?, ?, 12, ?)", host, oldInstance, at)
	}

	advance, mode := namedSQL(t, "queue", "AdvanceHostresCursor")
	equal(t, "AdvanceHostresCursor sqlc mode", mode, ":execrows")
	reset, mode := namedSQL(t, "queue", "ResetHostresHistory")
	equal(t, "ResetHostresHistory sqlc mode", mode, ":execrows")

	advanceTo := func(gen int, instance string, seq int) int64 {
		return execSQL(t, db, advance, sql.Named("host_id", host), sql.Named("instance_id", instance),
			sql.Named("seq", seq), sql.Named("history_gen", gen), sql.Named("now", nextNS), sql.Named("updated_at", nextNS))
	}
	resetFrom := func(gen int) int64 {
		return execSQL(t, db, reset, sql.Named("host_id", host), sql.Named("instance_id", restoredInstance),
			sql.Named("expected_gen", gen), sql.Named("history_gen", gen), sql.Named("now", nextNS), sql.Named("updated_at", nextNS))
	}
	cursor := func() map[string]any {
		return oneRow(t, readRows(t, db, "SELECT instance_id, seq, history_gen, rescan_needed FROM hostres_cursor WHERE host_id = ?", host))
	}
	equal(t, "initial advance", advanceTo(0, oldInstance, 13), int64(1))
	equal(t, "reset", resetFrom(0), int64(1))
	equal(t, "duplicate reset", resetFrom(0), int64(0))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openDB(t, path)
	t.Run("rescan survives close and reopen", func(t *testing.T) {
		mark, _ := namedSQL(t, "queue", "MarkHostresRescanComplete")
		complete := func(gen int) {
			execSQL(t, db, mark, sql.Named("host_id", host), sql.Named("history_gen", gen), sql.Named("expected_gen", gen),
				sql.Named("now", nextNS), sql.Named("updated_at", nextNS))
		}
		equal(t, "cursor after reopen", cursor(), map[string]any{"instance_id": restoredInstance, "seq": int64(0), "history_gen": int64(1), "rescan_needed": int64(1)})
		equal(t, "advance during rescan", advanceTo(1, restoredInstance, 1), int64(0))
		complete(0)
		equal(t, "stale completion leaves rescan due", cursor()["rescan_needed"], int64(1))
		complete(1)
		equal(t, "matching completion clears rescan", cursor()["rescan_needed"], int64(0))
	})
	equal(t, "stale generation advance", advanceTo(0, restoredInstance, 14), int64(0))
	equal(t, "mismatched instance advance", advanceTo(1, oldInstance, 14), int64(0))
	equal(t, "fresh advance", advanceTo(1, restoredInstance, 8), int64(1))
	equal(t, "equal seq advance", advanceTo(1, restoredInstance, 8), int64(0))
	equal(t, "lower seq advance", advanceTo(1, restoredInstance, 7), int64(0))
	row := oneRow(t, readRows(t, db, "SELECT instance_id, seq, history_gen FROM hostres_cursor WHERE host_id = ?", host))
	equal(t, "cursor after blocked advances", row, map[string]any{"instance_id": restoredInstance, "seq": int64(8), "history_gen": int64(1)})
}
