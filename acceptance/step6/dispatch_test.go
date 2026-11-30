package step6_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

type claimFunc = func(context.Context, string, int64, string) (int64, error)
type sendFunc = func(contract.CommandRecord, int64) error

func (f *fixture) dispatch(t *testing.T, claim claimFunc, send sendFunc) {
	t.Helper()
	must(t, dispatch.Once(t.Context(), f.db, minute, 1, claim, func(c contract.CommandRecord, attempt int64) error {
		wire := encoded(t, c)
		_, err := decode.Decode("faro/command.v1", []byte(wire))
		must(t, err)
		stored := scalar[string](t, f.peer, `SELECT json_object('schema','faro.command.v1','id',id,'seq',seq,
			'kind',kind,'created_at',created_at,'not_before',not_before,'task_id',task_id,'stage_run_id',stage_run_id,
			'caused_by_event',caused_by_event,'payload',json(payload_json)) FROM outbox WHERE id=? AND state='dispatched' AND attempts=?`, c.ID, attempt)
		var got, expected object
		must(t, json.Unmarshal([]byte(wire), &got))
		must(t, json.Unmarshal([]byte(stored), &expected))
		want(t, encoded(t, got), encoded(t, expected))
		return send(c, attempt)
	}))
}

func (f *fixture) start(t *testing.T) (*engine.Engine, string) {
	t.Helper()
	f.waiting(t, f.db, 10, "execute", "p2")
	e := f.engine(minute, nil)
	must(t, e.Schedule(t.Context()))
	return e, scalar[string](t, f.peer, "SELECT id FROM outbox WHERE kind='start_job' AND stage_run_id=?", id(210))
}

func (f *fixture) maint(t *testing.T, n int, state string, attempts int) {
	t.Helper()
	write(t, f.db, `INSERT INTO outbox(id,kind,state,attempts,caused_by_event,payload_json,created_at,dispatched_at)
 VALUES(?,'run_maintenance',?,?,?,'{"kind":"gc","trigger":"schedule"}',?,CASE WHEN ?='dispatched' THEN ? END)`, id(n), state, attempts, id(1), epoch, state, epoch)
}

// INV-17
func TestStartupRequeueAndPendingDispatch(t *testing.T) {
	f := setup(t)
	_, cmd := f.start(t)
	write(t, f.db, "UPDATE outbox SET state='dispatched',attempts=3,dispatched_at=? WHERE id=?", epoch, cmd)
	f.maint(t, 80, "pending", 0)
	e := f.engine(minute, nil)
	must(t, e.Startup(t.Context()))
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||attempts FROM outbox WHERE id=?", cmd), "pending/3")
	calls := 0
	for _, v := range []struct {
		id string
		n  int64
	}{{cmd, 4}, {id(80), 1}} {
		f.dispatch(t, e.ClaimCommandAttempt, func(c contract.CommandRecord, n int64) error {
			calls++
			want(t, string(c.ID), v.id)
			want(t, n, v.n)
			want(t, scalar[int64](t, f.peer, "SELECT attempts FROM outbox WHERE id=? AND state='dispatched'", c.ID), n)
			return nil
		})
	}
	want(t, calls, 2)
	f.dispatch(t, e.ClaimCommandAttempt, func(c contract.CommandRecord, _ int64) error {
		t.Fatalf("live command dispatched again: %s", c.ID)
		return nil
	})
	n, err := e.ClaimCommandAttempt(t.Context(), cmd, 4, minute)
	must(t, err)
	want(t, n, int64(0))
}

// INV-17
func TestCancelAfterDispatchSelection(t *testing.T) {
	for _, mode := range []string{"pending", "crash-requeued"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			e, cmd := f.start(t)
			prior := int64(0)
			if mode == "crash-requeued" {
				prior = 1
				write(t, f.db, "UPDATE outbox SET state='dispatched',attempts=1,dispatched_at=? WHERE id=?", minute, cmd)
				must(t, e.Startup(t.Context()))
			}
			called := false
			f.dispatch(t, func(ctx context.Context, key string, seen int64, now string) (int64, error) {
				want(t, key, cmd)
				want(t, seen, prior)
				called = true
				request(t, f.handler(e), "/v1/tasks/"+id(10)+"/cancel", token, cancelBody("between-select-and-claim"), 200, "")
				count, err := e.ClaimCommandAttempt(ctx, key, seen, now)
				must(t, err)
				want(t, count, int64(0))
				return count, nil
			}, func(contract.CommandRecord, int64) error { t.Fatal("IO after cancel won the claim race"); return nil })
			want(t, called, true)
			want(t, scalar[int64](t, f.peer, "SELECT attempts FROM outbox WHERE id=?", cmd), prior)
			stops := 0
			f.dispatch(t, e.ClaimCommandAttempt, func(c contract.CommandRecord, _ int64) error {
				want(t, string(c.Kind), "stop_job")
				stops++
				return nil
			})
			want(t, stops, 1)
		})
	}
}

