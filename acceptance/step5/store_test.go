package step5_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/store"
	"github.com/pressly/goose/v3"
)

func TestGooseRoundTrip(t *testing.T) {
	db := connect(t, filepath.Join(t.TempDir(), "migration.db"))
	tables := []string{"events", "outbox", "work_types", "tasks", "stage_runs", "invocations", "gates", "switches", "alerts", "broker_cursor"}
	ledger, err := goose.NewProvider(goose.DialectSQLite3, db, os.DirFS("../../db/migrations"))
	check(t, err)
	sources := ledger.ListSources()
	if len(sources) == 0 {
		t.Fatal("no migrations")
	}
	latest := sources[len(sources)-1].Version
	// assertSchema(1) expects every migration applied and each table once; assertSchema(0) none.
	assertSchema := func(want int) {
		t.Helper()
		v, err := ledger.GetDBVersion(t.Context())
		check(t, err)
		equal(t, v, latest*int64(want))
		for _, name := range tables {
			var count int
			check(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM pragma_table_list
				WHERE schema='main' AND type='table' AND strict=1 AND name=?`, name).Scan(&count))
			if count != want {
				t.Errorf("%s: found %d STRICT tables, want %d", name, count, want)
			}
			if want == 0 {
				check(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name=?", name).Scan(&count))
				equal(t, count, 0)
			}
		}
	}
	check(t, store.MigrateUp(t.Context(), db))
	assertSchema(1)
	writeTx(t, db, func(tx *sql.Tx) { seedStartCommand(t, tx) })
	check(t, store.MigrateUp(t.Context(), db))
	var count int
	check(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox
		WHERE id=? AND kind='start_job' AND task_id=? AND stage_run_id=?`, id(30), id(10), id(20)).Scan(&count))
	equal(t, count, 1)
	check(t, store.MigrateDown(t.Context(), db))
	assertSchema(0)
	check(t, store.MigrateUp(t.Context(), db))
	assertSchema(1)
	check(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM events").Scan(&count))
	equal(t, count, 0)
}

// INV-10
func TestReadTxSnapshot(t *testing.T) {
	reader, writer := database(t)
	ctx := livewait.Context(t)
	seedWorkType(t, writer)
	task(t, writer, 11, "queued", nil)
	visit := func(tx *sql.Tx, want int) {
		t.Helper()
		rows, err := store.New(tx).QueuedTasks(t.Context())
		check(t, err)
		equal(t, len(rows), want)
	}
	stop := errors.New("stop after second read")
	err := store.ReadTx(ctx, reader, func(tx *sql.Tx) error {
		visit(tx, 1)
		writeTx(t, writer, func(w *sql.Tx) { task(t, w, 12, "queued", nil) })
		visit(tx, 1)
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("callback error = %v, want %v", err, stop)
	}
	check(t, store.ReadTx(ctx, reader, func(tx *sql.Tx) error {
		visit(tx, 2)
		return nil
	}))
}

func TestOpenGateDeadlines(t *testing.T) {
	reader, writer := database(t)
	seedWorkType(t, writer)
	for n := 10; n < 14; n++ {
		task(t, writer, n, "blocked", nil)
	}
	// Opening order opposes both gate ID order and deadline order.
	first := gate(t, writer, 90, 10, "failure", "open", after)
	second := gate(t, writer, 20, 11, "decision", "open", half)
	gate(t, writer, 30, 12, "decision", "open", nil)
	gate(t, writer, 40, 13, "failure", "cancelled", half)
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		rows, err := store.New(tx).OpenGateDeadlines(t.Context())
		if err != nil {
			return err
		}
		if len(rows) != 2 {
			t.Fatalf("got %d dated open gates, want 2", len(rows))
		}
		for i, v := range []struct {
			gate, owner    int
			kind, deadline string
			seq            int64
		}{
			{90, 10, "failure", after, first}, {20, 11, "decision", half, second},
		} {
			r := rows[i]
			equal(t, string(r.ID), id(v.gate))
			equal(t, string(r.TaskID), id(v.owner))
			equal(t, string(r.Kind), v.kind)
			equal(t, int64(r.OpenedSeq), v.seq)
			equal(t, string(r.DefaultOption), "cancel")
			equal(t, r.Deadline, sql.NullString{String: v.deadline, Valid: true})
		}
		return nil
	}))
}

func TestNextDeadlineAfterElapsedRetry(t *testing.T) {
	reader, writer := database(t)
	seedWorkType(t, writer)
	for i := 10; i <= 12; i++ {
		task(t, writer, i, "running", nil)
	}
	run(t, writer, 20, 10, "running", "spare", nil)
	run(t, writer, 19, 11, "failed", "spare", at)
	run(t, writer, 21, 11, "waiting", nil, nil)
	const retry = "2026-11-26T00:01:00.000000000Z"
	const later = "2026-11-26T00:30:00.000000000Z"
	exec(t, writer, "UPDATE stage_runs SET retry_after=? WHERE id=?", retry, id(21))
	gate(t, writer, 30, 12, "failure", "open", later)
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		q := store.New(tx)
		for _, p := range []struct{ now, want string }{
			{"2026-11-26T00:00:59.999999999Z", retry}, {"2026-11-26T00:01:00Z", later},
			{"2026-11-26T00:01:01Z", later}, {"2026-11-26T00:30:00Z", ""},
		} {
			next, err := q.NextDeadline(t.Context(), p.now)
			check(t, err)
			equal(t, next, sql.NullString{String: p.want, Valid: p.want != ""})
		}
		var kept string
		check(t, tx.QueryRowContext(t.Context(), "SELECT retry_after FROM stage_runs WHERE id=?", id(21)).Scan(&kept))
		equal(t, kept, retry)
		return nil
	}))
}

