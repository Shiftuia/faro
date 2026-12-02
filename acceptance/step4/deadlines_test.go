package step4_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
)

func failureGate(t *testing.T) contract.GateRecord {
	t.Helper()
	g := example[contract.GateRecord](t, "gate.failure")
	g.OpenedAt, g.Deadline = at(0), ptr(at(1800))
	return g
}

// dueDecisionGate is a decision gate whose stopping default falls due at
// 00:30, the only gate kind a deadline still answers (R-8).
func dueDecisionGate(t *testing.T) contract.GateRecord {
	t.Helper()
	g := example[contract.GateRecord](t, "gate.decision")
	g.OpenedAt, g.DefaultOption, g.Deadline = at(0), "cancel", ptr(at(1800))
	return g
}

func gateDeadline(g contract.GateRecord) queue.GateDeadline {
	return queue.GateDeadline{ID: g.ID, TaskID: g.TaskID, Kind: g.Kind,
		DefaultOption: g.DefaultOption, Deadline: g.Deadline, OpenedSeq: 80}
}

func blockedTask(t *testing.T, s queue.Snapshot, g contract.GateRecord) (task.State, task.Env) {
	t.Helper()
	state, env := researchTask(t, s, g.TaskID, "blocked", "execute")
	r := contract.StageRunRecord{ID: *g.StageRunID, TaskID: g.TaskID, Stage: "execute", Kind: "execute", Role: ptr(contract.Key("research")),
		State: "failed", Attempt: 1, CreatedAt: at(0), EndedAt: ptr(g.OpenedAt), FailureClass: g.Context.FailureClass,
		FailureSignature: g.Context.FailureSignature, Invocations: []contract.Invocation{}}
	state.Runs, state.Gates = []task.Run{{Record: r}}, []contract.GateRecord{g}
	return state, env
}

func applyTask(t *testing.T, state task.State, in task.Input, env task.Env) task.Output {
	t.Helper()
	out, err := task.Apply(state, in, env, &ids{50000 + int(in.Event.Seq)*10})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// R-8. A failure gate never times out: it waits for an allowed actor. The
// scheduler never answers one, not even a gate an older binary stored with a
// deadline, long after it; a system answer of its default is refused; a human
// retry still applies.
func TestR8FailureGateTimeout(t *testing.T) {
	s := snapshot(t)
	g := failureGate(t)
	s.OpenGates = []queue.GateDeadline{gateDeadline(g)}
	s.Now = at(1801 + 30*86400) // a month of downtime past the stored deadline
	if d, _ := evaluate(t, s); d != nil {
		t.Fatalf("the scheduler answered a failure gate: %+v", d)
	}
	state, env := blockedTask(t, s, g)
	timeout := input(102, s.Now, "gate.answered", contract.EventPayloadGateAnswered{GateID: g.ID, Option: "cancel"})
	timeout.Event.TaskID, timeout.Event.Actor = ptr(g.TaskID), contract.Actor{Kind: contract.ActorKindSystem, ID: "core/queue"}
	refused := applyTask(t, state, timeout, env)
	equal(t, "task after a system answer", refused.State.Task.Record.State, contract.TaskStateBlocked)
	equal(t, "gate after a system answer", refused.State.Gates[0].State, contract.GateStateOpen)
	equal(t, "system answer events", len(refused.Derived), 1)
	equal(t, "system answer rejected", refused.Derived[0].Payload.(contract.EventPayloadEventRejected).ReasonCode,
		contract.RejectReasonNotAllowedActor)

	human := input(101, s.Now, "gate.answered", contract.EventPayloadGateAnswered{GateID: g.ID, Option: "retry"})
	human.Event.TaskID, human.Event.Actor = ptr(g.TaskID), contract.Actor{Kind: "human", ID: "maintainer"}
	retried := applyTask(t, state, human, env)
	equal(t, "task after operator retry", retried.State.Task.Record.State, contract.TaskStateQueued)
	equal(t, "gate after operator retry", retried.State.Gates[0].State, contract.GateStateResolved)
}

// AC-6 / R-10. The elapsed retry yields no proposal at 00:01. The
// independently due gate still fires at 00:30. Account release at 01:00 admits
// the retry with the full wait split from the original retry_after.
func TestR10ElapsedRetryBehindBusyAccount(t *testing.T) {
	s := snapshot(t)
	s.Config.Routing.Accounts[0].MaxConcurrent = 1
	r := run(2, "execute", "waiting")
	r.Attempt, r.RetryAfter, r.Route = 2, ptr(at(60)), route("primary-account")
	s.Runs[id(2)] = r
	s.Runs[id(3)] = run(3, "execute", "running")
	g := dueDecisionGate(t)
	s.OpenGates = []queue.GateDeadline{gateDeadline(g)}
	s.Now = at(59)
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("admission before retry deadline: %+v", d)
	}
	equal(t, "retry deadline", waitFor(t, waits, id(2), "retry_backoff").Until, r.RetryAfter)
	s.Now = at(60)
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("spurious work at elapsed retry: %+v", d)
	}
	waitFor(t, waits, id(2), "account_busy")
	for _, w := range waits[id(2)] {
		if w.Kind == "retry_backoff" {
			t.Fatalf("elapsed backoff still reported: %+v", w)
		}
	}
	s.Now = at(1800)
	d, _ = evaluate(t, s)
	if d == nil || d.Event.Kind != "gate.answered" {
		t.Fatalf("missed other task's deadline: %+v", d)
	}
	equal(t, "due gate", d.Payload, contract.EventPayloadGateAnswered{GateID: g.ID, Option: "cancel"})
	s.OpenGates = nil
	s.Now = at(3600)
	delete(s.Runs, id(3))
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(2)))
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	equal(t, "waited seconds", p.WaitedS, 3600)
	equal(t, "non-overlapping wait split", p.Wait, contract.WaitSplit{RetryBackoffS: 60, ContentionS: 3540})
}

