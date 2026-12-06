package task

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// haltRig drives one task through the aggregate with a running event counter.
type haltRig struct {
	t      *testing.T
	env    Env
	ids    *seqIDs
	taskID contract.UUID
	seq    contract.Seq
	state  State
}

func newHaltRig(t *testing.T) *haltRig {
	r := &haltRig{t: t, env: testEnv(t, false), ids: &seqIDs{}, taskID: "0193a1b2-7a5c-7000-8000-0000000000aa"}
	r.apply(contract.EventKindTaskSubmitted, nil, haltHuman, contract.EventPayloadTaskSubmitted{
		Spec: contract.TaskSpec{Schema: "faro.task-spec.v1", Title: "t", BriefMD: "b", PriorityClass: contract.PriorityClassP2,
			Tier: contract.TierM, WorkType: "research", IdempotencyKey: "k"},
		WorkType:     contract.WorkTypeRef{Name: "research", Version: 1, SHA256: contract.SHA256(strings.Repeat("b", 64))},
		SubmitSHA256: contract.SHA256(strings.Repeat("c", 64)),
	})
	return r
}

var (
	haltHuman = contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}
	haltSys   = contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
)

func (r *haltRig) input(kind contract.EventKind, run *contract.UUID, actor contract.Actor, payload any) Input {
	r.seq++
	return Input{Event: contract.EventRecord{
		Schema: "faro.event.v1", ID: r.ids.Next(), Seq: r.seq, Ts: "2026-11-26T10:00:00Z", Kind: kind,
		TaskID: &r.taskID, StageRunID: run, Actor: actor,
	}, Payload: payload}
}

func (r *haltRig) apply(kind contract.EventKind, run *contract.UUID, actor contract.Actor, payload any) Output {
	r.t.Helper()
	out, err := Apply(r.state, r.input(kind, run, actor, payload), r.env, r.ids)
	if err != nil {
		r.t.Fatalf("%s: %v", kind, err)
	}
	r.state = out.State
	return out
}

func (r *haltRig) halt() Output {
	r.t.Helper()
	out, err := Halt(r.state, r.input(contract.EventKindSwitchSet, nil, haltHuman, nil), r.env, r.ids)
	if err != nil {
		r.t.Fatalf("halt: %v", err)
	}
	r.state = out.State
	return out
}

func (r *haltRig) lastRun() contract.StageRunRecord { return r.state.Runs[len(r.state.Runs)-1].Record }

var haltRoute = &contract.Route{CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh,
	AccountID: "primary-account", Source: contract.RouteSourceRoutingTable}

func stoppedPayload() contract.EventPayloadStageRunEnded {
	return contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateStopped, Invocations: []contract.Invocation{}}
}

func stopJobs(out Output) (n int, cause contract.StopCause) {
	for _, c := range out.Commands {
		if p, ok := c.Payload.(contract.CommandPayloadStopJob); ok {
			n, cause = n+1, p.Cause
		}
	}
	return n, cause
}

