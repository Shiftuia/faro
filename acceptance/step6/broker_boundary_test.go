package step6_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

func brokerConfig(t *testing.T, cfg contract.Config, kind string) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal([]byte(encoded(t, cfg)), &doc))
	doc["broker"] = kind
	delete(doc, "hostres")
	var out contract.Config
	must(t, json.Unmarshal([]byte(encoded(t, doc)), &out))
	return out
}

func (f *fixture) brokerEngine(now func() time.Time, b broker.Broker) *engine.Engine {
	return engine.NewWithBroker(f.db, f.cfg, commitSHA(), now, nil, b)
}

func capacity(t *testing.T, f *fixture, run contract.UUID) string {
	t.Helper()
	return scalar[string](t, f.peer, "SELECT COALESCE(broker_status,'-') FROM stage_runs WHERE id=?", run)
}

// TestCapacityLossAndRecovery drives wait, hold, stale observation, loss,
// worker settlement, and retry through a broker with no hostres protocol.
func TestCapacityLossAndRecovery(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	now := instant(epoch)
	b := brokertest.NewFake("waiting")
	e := f.brokerEngine(func() time.Time { return now }, b)
	task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "wait-and-loss"), 201, "")["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, session := claimedJob(t, f, task)
	claim, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	want(t, claim, int64(1))

	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "waiting")
	want(t, b.Requests[run].RunID, run)
	want(t, b.Requests[run].RequestID, cmd)
	want(t, b.Requests[run].Profile, contract.ResourceClassAgent)
	want(t, scalar[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", run), string(b.Views[run].Ref))
	waiting := b.Views[run]
	start := startedReport(t, f, task, run, cmd)
	start.Ts, start.Payload["session_id"] = epoch, session
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "starting")
	want(t, total(t, f, "invocations"), 0)

	// Rebuilding the writer exercises the persisted reference and request ID.
	e = f.brokerEngine(func() time.Time { return now }, b)
	b.Transition(run, "held", "")
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "held")
	held := b.Views[run]
	b.Views[run] = waiting
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "held")
	b.Views[run] = held
	must(t, e.Submit(t.Context(), start))
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")

	now = instant(minute)
	b.Transition(run, "lost", "revoked")
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "lost")
	want(t, scalar[string](t, f.peer, "SELECT broker_reason FROM stage_runs WHERE id=?", run), "revoked")
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", run), "stopping/capacity_lost")
	b.Views[run] = held
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "lost")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", run), 1)

	stop := claimStop(t, f, e, run, minute)
	reportQuiesced(t, f, e, task, run, stop, minute)
	end := endedReport(t, task, run, stop, session, "done")
	end.Payload["state"], end.Payload["result"] = "failed", nil
	failure := example[contract.EventRecord](t, "event.stage-run-ended-failed-limit").Payload["failure"].(object)
	failure["class"] = "capacity_lost"
	failure["error_code"], failure["http_status"], failure["resets_at"] = nil, nil, nil
	end.Payload["failure"] = failure
	must(t, e.Submit(t.Context(), end))
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||failure_class FROM stage_runs WHERE id=?", run), "failed/capacity_lost")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='execute' AND attempt=2 AND state='waiting'", task), 1)
}

