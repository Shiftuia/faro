package step4_test

import (
	"os"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
)

func failureGate(t *testing.T) queue.GateDeadline {
	t.Helper()
	g := example[contract.GateRecord](t, "gate.failure")
	g.OpenedAt, g.Deadline = at(0), ptr(at(1800))
	return queue.GateDeadline{Gate: g, OpenedSeq: 80}
}

func blockedTask(t *testing.T, s queue.Snapshot, g contract.GateRecord) (task.State, task.Env) {
	t.Helper()
	b, err := os.ReadFile("../../config/work-types/research.json")
	if err != nil {
		t.Fatal(err)
	}
	decls, err := worktype.Load(map[string][]byte{"research.json": b})
	if err != nil {
		t.Fatal(err)
	}
	spec := example[contract.TaskSpec](t, "task-spec.research")
	rec := contract.TaskRecord{ID: g.TaskID, Seq: 10, WorkType: decls[0].Ref, State: "blocked",
		Spec: spec, CurrentStage: ptr(contract.Key("execute")), EffectivePriorityClass: spec.PriorityClass,
		Source: contract.Actor{Kind: "randy", ID: "randy"}, CreatedAt: at(0), UpdatedAt: g.OpenedAt}
	r := contract.StageRunRecord{ID: *g.StageRunID, TaskID: g.TaskID, Stage: "execute", Kind: "execute", Role: ptr(contract.Key("dev")),
		State: "failed", Attempt: 1, CreatedAt: at(0), EndedAt: ptr(g.OpenedAt), FailureClass: g.Context.FailureClass,
		FailureSignature: g.Context.FailureSignature, Invocations: []contract.Invocation{}}
	return task.State{Task: &task.Task{Record: rec, EnqueueSeq: 10}, Runs: []task.Run{{Record: r}}, Gates: []contract.GateRecord{g}},
		task.Env{Graph: decls[0].Graph, Config: s.Config}
}

func answer(t *testing.T, state task.State, in task.Input, env task.Env) task.Output {
	t.Helper()
	out, err := task.Apply(state, in, env, &ids{50000 + int(in.Event.Seq)*10})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// AC-6 / R-8 / D-113. Use the timeout proposal unchanged except for writer
// metadata. Then race the same proposal against a human retry on the open gate.
func TestR8FailureGateTimeout(t *testing.T) {
	s := snapshot(t)
	g := failureGate(t)
	s.OpenGates = []queue.GateDeadline{g}
	s.Now = at(1799)
	d, _ := evaluate(t, s)
	if d != nil {
		t.Fatalf("premature gate answer: %+v", d)
	}
	s.Now = at(1801) // first writer snapshot after downtime
	d, _ = evaluate(t, s)
	if d == nil {
		t.Fatal("overdue gate has no proposal")
	}
	equal(t, "decision kind", d.Event.Kind, contract.EventKindGateAnswered)
	equal(t, "system actor", d.Event.Actor.Kind, contract.ActorKindSystem)
	equal(t, "blocked task", d.Event.TaskID, ptr(g.Gate.TaskID))
	equal(t, "timeout payload", d.Payload, contract.EventPayloadGateAnswered{GateID: g.Gate.ID, Option: "cancel"})
	timeout := *d
	timeout.Event.Seq, timeout.Event.ID, timeout.Event.Ts = 102, id(102), s.Now
	state, env := blockedTask(t, s, g.Gate)
	out := answer(t, state, timeout, env)
	equal(t, "task after timeout", out.State.Task.Record.State, contract.TaskStateCancelled)
	equal(t, "closed gate", out.State.Gates[0].State, contract.GateStateResolved)

	human := input(101, s.Now, "gate.answered", contract.EventPayloadGateAnswered{GateID: g.Gate.ID, Option: "retry"})
	human.Event.TaskID, human.Event.Actor = ptr(g.Gate.TaskID), contract.Actor{Kind: "dima", ID: "dima"}
	first := answer(t, state, human, env)
	equal(t, "task after operator retry", first.State.Task.Record.State, contract.TaskStateQueued)
	late := answer(t, first.State, timeout, env)
	equal(t, "stale default preserves human retry", late.State, first.State)
	equal(t, "stale default commands", len(late.Commands), 0)
	equal(t, "stale default events", len(late.Derived), 1)
	equal(t, "stale default rejected", late.Derived[0].Event.Kind, contract.EventKindEventRejected)
	equal(t, "stale default reason", late.Derived[0].Payload.(contract.EventPayloadEventRejected).ReasonCode, contract.RejectReasonGateClosed)
}

// AC-6 / R-10 / V-6. The elapsed retry yields no proposal at 00:01. The
// independently due gate still fires at 00:30. Account release at 01:00 admits
// the retry with the full wait split from the original retry_after.
func TestR10ElapsedRetryAndNextDeadline(t *testing.T) {
	s := snapshot(t)
	s.Config.Routing.Accounts[0].MaxConcurrent = 1
	r := run(2, "execute", "waiting")
	r.Attempt, r.RetryAfter, r.Route = 2, ptr(at(60)), route("claude-max")
	s.Runs[id(2)] = r
	s.Runs[id(3)] = run(3, "execute", "running")
	g := failureGate(t)
	s.OpenGates = []queue.GateDeadline{g}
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
	equal(t, "due gate", d.Payload, contract.EventPayloadGateAnswered{GateID: g.Gate.ID, Option: "cancel"})
	s.OpenGates = nil
	s.Now = at(3600)
	delete(s.Runs, id(3))
	d, waits = evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(2)))
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	equal(t, "waited seconds", p.WaitedS, 3600)
	equal(t, "non-overlapping wait split", p.Wait, contract.WaitSplit{RetryBackoffS: 60, ContentionS: 3540})
}