func seedStartCommand(t *testing.T, tx *sql.Tx) {
	t.Helper()
	seedWorkType(t, tx)
	task(t, tx, 10, "running", nil)
	run(t, tx, 20, 10, "starting", "spare", nil)
	exec(t, tx, `INSERT INTO outbox(id,kind,task_id,stage_run_id,caused_by_event,payload_json,state,created_at)
		VALUES(?,'start_job',?,?,?,'{}','pending',?)`, id(30), id(10), id(20), id(1), at)
}

func selectStart(t *testing.T, reader, writer *sql.DB) (string, int64) {
	t.Helper()
	writeTx(t, writer, func(tx *sql.Tx) { seedStartCommand(t, tx) })
	var selected string
	var seen int64
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		rows, err := store.New(tx).DispatchableCommands(t.Context(), wireHalf, 1)
		check(t, err)
		if len(rows) != 1 || rows[0].ID != id(30) {
			t.Fatalf("initial selection = %+v", rows)
		}
		selected, seen = rows[0].ID, int64(rows[0].Attempts)
		return nil
	}))
	return selected, seen
}

// INV-17
func TestStaleDispatchSelection(t *testing.T) {
	t.Run("run left starting", func(t *testing.T) {
		reader, writer := database(t)
		selected, seen := selectStart(t, reader, writer)
		writeTx(t, writer, func(tx *sql.Tx) {
			exec(t, tx, "UPDATE stage_runs SET state='stopping', stop_cause='cancel' WHERE id=?", id(20))
		})
		writeTx(t, writer, func(tx *sql.Tx) {
			n, err := store.New(tx).ClaimCommandAttempt(t.Context(), selected, seen, wireHalf)
			check(t, err)
			equal(t, int64(n), int64(0))
		})
		assertCommand(t, reader, selected, "pending", seen, sql.NullString{})
	})
	t.Run("stop command inserted", func(t *testing.T) {
		reader, writer := database(t)
		selected, seen := selectStart(t, reader, writer)
		writeTx(t, writer, func(tx *sql.Tx) {
			exec(t, tx, `INSERT INTO outbox(id,kind,task_id,stage_run_id,caused_by_event,payload_json,state,created_at)
			VALUES(?,'stop_job',?,?,?,'{}','pending',?)`, id(31), id(10), id(20), id(1), at)
		})
		writeTx(t, writer, func(tx *sql.Tx) {
			q := store.New(tx)
			n, err := q.ClaimCommandAttempt(t.Context(), selected, seen, wireHalf)
			check(t, err)
			equal(t, int64(n), int64(0))
			n, err = q.ClaimCommandAttempt(t.Context(), id(31), 0, wireHalf)
			check(t, err)
			equal(t, int64(n), int64(1))
		})
		assertCommand(t, reader, selected, "pending", seen, sql.NullString{})
		assertCommand(t, reader, id(31), "dispatched", 1, sql.NullString{String: half, Valid: true})
	})
}

func TestClaimAfterClockRollback(t *testing.T) {
	reader, writer := database(t)
	const due = "2026-11-26T00:00:00.000000001Z"
	const early = "2026-11-26T00:00:00Z"
	seedWorkType(t, writer)
	command(t, writer, 30, due)
	var selected string
	var attempts int64
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		rows, err := store.New(tx).DispatchableCommands(t.Context(), due, 1)
		check(t, err)
		if len(rows) != 1 || rows[0].ID != id(30) {
			t.Fatalf("selection at not_before = %+v, want command %s", rows, id(30))
		}
		selected, attempts = rows[0].ID, rows[0].Attempts
		return nil
	}))
	writeTx(t, writer, func(tx *sql.Tx) {
		n, err := store.New(tx).ClaimCommandAttempt(t.Context(), selected, attempts, early)
		check(t, err)
		if n != 0 {
			t.Fatalf("claim one nanosecond before not_before affected %d rows, want 0", n)
		}
	})
	assertCommand(t, reader, selected, "pending", attempts, sql.NullString{})
	writeTx(t, writer, func(tx *sql.Tx) {
		n, err := store.New(tx).ClaimCommandAttempt(t.Context(), selected, attempts, due)
		check(t, err)
		equal(t, n, int64(1))
	})
	assertCommand(t, reader, selected, "dispatched", attempts+1, sql.NullString{String: due, Valid: true})
}

func assertCommand(t *testing.T, db *sql.DB, commandID, wantState string, wantAttempts int64, wantTS sql.NullString) {
	t.Helper()
	var state string
	var attempts int64
	var ts sql.NullString
	check(t, db.QueryRowContext(t.Context(), "SELECT state, attempts, dispatched_at FROM outbox WHERE id=?", commandID).Scan(&state, &attempts, &ts))
	if state != wantState || attempts != wantAttempts || ts != wantTS {
		t.Errorf("command %s: got (%s, %d, %v), want (%s, %d, %v)", commandID, state, attempts, ts, wantState, wantAttempts, wantTS)
	}
}