// AC-6 / R-10. The account has capacity on both sides of the retry deadline.
func TestR10RetryDeadlineWithFreeAccount(t *testing.T) {
	s := snapshot(t)
	r := run(2, "execute", "waiting")
	r.Attempt, r.RetryAfter, r.Route = 2, ptr(at(60)), route("primary-account")
	s.Runs[id(2)] = r
	s.Now = "2026-11-26T00:00:59.999999999Z"
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("premature admission: %+v", d)
	}
	equal(t, "backoff until", waitFor(t, waits, id(2), "retry_backoff").Until, r.RetryAfter)
	s.Now = *r.RetryAfter
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(2)))
	equal(t, "wait at deadline", d.Payload.(contract.EventPayloadStageRunAdmitted).Wait, contract.WaitSplit{RetryBackoffS: 60})
}

// AC-11 / R-8. A persisted decision gate may require a human indefinitely.
// INV-15
func TestFR66GateWithoutStoppingDeadline(t *testing.T) {
	for _, tc := range []struct {
		name     string
		option   contract.Key
		deadline *contract.Timestamp
	}{
		{"undated cancel", "cancel", nil}, {"undated resume", "cgroup", nil},
		{"invalid dated resume", "cgroup", ptr(at(10))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(t)
			g := example[contract.GateRecord](t, "gate.decision")
			g.OpenedAt, g.DefaultOption, g.Deadline = at(0), tc.option, tc.deadline
			s.OpenGates = []queue.GateDeadline{gateDeadline(g)}
			if tc.deadline == nil {
				d, _ := evaluate(t, s)
				if d != nil {
					t.Fatalf("undated gate answered: %+v", d)
				}
				return
			}
			// A malformed snapshot may also be refused outright.
			if d, _, _ := queue.Evaluate(s); d != nil {
				t.Fatalf("auto-answered non-stopping default: %+v", d)
			}
		})
	}
}
