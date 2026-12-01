package step6_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

// INV-9
func TestOneTransactionPerDecision(t *testing.T) {
	f := setup(t)
	f.task(t, f.db, 10, "queued", "execute", "p2", nil, f.decl.Ref)
	var seen []string
	now := instant(minute)
	e := engine.New(f.db, f.cfg, commitSHA(), func() time.Time { return now }, func() {
		now = now.Add(time.Second)
		// Independent WAL reader sees the last committed turn, including its outbox.
		seen = append(seen, scalar[string](t, f.peer, `SELECT t.state||'/'||coalesce(r.state,'-')||'/'||(SELECT count(*) FROM outbox WHERE kind='start_job')
   FROM tasks t LEFT JOIN stage_runs r ON r.task_id=t.id WHERE t.id=?`, id(10)))
	})
	must(t, e.Schedule(t.Context()))
	if !slices.Equal(seen, []string{"queued/-/0", "running/waiting/0", "running/starting/1"}) {
		t.Fatalf("commits visible at evaluation: %v", seen)
	}
	want(t, scalar[string](t, f.peer, "SELECT ts FROM events WHERE kind='task.claimed' AND task_id=?", id(10)), minute)
	want(t, scalar[string](t, f.peer, "SELECT ts FROM events WHERE kind='stage_run.admitted' AND task_id=?", id(10)), "2026-11-26T00:01:01.000000000Z")
}

// INV-9
func TestOutboxFailureRollsBackAdmission(t *testing.T) {
	f := setup(t)
	f.waiting(t, f.db, 10, "execute", "p2")
	n := total(t, f, "events")
	write(t, f.db, `CREATE TRIGGER fail_job BEFORE INSERT ON outbox WHEN new.kind='start_job' BEGIN SELECT raise(ABORT,'injected failure'); END`)
	e := f.engine(minute, nil)
	if err := e.Schedule(t.Context()); err == nil {
		t.Fatal("expected injected outbox failure")
	}
	want(t, total(t, f, "events"), n)
	want(t, total(t, f, "outbox"), 0)
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", id(210)), "waiting")
	write(t, f.db, "DROP TRIGGER fail_job")
	must(t, e.Schedule(t.Context()))
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox o JOIN events e ON e.id=o.caused_by_event JOIN stage_runs r ON r.id=o.stage_run_id
 WHERE o.kind='start_job' AND e.kind='stage_run.admitted' AND r.state='starting'`), 1)
}

func TestUnknownInput(t *testing.T) {
	f := setup(t)
	e := f.engine(epoch, nil)
	n := total(t, f, "events")
	record := example[contract.EventRecord](t, "event.unknown-kind.invalid")
	must(t, e.Submit(t.Context(), record))
	want(t, total(t, f, "events"), n+1)
	want(t, total(t, f, "outbox"), 0)
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events WHERE kind='event.rejected' AND json_extract(payload_json,'$.rejected_kind')='integration.landed'
 AND json_extract(payload_json,'$.reason_code')='schema_invalid'`), 1)
}

func TestWaitingDeliveryCancel(t *testing.T) {
	f := setup(t)
	f.waiting(t, f.db, 10, "vault", "p2")
	e := f.engine(minute, nil)
	request(t, f.handler(e), "/v1/tasks/"+id(10)+"/cancel", token, cancelBody("cancel-delivery"), 200, "")
	want(t, scalar[string](t, f.peer, `SELECT t.state||'/'||s.state||'/'||s.stop_cause FROM tasks t JOIN stage_runs s ON s.task_id=t.id WHERE s.id=? AND s.ended_at IS NOT NULL`, id(210)), "cancelled/stopped/cancel")
	must(t, e.Schedule(t.Context()))
	want(t, total(t, f, "outbox"), 0)
}