// The owner's answer to a gate reaches the fresh run that follows a halt of the run it started.
func TestHaltedRunKeepsTheGateAnswerForItsSuccessor(t *testing.T) {
	r := newHaltRig(t)
	r.apply(contract.EventKindTaskClaimed, nil, haltSys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	first := r.lastRun().ID
	r.apply(contract.EventKindStageRunAdmitted, &first, haltSys, contract.EventPayloadStageRunAdmitted{Route: haltRoute})
	r.apply(contract.EventKindStageRunEnded, &first, haltSys, contract.EventPayloadStageRunEnded{
		State: contract.TerminalStageRunStateFailed, Invocations: []contract.Invocation{},
		Failure: &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassBudgetExhausted, Signature: contract.SHA256(strings.Repeat("d", 64))},
	})
	ext := 1800
	r.apply(contract.EventKindGateAnswered, nil, haltHuman, contract.EventPayloadGateAnswered{
		GateID: r.state.Gates[0].ID, Option: "extend_budget", ExtendBudgetS: &ext,
	})
	r.apply(contract.EventKindTaskClaimed, nil, haltSys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	second := r.lastRun().ID
	r.apply(contract.EventKindStageRunAdmitted, &second, haltSys, contract.EventPayloadStageRunAdmitted{Route: haltRoute})

	if n, cause := stopJobs(r.halt()); n != 1 || cause != contract.StopCauseHalted {
		t.Fatalf("halt stopped %d runs with cause %q, want one with halted", n, cause)
	}
	r.apply(contract.EventKindStageRunEnded, &second, haltSys, stoppedPayload())
	if r.state.Task.Record.State != contract.TaskStateQueued || len(r.state.Gates) != 1 {
		t.Fatalf("after the halted run ended: task %s with %d gates, want queued with the one answered gate", r.state.Task.Record.State, len(r.state.Gates))
	}

	out := r.apply(contract.EventKindTaskClaimed, nil, haltSys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	for _, d := range out.Derived {
		if p, ok := d.Payload.(contract.EventPayloadStageRunCreated); ok && (p.Inputs.ExtendBudgetS == nil || *p.Inputs.ExtendBudgetS != 1800) {
			t.Errorf("the fresh run was created with extend_budget_s %v, want the answer's 1800", p.Inputs.ExtendBudgetS)
		}
	}
	third := r.lastRun().ID
	out = r.apply(contract.EventKindStageRunAdmitted, &third, haltSys, contract.EventPayloadStageRunAdmitted{Route: haltRoute})
	started := false
	for _, c := range out.Commands {
		if p, ok := c.Payload.(contract.CommandPayloadStartJob); ok {
			started = true
			in := p.Job.Spec.Agent.Inputs
			if in.GateAnswer == nil || in.GateAnswer.Option != "extend_budget" || in.ExtendBudgetS == nil || *in.ExtendBudgetS != 1800 {
				t.Errorf("the fresh run's job inputs lose the owner's answer: %+v", in)
			}
		}
	}
	if !started {
		t.Error("the fresh run was admitted without a start_job")
	}
}

// A halt reaches a delivery that is only starting, whose start_job may still be pending.
func TestHaltStopsAStartingDeliveryOnly(t *testing.T) {
	r := newHaltRig(t)
	r.env.Config.Repos = []contract.ConfigReposElem{{ID: "second-brain", Remote: "git@example.test:vault.git"}}
	r.apply(contract.EventKindTaskClaimed, nil, haltSys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	exec := r.lastRun().ID
	r.apply(contract.EventKindStageRunAdmitted, &exec, haltSys, contract.EventPayloadStageRunAdmitted{Route: haltRoute})
	r.apply(contract.EventKindStageRunEnded, &exec, haltSys, contract.EventPayloadStageRunEnded{
		State: contract.TerminalStageRunStateSucceeded, Invocations: []contract.Invocation{},
		Result: &contract.EventPayloadStageRunEndedResult{Schema: testResult, RoutingKey: contract.StageOutcomeDone,
			Body: contract.EventPayloadStageRunEndedResultBody{"status": "done", "title": "t", "summary": "s", "document_md": "# d",
				"sources": []any{}, "findings": []any{}, "open_questions": []any{}}},
	})
	deliver := r.lastRun().ID
	if r.lastRun().Kind != contract.StageKindDeliver {
		t.Fatalf("the run after execute is a %s, want the delivery", r.lastRun().Kind)
	}
	r.apply(contract.EventKindStageRunAdmitted, &deliver, haltSys, contract.EventPayloadStageRunAdmitted{
		RepoLease: &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"}})

	if n, cause := stopJobs(r.halt()); n != 1 || cause != contract.StopCauseHalted {
		t.Fatalf("halt of a starting delivery: %d stop_jobs with cause %q, want one halted", n, cause)
	}
	r.apply(contract.EventKindStageRunEnded, &deliver, haltSys, stoppedPayload())
	if got := r.state.Task.Record; got.State != contract.TaskStateQueued || *got.CurrentStage != "deliver" {
		t.Errorf("after the halted delivery ended: %s at %v, want queued at deliver", got.State, got.CurrentStage)
	}
}

// A limit on the stage's account moves it on to another account at once, unless that account is switched
// off: then the limit's own reset time decides, so the stage is not stranded behind the off account.
func TestLimitFailoverIgnoresAccountsSwitchedOff(t *testing.T) {
	for _, off := range []bool{false, true} {
		r := newHaltRig(t)
		r.env.Config.Routing = contract.ConfigRouting{
			Accounts: []contract.Account{
				{ID: "primary-account", CLI: contract.CLISubscription, MaxConcurrent: 1, Enabled: true},
				{ID: "spare-account", CLI: contract.CLICodex, MaxConcurrent: 1, Enabled: true},
			},
			Table: []contract.ConfigRoutingTableElem{{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				{CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh},
				{CLI: contract.CLICodex, Model: "spare-model", Effort: contract.EffortHigh},
			}}},
		}
		if off {
			r.env.OffCLIs = map[string]bool{"codex": true}
		}
		r.apply(contract.EventKindTaskClaimed, nil, haltSys, contract.EventPayloadTaskClaimed{Stage: "execute"})
		first := r.lastRun().ID
		r.apply(contract.EventKindStageRunAdmitted, &first, haltSys, contract.EventPayloadStageRunAdmitted{Route: haltRoute})
		reset := contract.Timestamp("2026-11-26T11:00:00.000000000Z")
		r.apply(contract.EventKindStageRunEnded, &first, haltSys, contract.EventPayloadStageRunEnded{
			State: contract.TerminalStageRunStateFailed, Invocations: []contract.Invocation{},
			Failure: &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLimit,
				Signature: contract.SHA256(strings.Repeat("d", 64)), ResetsAt: &reset},
		})
		next := r.lastRun()
		if next.ID == first {
			t.Fatalf("off=%v: the stage has no next run", off)
		}
		if waits := next.RetryAfter != nil; waits != off {
			t.Errorf("off=%v: the next run waits for the reset = %v, want %v", off, waits, off)
		}
	}
}
