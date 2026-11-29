package step6_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

type claimFunc = func(context.Context, string, int64, string) (int64, error)
type sendFunc = func(contract.CommandRecord, int64) error

func (f *fixture) dispatch(t *testing.T, claim claimFunc, send sendFunc) {
	t.Helper()
	must(t, dispatch.Once(t.Context(), f.db, minute, 1, claim, send))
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

func TestSupersededStartReport(t *testing.T) {
	f := setup(t)
	e, cmd := f.start(t)
	write(t, f.db, "UPDATE outbox SET state='dispatched',attempts=1,dispatched_at=? WHERE id=?", minute, cmd)
	must(t, e.Startup(t.Context()))
	n, err := e.ClaimCommandAttempt(t.Context(), cmd, 1, minute)
	must(t, err)
	want(t, n, int64(1))
	r := example[contract.EventRecord](t, "event.stage-run-started")
	taskID, runID, commandID := contract.UUID(id(10)), contract.UUID(id(210)), contract.UUID(cmd)
	r.TaskID = &taskID
	r.StageRunID = &runID
	r.CausationID = &commandID
	hexRun := strings.ReplaceAll(string(runID), "-", "")
	r.Payload["unit"] = "faro-R" + hexRun + ".service"
	r.Payload["run_dir"] = "runs/" + hexRun
	r.Payload["workspace_path"] = string(f.cfg.Server.WorkspaceRoot) + "/" + hexRun
	before, err := store.New(f.peer).GetStageRun(t.Context(), string(runID))
	must(t, err)
	r.Payload["hostres_lease"].(map[string]any)["request_id"] = cmd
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
