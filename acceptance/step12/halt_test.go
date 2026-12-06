package step12_test

import (
	"database/sql"
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// switchBody is a POST /v1/switches body; subject is omitted when empty.
func switchBody(key, kind string, value any, subject, reason string) object {
	b := object{"schema": "faro.switch-set.v1", "kind": kind, "value": value, "reason": reason,
		"expires_at": nil, "idempotency_key": key}
	if subject != "" {
		b["subject"] = subject
	}
	return b
}

// haltRig is one research task whose execute run is running on the fake broker, with a clock the
// test moves.
type haltRig struct {
	f              *fixture
	now            time.Time
	b              *brokertest.Fake
	e              *engine.Engine
	task, run, cmd contract.UUID
	session        string
}

func newHaltRig(t *testing.T) *haltRig {
	t.Helper()
	r := &haltRig{f: setupWithDeclarations(t, brokerConfig(t, example[contract.Config](t, "config.example"), "fake"), shipped.WorkTypes(t)),
		now: instant(epoch), b: brokertest.NewFake("held")}
	r.e = r.engine()
	r.task = submit(t, r.writes(), "halt-running")
	must(t, r.e.Schedule(t.Context()))
	r.run, r.cmd, r.session = claimedJob(t, r.f, r.task)
	claimed, err := r.e.ClaimCommandAttempt(t.Context(), string(r.cmd), 0, epoch)
	must(t, err)
	want(t, claimed, int64(1))
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Submit(t.Context(), startedReport(t, r.f, r.task, r.run, r.cmd, r.session)))
	want(t, scalar[string](t, r.f.peer, "SELECT state FROM stage_runs WHERE id=?", r.run), "running")
	return r
}

// engine is a fresh writer on the rig's database, as a restarted daemon builds it.
func (r *haltRig) engine() *engine.Engine {
	return r.f.brokerEngine(func() time.Time { return r.now }, r.b)
}

func (r *haltRig) writes() http.Handler { return r.f.writes(r.e) }

func (r *haltRig) setPause(t *testing.T, key string, value int) {
	t.Helper()
	post(t, r.writes(), "/v1/switches", switchBody(key, "pause", value, "", "owner emergency stop "+key), http.StatusOK)
	must(t, r.e.Schedule(t.Context()))
}

// stopCommand is the run's one stop_job and its payload's cause and grace.
func (r *haltRig) stopCommand(t *testing.T) (id contract.UUID, cause string, grace int) {
	t.Helper()
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", r.run), 1)
	must(t, r.f.peer.QueryRowContext(t.Context(), `SELECT id, json_extract(payload_json,'$.cause'), json_extract(payload_json,'$.grace_s')
		FROM outbox WHERE kind='stop_job' AND stage_run_id=?`, r.run).Scan(&id, &cause, &grace))
	return id, cause, grace
}

// stopEnds plays the stop worker: it claims the stop attempt, reports the unit quiesced and the run
// stopped, as the worker does after the unit stop.
func (r *haltRig) stopEnds(t *testing.T, stop contract.UUID) {
	t.Helper()
	seen := scalar[int64](t, r.f.peer, "SELECT attempts FROM outbox WHERE id=?", stop)
	claimed, err := r.e.ClaimCommandAttempt(t.Context(), string(stop), seen, string(r.ts()))
	must(t, err)
	want(t, claimed, int64(1))
	attempt := int(seen) + 1
	quiesced := example[contract.EventRecord](t, "event.stage-run-unit-quiesced")
	quiesced.TaskID, quiesced.StageRunID, quiesced.CausationID, quiesced.CausationAttempt, quiesced.Ts = &r.task, &r.run, &stop, &attempt, r.ts()
	must(t, r.e.Submit(t.Context(), quiesced))
	must(t, r.e.ReconcileCapacity(t.Context()))
	end := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	end.TaskID, end.StageRunID, end.CausationID, end.CausationAttempt, end.Ts = &r.task, &r.run, &stop, &attempt, r.ts()
	end.Payload = object{"state": "stopped", "result": nil, "failure": nil, "running_s": 60, "invocations": []object{}, "transcript": nil}
	must(t, r.e.Submit(t.Context(), end))
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Schedule(t.Context()))
}

