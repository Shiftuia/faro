package step6_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// The fake uses a run ID as its only lookup key. Its opaque references contain
// no session, process, numeric token, or identifier understood by Faro.
type capacityFake struct {
	initial        broker.Status
	loseFirstReply bool
	requestCalls   int
	requests       map[contract.UUID]broker.Request
	views          map[contract.UUID]broker.Observation
	releases       map[contract.UUID]int
}

var _ broker.Broker = (*capacityFake)(nil)

func newCapacityFake(status broker.Status) *capacityFake {
	return &capacityFake{
		initial:  status,
		requests: make(map[contract.UUID]broker.Request),
		views:    make(map[contract.UUID]broker.Observation),
		releases: make(map[contract.UUID]int),
	}
}

func (b *capacityFake) Request(ctx context.Context, req broker.Request) (broker.Observation, error) {
	b.requestCalls++
	if before, ok := b.requests[req.RunID]; ok {
		if before != req {
			return broker.Observation{}, fmt.Errorf("capacity request changed on replay: %+v != %+v", req, before)
		}
		return b.Observe(ctx, req.RunID, b.views[req.RunID].Ref)
	}
	b.requests[req.RunID] = req
	b.views[req.RunID] = broker.Observation{
		Status: b.initial, Version: 1,
		Ref: contract.BrokerRef(fmt.Sprintf(`{"reservation":["ticket-%d",false,{"priority":"regular"}]}`, len(b.requests))),
	}
	if b.loseFirstReply {
		b.loseFirstReply = false
		return broker.Observation{}, broker.ErrUnavailable
	}
	return b.Observe(ctx, req.RunID, b.views[req.RunID].Ref)
}

func (b *capacityFake) Observe(_ context.Context, run contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	view, ok := b.views[run]
	if !ok || string(ref) != string(view.Ref) {
		return broker.Observation{}, fmt.Errorf("unexpected capacity reference for %s: %s", run, ref)
	}
	return view, nil
}

func (b *capacityFake) Release(ctx context.Context, run contract.UUID, ref contract.BrokerRef) (broker.Observation, error) {
	view, err := b.Observe(ctx, run, ref)
	if err != nil {
		return broker.Observation{}, err
	}
	b.releases[run]++
	if view.Status != "ended" {
		b.transition(run, "ended", "released")
	}
	return b.views[run], nil
}

func (b *capacityFake) transition(run contract.UUID, status broker.Status, reason broker.Reason) {
	view := b.views[run]
	view.Status, view.Version = status, view.Version+1
	view.Reason = nil
	if reason != "" {
		view.Reason = &reason
	}
	view.Settled = status == "ended"
	b.views[run] = view
}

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
	b := newCapacityFake("waiting")
	e := f.brokerEngine(func() time.Time { return now }, b)
	task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "wait-and-loss"), 201, "")["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, session := claimedJob(t, f, task)
	claim, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	want(t, claim, int64(1))

	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "waiting")
	want(t, b.requests[run].RunID, run)
	want(t, b.requests[run].RequestID, cmd)
	want(t, b.requests[run].Profile, contract.ResourceClassAgent)
	want(t, scalar[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", run), string(b.views[run].Ref))
	waiting := b.views[run]
	start := startedReport(t, f, task, run, cmd)
	start.Ts, start.Payload["session_id"] = epoch, session
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "starting")
	want(t, total(t, f, "invocations"), 0)

	// Rebuilding the writer exercises the persisted reference and request ID.
	e = f.brokerEngine(func() time.Time { return now }, b)
	b.transition(run, "held", "")
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "held")
	held := b.views[run]
	b.views[run] = waiting
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "held")
	b.views[run] = held
	must(t, e.Submit(t.Context(), start))
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")

	now = instant(minute)
	b.transition(run, "lost", "revoked")
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "lost")
	want(t, scalar[string](t, f.peer, "SELECT broker_reason FROM stage_runs WHERE id=?", run), "revoked")
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", run), "stopping/capacity_lost")
	b.views[run] = held
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "lost")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", run), 1)

	end := endedReport(t, task, run, cmd, session, "done")
	end.Payload["state"], end.Payload["result"] = "failed", nil
	failure := example[contract.EventRecord](t, "event.stage-run-ended-failed-limit").Payload["failure"].(object)
	failure["class"] = "capacity_lost"
	failure["error_code"], failure["http_status"], failure["resets_at"] = nil, nil, nil
	end.Payload["failure"] = failure
	must(t, e.Submit(t.Context(), end))
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||failure_class FROM stage_runs WHERE id=?", run), "failed/capacity_lost")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='execute' AND attempt=2 AND state='waiting'", task), 1)
}

func TestCancelWhileCapacityWaits(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	b := newCapacityFake("waiting")
	e := f.brokerEngine(func() time.Time { return instant(epoch) }, b)
	task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "cancel-waiting"), 201, "")["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	run, cmd, _ := claimedJob(t, f, task)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "waiting")
	request(t, f.handler(e), "/v1/tasks/"+string(task)+"/cancel", token, cancelBody("cancel-waiting-request"), 200, "")
	stop := scalar[contract.UUID](t, f.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='stop_job' AND state='pending'", run)
	_, err = e.ClaimCommandAttempt(t.Context(), string(stop), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "ended")
	want(t, b.releases[run], 1)
	end := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	end.TaskID, end.StageRunID, end.CausationID, end.Ts = &task, &run, &stop, epoch
	end.Payload = object{"state": "stopped", "result": nil, "failure": nil,
		"running_s": 0, "invocations": []object{}, "transcript": nil}
	must(t, e.Submit(t.Context(), end))
	must(t, e.Schedule(t.Context()))
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, b.releases[run], 1)
	want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "cancelled")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.started'", run), 0)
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
	b := newCapacityFake("held")
	b.loseFirstReply = true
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
	want(t, b.requestCalls, 1)
	want(t, b.requests[run].RequestID, cmd)
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "starting")

	e = f.brokerEngine(clock, b)
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, b.requestCalls, 2)
	want(t, len(b.requests), 1)
	want(t, capacity(t, f, run), "held")
	want(t, scalar[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", run), string(b.views[run].Ref))
}
