package task

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// applyDriver feeds one task of testEnv's research graph through Apply the way the writer does: each input takes
// the next seq at the driver's clock, and an accepted input's state becomes the driver's.
type applyDriver struct {
	t     *testing.T
	env   Env
	ids   *seqIDs
	state State
	task  contract.UUID
	seq   contract.Seq
	now   time.Time
}

var (
	driverOwner  = contract.Actor{Kind: contract.ActorKindHuman, ID: "maintainer"}
	driverSystem = contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	driverRoute  = contract.Route{CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh,
		AccountID: "primary-account", Source: contract.RouteSourceRoutingTable}
)

// newApplyDriver drives a task under env, its deliver stage's repo registered.
func newApplyDriver(t *testing.T, env Env) *applyDriver {
	env.Config.Repos = append(env.Config.Repos, contract.ConfigReposElem{
		ID: "second-brain", Path: "/srv/second-brain", MainBranch: "main", Remote: "git@example.invalid:second-brain.git",
	})
	return &applyDriver{t: t, env: env, ids: &seqIDs{}, task: "0193a1b2-7a5c-7000-8000-0000000000d1",
		now: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)}
}

func (d *applyDriver) input(kind contract.EventKind, run *contract.UUID, actor contract.Actor, payload any) Input {
	d.seq++
	return Input{Event: contract.EventRecord{Schema: "faro.event.v1", ID: d.ids.Next(), Seq: d.seq, Ts: formatUTC(d.now),
		Kind: kind, TaskID: &d.task, StageRunID: run, Actor: actor}, Payload: payload}
}

func rejectionOf(out Output) contract.RejectReason {
	for _, ev := range out.Derived {
		if p, ok := ev.Payload.(contract.EventPayloadEventRejected); ok {
			return p.ReasonCode
		}
	}
	return ""
}

// accept applies an input Apply must accept.
func (d *applyDriver) accept(in Input) Output {
	d.t.Helper()
	out, err := Apply(d.state, in, d.env, d.ids)
	if err != nil {
		d.t.Fatalf("%s: %v", in.Event.Kind, err)
	}
	if reason := rejectionOf(out); reason != "" {
		d.t.Fatalf("%s rejected: %s", in.Event.Kind, reason)
	}
	d.state = out.State
	return out
}

// reject applies an input Apply must reject for reason: the output is that one rejection and nothing else, and the
// state it returns, like the driver's, is the one it was given.
func (d *applyDriver) reject(in Input, reason contract.RejectReason) {
	d.t.Helper()
	before := cloneState(d.state)
	out, err := Apply(d.state, in, d.env, d.ids)
	if err != nil {
		d.t.Fatalf("%s: %v, want a rejection %s", in.Event.Kind, err, reason)
	}
	if got := rejectionOf(out); got != reason {
		d.t.Fatalf("%s: rejection %q, want %s", in.Event.Kind, got, reason)
	}
	if len(out.Derived) != 1 || len(out.Commands) != 0 || out.CloseRun != nil {
		d.t.Errorf("%s: rejection came with %d derived events, %d commands and CloseRun %+v, want the rejection alone",
			in.Event.Kind, len(out.Derived), len(out.Commands), out.CloseRun)
	}
	if !reflect.DeepEqual(out.State, before) || !reflect.DeepEqual(d.state, before) {
		d.t.Errorf("%s: a rejection changed the state", in.Event.Kind)
	}
}

// failClosed applies an input to an aggregate Apply must refuse: an error and the zero Output.
func (d *applyDriver) failClosed(in Input) {
	d.t.Helper()
	out, err := Apply(d.state, in, d.env, d.ids)
	if err == nil || !reflect.DeepEqual(out, Output{}) {
		d.t.Fatalf("%s: err %v and output %+v, want an error and the zero Output", in.Event.Kind, err, out)
	}
}

func (d *applyDriver) run(id contract.UUID) *contract.StageRunRecord {
	d.t.Helper()
	for i := range d.state.Runs {
		if d.state.Runs[i].Record.ID == id {
			return &d.state.Runs[i].Record
		}
	}
	d.t.Fatalf("no run %s", id)
	return nil
}

func (d *applyDriver) newestRun() contract.UUID { return d.state.Runs[len(d.state.Runs)-1].Record.ID }

func (d *applyDriver) submit() {
	d.t.Helper()
	sha := contract.SHA256(strings.Repeat("b", 64))
	d.accept(d.input(contract.EventKindTaskSubmitted, nil, driverOwner, contract.EventPayloadTaskSubmitted{
		Spec: contract.TaskSpec{Schema: "faro.task-spec.v1", Title: "t", BriefMD: "b", PriorityClass: contract.PriorityClassP2,
			Tier: contract.TierM, WorkType: "research", IdempotencyKey: "k-driver"},
		WorkType: contract.WorkTypeRef{Name: "research", Version: 1, SHA256: sha}, SubmitSHA256: sha,
	}))
}

// claim queues the task's next run of stage and returns it.
func (d *applyDriver) claim(stage contract.Key) contract.UUID {
	d.t.Helper()
	d.accept(d.input(contract.EventKindTaskClaimed, nil, driverSystem, contract.EventPayloadTaskClaimed{Stage: stage}))
	return d.newestRun()
}

func (d *applyDriver) admitted(run contract.UUID, route *contract.Route, repo contract.Key) Input {
	p := contract.EventPayloadStageRunAdmitted{Route: route}
	if repo != "" {
		p.RepoLease = &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: repo}
	}
	return d.input(contract.EventKindStageRunAdmitted, &run, driverSystem, p)
}

func (d *applyDriver) ended(run contract.UUID, p contract.EventPayloadStageRunEnded) Input {
	if p.Invocations == nil {
		p.Invocations = []contract.Invocation{}
	}
	return d.input(contract.EventKindStageRunEnded, &run, driverSystem, p)
}

func (d *applyDriver) endedWith(run contract.UUID, schema contract.OutputContract, body map[string]any) Input {
	return d.ended(run, contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateSucceeded,
		Result: &contract.EventPayloadStageRunEndedResult{Schema: schema,
			RoutingKey: contract.StageOutcome(body["status"].(string)), Body: body}})
}

func (d *applyDriver) endedFailed(run contract.UUID, class contract.FailureClass, resetsAt *contract.Timestamp) Input {
	return d.ended(run, contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateFailed,
		Failure: &contract.EventPayloadStageRunEndedFailure{Class: class, ResetsAt: resetsAt,
			Signature: contract.SHA256(strings.Repeat("d", 64))}})
}

// researchDone is an execute result routed done: core reads only its status and its absent question.
func researchDone() map[string]any {
	return map[string]any{"status": "done", "summary": "s", "question": nil}
}

// startedExecute submits the task and admits its first execute run on driverRoute.
func (d *applyDriver) startedExecute() contract.UUID {
	d.t.Helper()
	d.submit()
	run := d.claim("execute")
	d.accept(d.admitted(run, &driverRoute, ""))
	return run
}

// startedDeliver ends the first execute run done and admits the deliver run it leads to, holding its repo.
func (d *applyDriver) startedDeliver() contract.UUID {
	d.t.Helper()
	d.accept(d.endedWith(d.startedExecute(), testResult, researchDone()))
	run := d.newestRun()
	d.accept(d.admitted(run, nil, "second-brain"))
	return run
}