func checkGateDefault(t *testing.T, f *fixture) {
	t.Helper()
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM gates g JOIN tasks t ON g.task_id=t.id JOIN events a ON a.id=g.answer_event_id
  WHERE g.id=? AND t.state='cancelled' AND g.state='resolved' AND g.answer_option='cancel' AND g.answer_actor_kind='system'
  AND a.kind='gate.answered' AND a.actor_kind='system' AND json_extract(a.payload_json,'$.gate_id')=g.id AND json_extract(a.payload_json,'$.option')='cancel'`, id(330)), 1)
}

func TestOverdueGateOnRestart(t *testing.T) {
	f := setup(t)
	f.failureGate(t, 30)
	e := f.engine("2026-11-26T00:45:00Z", nil)
	must(t, e.Startup(t.Context()))
	must(t, e.Schedule(t.Context()))
	checkGateDefault(t, f)
	must(t, e.Schedule(t.Context()))
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='gate.answered'"), 1)
}

func TestElapsedRetrySleepsUntilGate(t *testing.T) {
	f := setup(t)
	f.waiting(t, f.db, 10, "retry", "p2")
	f.waiting(t, f.db, 20, "execute", "p1")
	f.failureGate(t, 30)
	// Admit the holder while the retry is still in backoff.
	must(t, f.engine(epoch, nil).Schedule(t.Context()))
	want(t, scalar[string](t, f.peer, "SELECT account_id FROM stage_runs WHERE id=? AND state='starting'", id(220)), "primary-account")
	next, err := store.New(f.peer).NextDeadline(t.Context(), minute)
	must(t, err)
	want(t, next, sql.NullString{String: gateTime, Valid: true})
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		now := func() time.Time { return instant(minute).Add(time.Since(start)) }
		var reads atomic.Int32
		e := engine.New(f.db, f.cfg, commitSHA(), now, func() {
			if reads.Add(1) > 12 {
				cancel()
			}
		})
		done := make(chan error, 1)
		go func() { done <- e.Run(ctx) }()
		synctest.Wait()
		n := reads.Load()
		if n < 1 || n > 12 {
			t.Fatalf("idle evaluations at 00:01: %d", n)
		}
		time.Sleep(29*time.Minute - time.Nanosecond)
		synctest.Wait()
		want(t, reads.Load(), n)
		want(t, scalar[string](t, f.peer, "SELECT state FROM gates WHERE id=?", id(330)), "open")
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		checkGateDefault(t, f)
		if reads.Load() > 12 {
			t.Fatal("engine repeatedly evaluated an elapsed deadline")
		}
		want(t, scalar[string](t, f.peer, "SELECT retry_after FROM stage_runs WHERE id=? AND state='waiting'", id(210)), minute)
		cancel()
		err := <-done
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestCommitWakesIdleRun(t *testing.T) {
	f := setup(t)
	// Keep Run asleep on a known future deadline; submit to the same engine.
	f.failureGate(t, 30)
	want(t, total(t, f, "outbox"), 0)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		now := func() time.Time { return instant(minute).Add(time.Since(start)) }
		var reads atomic.Int32
		e := engine.New(f.db, f.cfg, commitSHA(), now, func() {
			if reads.Add(1) > 12 {
				cancel()
			}
		})
		done := make(chan error, 1)
		go func() { done <- e.Run(ctx) }()
		synctest.Wait()
		if reads.Load() == 0 || ctx.Err() != nil {
			t.Fatal("Run did not reach its idle wait")
		}
		reply := request(t, f.handler(e), "/v1/tasks", token, intake(t, "wake"), 201, "")
		synctest.Wait()
		want(t, time.Since(start), time.Duration(0))
		want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox WHERE kind='start_job' AND task_id=? AND state='pending'`, reply["task_id"]), 1)
		want(t, scalar[string](t, f.peer, "SELECT state FROM gates WHERE id=?", id(330)), "open")
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestStartupRejectsDisabledPinnedAccount(t *testing.T) {
	f := setup(t)
	f.waiting(t, f.db, 10, "retry", "p2")
	spare := f.cfg.Routing.Accounts[0]
	spare.ID = "spare"
	spare.TokenFile = "/accounts/spare.token"
	f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, spare)
	f.cfg.Routing.Accounts[0].Enabled = false
	err := f.engine(minute, nil).Startup(t.Context())
	if err == nil || !strings.Contains(err.Error(), id(210)) {
		t.Fatalf("expected startup conflict naming waiting retry %s, got %v", id(210), err)
	}
	f.cfg.Routing.Accounts[0].Enabled = true
	must(t, f.engine(minute, nil).Startup(t.Context()))
}

func TestHTTPCancelRollsBack(t *testing.T) {
	f := setup(t)
	e, cmd := f.start(t)
	h := f.handler(e)
	path := "/v1/tasks/" + id(10) + "/cancel"
	body := cancelBody("retry-after-rollback")
	events, outbox := total(t, f, "events"), total(t, f, "outbox")
	write(t, f.db, `CREATE TRIGGER fail_stop BEFORE INSERT ON outbox WHEN NEW.kind='stop_job'
		BEGIN SELECT raise(ABORT,'injected stop failure'); END`)
	commits := countWriteCommits(t, f.db)
	request(t, h, path, token, body, 500, "internal")
	want(t, commits.Load(), int32(0))
	want(t, total(t, f, "events"), events)
	want(t, total(t, f, "outbox"), outbox)
	want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd), "pending")
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM stage_runs r JOIN tasks t ON t.id=r.task_id
		WHERE r.id=? AND r.state='starting' AND r.stop_cause IS NULL AND t.state='running' AND t.pending_intent IS NULL`, id(210)), 1)
	write(t, f.db, "DROP TRIGGER fail_stop")
	reply := request(t, h, path, token, body, 200, "")
	want(t, commits.Load(), int32(1))
	want(t, reply["replayed"], any(false))
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND caused_by_event=?", reply["event_id"]), 1)
}