func (r *haltRig) ts() contract.Timestamp {
	return contract.Timestamp(r.now.UTC().Format("2006-01-02T15:04:05.000000000Z"))
}

// requeued checks the halted run's outcome: stopped with stop_cause halted and no failure, its
// task queued at the same stage, no other run created, no gate, no further start.
func (r *haltRig) requeued(t *testing.T) {
	t.Helper()
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||coalesce(stop_cause,'')||'/'||coalesce(failure_class,'') FROM stage_runs WHERE id=?", r.run),
		"stopped/halted/")
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||coalesce(current_stage,'') FROM tasks WHERE id=?", r.task), "queued/execute")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", r.task), 1)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM gates WHERE task_id=?", r.task), 0)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job' AND task_id=?", r.task), 1)
}

// halted reads the task through the read API: queued, showing a halted wait first.
func (r *haltRig) halted(t *testing.T) {
	t.Helper()
	detail := read(t, r.f.reads(func() time.Time { return r.now }), "/v1/tasks/"+string(r.task), schemaTask)
	want(t, detail["task"].(object)["state"], any("queued"))
	waits := list(t, detail["waits"])
	if len(waits) == 0 || waits[0].(object)["kind"] != "halted" {
		t.Fatalf("a halted queued task's waits are %v, want halted first", waits)
	}
}

// resumedFresh checks the stage's next run after the halt cleared: attempt 2 starting now on a
// fresh session, not a retry of the halted run.
func (r *haltRig) resumedFresh(t *testing.T) contract.UUID {
	t.Helper()
	run2, state, route, resumed := attempt(t, r.f, r.task, 2)
	if state != "starting" || resumed.Valid || route != "subscription/primary-account" {
		t.Fatalf("after the halt cleared: run %s %s routed %q resumed from %v, want a fresh start", run2, state, route, resumed)
	}
	cmd, session, _ := admittedJob(t, r.f, run2)
	want(t, scalar[string](t, r.f.peer, "SELECT json_extract(payload_json,'$.job.spec.agent.session.mode') FROM outbox WHERE id=?", cmd), "new")
	if session == r.session {
		t.Error("the resumed stage reuses the halted run's session")
	}
	created := scalar[sql.NullString](t, r.f.peer, `SELECT json_extract(payload_json,'$.inputs.previous_failure') FROM events
		WHERE kind='stage_run.created' AND stage_run_id=?`, run2)
	if created.Valid {
		t.Errorf("the resumed run records previous_failure %q: a halt is no failure", created.String)
	}
	return run2
}