// INV-18
func TestSupersededStartReport(t *testing.T) {
	f := setup(t)
	e, cmd := f.start(t)
	write(t, f.db, "UPDATE outbox SET state='dispatched',attempts=1,dispatched_at=? WHERE id=?", minute, cmd)
	must(t, e.Startup(t.Context()))
	n, err := e.ClaimCommandAttempt(t.Context(), cmd, 1, minute)
	must(t, err)
	want(t, n, int64(1))
	runID := contract.UUID(id(210))
	r := startedReport(t, f, contract.UUID(id(10)), runID, contract.UUID(cmd))
	before, err := store.New(f.peer).GetStageRun(t.Context(), string(runID))
	must(t, err)
	must(t, e.Submit(t.Context(), r))
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events WHERE kind='event.rejected' AND json_extract(payload_json,'$.reason_code')='stale_attempt' AND json_extract(payload_json,'$.rejected_kind')='stage_run.started'`), 1)
	after, err := store.New(f.peer).GetStageRun(t.Context(), string(runID))
	must(t, err)
	want(t, after, before)
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||attempts FROM outbox WHERE id=?", cmd), "dispatched/2")
	// The same report from the current attempt is actionable.
	current := 2
	r.CausationAttempt = &current
	must(t, e.Submit(t.Context(), r))
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", id(210)), "running")
}

func startedReport(t *testing.T, f *fixture, taskID, runID, commandID contract.UUID) contract.EventRecord {
	t.Helper()
	r := example[contract.EventRecord](t, "event.stage-run-started")
	r.Ts = minute
	r.TaskID = &taskID
	r.StageRunID = &runID
	r.CausationID = &commandID
	hexRun := strings.ReplaceAll(string(runID), "-", "")
	r.Payload["unit"] = "faro-R" + hexRun + ".service"
	r.Payload["run_dir"] = "runs/" + hexRun
	r.Payload["workspace_path"] = string(f.cfg.Server.WorkspaceRoot) + "/" + hexRun
	ref := scalar[sql.NullString](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", runID)
	if ref.Valid {
		r.Payload["broker_ref"] = json.RawMessage(ref.String)
	}

	return r
}

func gcReport(t *testing.T, n int) contract.EventRecord {
	t.Helper()
	r := example[contract.EventRecord](t, "event.command-finished-gc")
	cid := contract.UUID(id(n))
	r.CausationID = &cid
	r.Payload["command_id"] = cid
	r.Ts = minute
	return r
}

func TestFailedMaintenanceAndDuplicateReport(t *testing.T) {
	f := setup(t)
	f.maint(t, 80, "dispatched", 1)
	e := f.engine(minute, nil)
	r := gcReport(t, 80)
	r.Payload["ok"], r.Payload["result"] = false, nil
	r.Payload["error"] = object{"code": "unavailable", "retryable": true, "detail": "backup disk offline"}
	must(t, e.Submit(t.Context(), r))
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox o JOIN events e ON e.id=o.result_event_id
		JOIN outbox next ON next.caused_by_event=e.id WHERE o.id=? AND o.state='failed' AND e.kind='command.finished'
		AND e.causation_id=o.id AND e.causation_attempt=o.attempts AND json_extract(e.payload_json,'$.ok')=0
		AND next.kind=o.kind AND next.state='pending' AND json_extract(next.payload_json,'$.kind')='gc'
		AND json_extract(next.payload_json,'$.trigger')='schedule' AND next.not_before=?`, id(80), "2026-11-26T01:01:00.000000000Z"), 1)
	events, commands := total(t, f, "events"), total(t, f, "outbox")
	// Replay identity is the command/kind/attempt, even in a fresh envelope.
	r.ID = contract.UUID(id(888))
	must(t, f.engine(minute, nil).Submit(t.Context(), r))
	want(t, total(t, f, "events"), events)
	want(t, total(t, f, "outbox"), commands)
}

// INV-18
func TestMismatchedCommandReport(t *testing.T) {
	for _, mismatch := range []string{"command-id", "command-kind", "stage-run"} {
		t.Run(mismatch, func(t *testing.T) {
			f := setup(t)
			e, cmd := f.start(t)
			n, err := e.ClaimCommandAttempt(t.Context(), cmd, 0, minute)
			must(t, err)
			want(t, n, int64(1))
			f.maint(t, 80, "dispatched", 1)
			r := gcReport(t, 80)
			switch mismatch {
			case "command-id":
				r.Payload["command_id"] = cmd
			case "command-kind":
				r.Payload["kind"] = "send_notification"
				r.Payload["result"] = object{"adapter": "discord", "message_ref": nil}
			case "stage-run":
				// The reported run really exists but belongs to a different command.
				f.cfg.Routing.Accounts[0].MaxConcurrent = 2
				f.waiting(t, f.db, 20, "execute", "p2")
				must(t, f.engine(minute, nil).Schedule(t.Context()))
				r = startedReport(t, f, contract.UUID(id(20)), contract.UUID(id(220)), contract.UUID(cmd))
			}
			commands := total(t, f, "outbox")
			// Domain rejection or an error at validation both fence the write.
			err = e.Submit(t.Context(), r)
			if err == nil {
				want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='event.rejected' AND json_extract(payload_json,'$.rejected_kind')=?", r.Kind), 1)
			}
			want(t, total(t, f, "outbox"), commands)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE id IN (?,?) AND state='dispatched' AND attempts=1 AND result_event_id IS NULL", cmd, id(80)), 2)
			want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE state='running' OR started_at IS NOT NULL"), 0)
		})
	}
}
