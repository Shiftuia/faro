package task

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// admittedExecuteJob submits a task whose stored spec carries acceptance, claims and admits its execute run, and
// returns the task state and the start_job's job. The spec is set after submission, as a direct typed caller
// would, so nothing on the intake path repairs it.
func admittedExecuteJob(t *testing.T, acceptance []contract.AcceptanceItem) (State, contract.Job) {
	t.Helper()
	env := testEnv(t, false)
	ids := &seqIDs{}
	taskID := contract.UUID("0193a1b2-7a5c-7000-8000-000000000020")
	sha := contract.SHA256(strings.Repeat("b", 64))
	sys := contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	var out Output
	step := func(s State, seq contract.Seq, kind contract.EventKind, run *contract.UUID, actor contract.Actor, payload any) State {
		t.Helper()
		var err error
		out, err = Apply(s, Input{Event: contract.EventRecord{
			Schema: "faro.event.v1", ID: ids.Next(), Seq: seq, Ts: "2026-11-26T10:00:00Z", Kind: kind,
			TaskID: &taskID, StageRunID: run, Actor: actor,
		}, Payload: payload}, env, ids)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return out.State
	}
	s := step(State{}, 1, contract.EventKindTaskSubmitted, nil, contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"},
		contract.EventPayloadTaskSubmitted{
			Spec: contract.TaskSpec{
				Schema: "faro.task-spec.v1", Title: "t", BriefMD: "b",
				PriorityClass: contract.PriorityClassP2, Tier: contract.TierM, WorkType: "research", IdempotencyKey: "k-acc",
			},
			WorkType: contract.WorkTypeRef{Name: "research", Version: 1, SHA256: sha}, SubmitSHA256: sha,
		})
	s.Task.Record.Spec.Acceptance = acceptance
	s = step(s, 2, contract.EventKindTaskClaimed, nil, sys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	runID := s.Runs[0].Record.ID
	s = step(s, 3, contract.EventKindStageRunAdmitted, &runID, sys, contract.EventPayloadStageRunAdmitted{Route: &contract.Route{
		CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh,
		AccountID: "primary-account", Source: contract.RouteSourceRoutingTable,
	}})
	for _, c := range out.Commands {
		if p, ok := c.Payload.(contract.CommandPayloadStartJob); ok {
			return s, p.Job
		}
	}
	t.Fatal("admission produced no start_job")
	return s, contract.Job{}
}

// job.v1 requires agent.task.acceptance to be an array: a task with no acceptance items, nil or empty, gets [] in
// its job, never null, and building the job leaves the task's own spec as it was.
func TestStartJobCarriesAnEmptyAcceptanceArrayForATaskWithNone(t *testing.T) {
	for _, in := range [][]contract.AcceptanceItem{nil, {}} {
		s, job := admittedExecuteJob(t, in)
		if job.Spec.Agent == nil {
			t.Fatalf("job spec has no agent: %+v", job.Spec)
		}
		raw, err := json.Marshal(job.Spec.Agent.Task)
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatal(err)
		}
		if got := string(wire["acceptance"]); got != "[]" {
			t.Errorf("acceptance %#v: job carries agent.task.acceptance = %q, want []", in, got)
		}
		if (in == nil) != (s.Task.Record.Spec.Acceptance == nil) {
			t.Errorf("acceptance %#v: building the job changed the task's spec to %#v", in, s.Task.Record.Spec.Acceptance)
		}
	}
}

// The job's acceptance items equal the task's and share no backing array with it either way.
func TestStartJobAcceptanceDoesNotAliasTheTaskSpec(t *testing.T) {
	want := []contract.AcceptanceItem{{N: 1, Text: "first"}, {N: 2, Text: "second"}, {N: 3, Text: "third"}}
	s, job := admittedExecuteJob(t, append([]contract.AcceptanceItem(nil), want...))
	got := job.Spec.Agent.Task.Acceptance
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("job acceptance = %+v, want %+v", got, want)
	}
	got[0].Text = "mutated through the job"
	if !reflect.DeepEqual(s.Task.Record.Spec.Acceptance, want) {
		t.Errorf("task spec after mutating the job = %+v", s.Task.Record.Spec.Acceptance)
	}
	s.Task.Record.Spec.Acceptance[1].Text = "mutated through the task"
	if got[1].Text != "second" {
		t.Errorf("job item 2 after mutating the task = %q", got[1].Text)
	}
}