// Task 1142 AC-1. Pause 2 stops the running run now through the stop path (one stop_job, cause
// halted, the configured stop grace), and the stopped run returns its task to queued at the same
// stage: no failure, no retry, no gate. Nothing starts while it holds, intake still queues (unless
// reject_if_paused), and clearing it starts the stage again as a fresh run whose own failures meet
// the whole retry ladder.
func TestHaltStopsTheRunningRunAndRequeuesItsStage(t *testing.T) {
	r := newHaltRig(t)
	r.now = instant(minute)
	r.setPause(t, "halt-on", 2)
	stop, cause, grace := r.stopCommand(t)
	want(t, cause, "halted")
	want(t, grace, r.f.cfg.Limits.StopGraceS)
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", r.run), "stopping/halted")

	second := submit(t, r.writes(), "halt-intake")
	refused := intake(t, "halt-refused")
	refused["reject_if_paused"] = true
	want(t, post(t, r.writes(), "/v1/tasks", refused, http.StatusConflict)["code"], any("paused"))
	r.stopEnds(t, stop)
	r.requeued(t)
	r.halted(t)

	// However long and often the writer looks, nothing is claimed or started while halted.
	for _, later := range []time.Duration{time.Hour, 24 * time.Hour} {
		r.now = instant(minute).Add(later)
		must(t, r.e.Schedule(t.Context()))
	}
	r.requeued(t)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", second), 0)
	want(t, scalar[string](t, r.f.peer, "SELECT state FROM tasks WHERE id=?", second), "queued")
	cancel(t, r.writes(), second, "halt-intake-cancel")

	r.setPause(t, "halt-off", 0)
	run2 := r.resumedFresh(t)

	// The halted run consumed nothing: the resumed run's first transient failure takes the first
	// backoff step.
	cmd2, session2, _ := admittedJob(t, r.f, run2)
	claimed, err := r.e.ClaimCommandAttempt(t.Context(), string(cmd2), 0, string(r.ts()))
	must(t, err)
	want(t, claimed, int64(1))
	must(t, r.e.ReconcileCapacity(t.Context()))
	started := startedReport(t, r.f, r.task, run2, cmd2, session2)
	started.Ts = r.ts()
	must(t, r.e.Submit(t.Context(), started))
	end := limitEnd(t, r.task, run2, cmd2, session2, gateTime)
	end.Ts = r.ts()
	i := end.Payload["invocations"].([]any)[0].(object)
	i["started_at"], i["ended_at"] = string(r.ts()), string(r.ts())
	failure := end.Payload["failure"].(object)
	failure["class"], failure["resets_at"], failure["error_code"], failure["http_status"] = "transient", nil, "overloaded_error", 529
	must(t, r.e.Submit(t.Context(), end))
	must(t, r.e.Schedule(t.Context()))
	run3, state3, _, _ := attempt(t, r.f, r.task, 3)
	want(t, state3, "waiting")
	retryAfter := scalar[string](t, r.f.peer, "SELECT retry_after FROM stage_runs WHERE id=?", run3)
	want(t, retryAfter, r.now.Add(time.Duration(r.f.cfg.Retry.TransientBackoffS[0])*time.Second).UTC().Format("2006-01-02T15:04:05.000000000Z"))
}

// Task 1142 AC-1. The halt is a switch row like any other: a restarted writer keeps the stop it
// owes (the stop command survives, no start is queued again) and starts nothing for the requeued
// task while the halt holds, however often it schedules; clearing it on the restarted writer
// resumes the stage.
func TestHaltSurvivesRestart(t *testing.T) {
	r := newHaltRig(t)
	r.now = instant(minute)
	r.setPause(t, "halt-on", 2)
	stop, _, _ := r.stopCommand(t)
	seen := scalar[int64](t, r.f.peer, "SELECT attempts FROM outbox WHERE id=?", stop)
	claimed, err := r.e.ClaimCommandAttempt(t.Context(), string(stop), seen, string(r.ts()))
	must(t, err)
	want(t, claimed, int64(1))

	// Restart with the stop dispatched and the run still stopping.
	r.e = r.engine()
	must(t, r.e.Startup(t.Context()))
	must(t, r.e.Schedule(t.Context()))
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", r.run), "stopping/halted")
	// Startup hands a dispatched command back to dispatch; the stop is owed, never dropped.
	want(t, scalar[string](t, r.f.peer, "SELECT state FROM outbox WHERE id=?", stop), "pending")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job' AND stage_run_id=?", r.run), 1)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'"), 1)
	r.stopEnds(t, stop)
	r.requeued(t)

	// Restart again with the task queued and the halt on.
	for _, later := range []time.Duration{time.Hour, 48 * time.Hour} {
		r.e = r.engine()
		r.now = instant(minute).Add(later)
		must(t, r.e.Startup(t.Context()))
		must(t, r.e.Schedule(t.Context()))
		r.requeued(t)
		r.halted(t)
	}
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'"), 1)

	r.setPause(t, "halt-off", 0)
	r.resumedFresh(t)
}