// G-2. A recovered start resolves the prepared metadata. The claimed stop
// must also prove quiescence before the waiting reservation can be released.
func TestCancelWhileCapacityWaits(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	b := brokertest.NewFake("waiting")
	e := f.brokerEngine(func() time.Time { return instant(epoch) }, b)
	task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "cancel-waiting"), 201, "")["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, _ := claimedJob(t, f, task)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "waiting")
	request(t, f.handler(e), "/v1/tasks/"+string(task)+"/cancel", token, cancelBody("cancel-waiting-request"), 200, "")
	stop := claimStop(t, f, e, run, epoch)
	start := startedReport(t, f, task, run, stop)
	start.Ts, start.Payload["recovered"], start.Payload["process"] = epoch, true, nil
	start.Payload["session_id"] = scalar[string](t, f.peer, `SELECT json_extract(payload_json,'$.job.spec.agent.session.session_id')
FROM outbox WHERE id=?`, cmd)
	must(t, e.Submit(t.Context(), start))
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "stopping")
	want(t, scalar[string](t, f.peer, `SELECT json_extract(payload_json,'$.broker_ref') FROM events
WHERE stage_run_id=? AND kind='stage_run.started'`, run), string(b.Views[run].Ref))
	must(t, e.ReconcileCapacity(t.Context()))
	if got := b.Releases[run]; got != 0 {
		t.Errorf("capacity pass released %d reservation(s) before quiescence", got)
	}
	if got := capacity(t, f, run); got != "waiting" {
		t.Errorf("capacity before quiescence = %s, want waiting", got)
	}
	reportQuiesced(t, f, e, task, run, stop, epoch)
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "ended")
	want(t, b.Releases[run], 1)
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "stopping")
	end := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	end.TaskID, end.StageRunID, end.CausationID, end.Ts = &task, &run, &stop, epoch
	end.Payload = object{"state": "stopped", "result": nil, "failure": nil,
		"running_s": 0, "invocations": []object{}, "transcript": nil}
	must(t, e.Submit(t.Context(), end))
	must(t, e.Schedule(t.Context()))
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, b.Releases[run], 1)
	want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "cancelled")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.started'", run), 1)
}

func claimStop(t *testing.T, f *fixture, e *engine.Engine, run contract.UUID, ts contract.Timestamp) contract.UUID {
	t.Helper()
	stop := scalar[contract.UUID](t, f.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='stop_job' AND state='pending'", run)
	claimed, err := e.ClaimCommandAttempt(t.Context(), string(stop), 0, string(ts))
	must(t, err)
	want(t, claimed, int64(1))
	return stop
}

// The writer-only fixture supplies the fact a stop worker would report
// after sealing submission and observing no job and no active unit.
func reportQuiesced(t *testing.T, f *fixture, e *engine.Engine, task, run, stop contract.UUID, ts contract.Timestamp) {
	t.Helper()
	report := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	report.Kind, report.Payload = "stage_run.unit_quiesced", object{}
	report.TaskID, report.StageRunID, report.CausationID, report.Ts = &task, &run, &stop, ts
	must(t, e.Submit(t.Context(), report))
	if got := scalar[int](t, f.peer, `SELECT count(*) FROM events WHERE stage_run_id=?
AND kind='stage_run.unit_quiesced' AND causation_kind='command' AND causation_id=? AND causation_attempt=1`, run, stop); got != 1 {
		t.Fatalf("stop attempt committed %d unit quiescence events, want 1", got)
	}
}

func TestNoneCapacityIsUnlimited(t *testing.T) {
	b := broker.NewNone()
	first := broker.Request{RunID: contract.UUID(id(80)), RequestID: contract.UUID(id(81)), Profile: contract.ResourceClassAgent}
	second := broker.Request{RunID: contract.UUID(id(82)), RequestID: contract.UUID(id(83)), Profile: contract.ResourceClassAgent}
	firstView, err := b.Request(t.Context(), first)
	must(t, err)
	secondView, err := b.Request(t.Context(), second)
	must(t, err)
	want(t, firstView.Status, "held")
	want(t, secondView.Status, "held")
	released, err := b.Release(t.Context(), first.RunID, firstView.Ref)
	must(t, err)
	want(t, released.Status, "ended")
	observation, err := b.Observe(t.Context(), second.RunID, secondView.Ref)
	must(t, err)
	want(t, observation.Status, "held")
}

func TestCapacityRequestReplayAfterLostReply(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	b := brokertest.NewFake("held")
	b.LoseFirstReply = true
	clock := func() time.Time { return instant(epoch) }
	e := f.brokerEngine(clock, b)
	task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "lost-capacity-reply"), 201, "")["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, _ := claimedJob(t, f, task)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	if err := e.ReconcileCapacity(t.Context()); err != nil && !errors.Is(err, broker.ErrUnavailable) {
		t.Fatal(err)
	}
	want(t, b.RequestCalls, 1)
	want(t, b.Requests[run].RequestID, cmd)
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "starting")

	e = f.brokerEngine(clock, b)
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, b.RequestCalls, 2)
	want(t, len(b.Requests), 1)
	want(t, capacity(t, f, run), "held")
	want(t, scalar[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", run), string(b.Views[run].Ref))
}
