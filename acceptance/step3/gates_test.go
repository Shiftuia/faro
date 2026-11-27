package step3_test

// Gates (ADR-0002 §4, gate.v1 x-faro-gate-kinds, FR-66, Q3) and what admit, started and ended record on the run and
// the task (ADR-0001 §5, G-8, FR-25; ADR-0002 §2).

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// gateKindsFromSchema returns x-faro-gate-kinds: kind → (actors, default, fixed option id → effect).
type gateKindSpec struct {
	actors  []string
	deflt   string
	options map[string]string
}

func gateKindsFromSchema(t *testing.T) map[string]gateKindSpec {
	t.Helper()
	kinds, _ := schemaJSON(t, "gate.v1.json")["x-faro-gate-kinds"].(map[string]any)
	out := map[string]gateKindSpec{}
	for kind, v := range kinds {
		spec := gateKindSpec{options: map[string]string{}}
		for _, a := range dig(v, "actors").([]any) {
			spec.actors = append(spec.actors, a.(string))
		}
		slices.Sort(spec.actors)
		spec.deflt, _ = dig(v, "default").(string)
		for id, o := range dig(v, "options").(map[string]any) {
			if !strings.HasPrefix(id, "<") { // "<agent option ids>" is a placeholder, not an id
				spec.options[id], _ = dig(o, "effect").(string)
			}
		}
		out[kind] = spec
	}
	return out
}

func actorsOf(g contract.EventPayloadGateOpened) []string {
	var out []string
	for _, a := range g.AllowedActors {
		out = append(out, string(a))
	}
	slices.Sort(out)
	return out
}

func optionMap(opts []contract.Option) map[string]string {
	m := map[string]string{}
	for _, o := range opts {
		m[string(o.ID)] = string(o.Effect)
		if o.Label == "" {
			m[string(o.ID)] = "<no label>"
		}
	}
	return m
}

// TestGatesFollowGateKinds: the options, default, actors and deadline of every opened gate come from gate.v1
// x-faro-gate-kinds and config, and every gate kind of the contract is covered. Spec: ADR-0002 §4; FR-66; Q3; F-19.
func TestGatesFollowGateKinds(t *testing.T) {
	kinds := gateKindsFromSchema(t)
	for _, k := range schemaEnum(t, "common.v1.json", "$defs", "gate_kind") {
		if _, ok := kinds[k]; !ok {
			t.Errorf("gate kind %s has no x-faro-gate-kinds entry", k)
		}
	}
	failure := kinds["failure"]

	t.Run("failure gate from the ladder", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		res := w.accept(w.endedFail(r, contract.FailureClassAuth, w.sig(), nil))
		g := derivedOf[contract.EventPayloadGateOpened](res.out)[0]
		if !jsonEqual(t, optionMap(g.Options), failure.options) || string(g.DefaultOption) != failure.deflt ||
			!slices.Equal(actorsOf(g), failure.actors) {
			t.Fatalf("failure gate options %v default %s actors %v; want %v, %s, %v (x-faro-gate-kinds)",
				optionMap(g.Options), g.DefaultOption, actorsOf(g), failure.options, failure.deflt, failure.actors)
		}
		want := parseTS(t, res.in.Event.Ts).Add(time.Duration(w.env.Config.Gates.DeadlineS.Failure) * time.Second)
		if g.Deadline == nil || !parseTS(t, *g.Deadline).Equal(want) {
			t.Fatalf("failure gate deadline %v, want ts + gates.deadline_s.failure", g.Deadline)
		}
		rec := w.lastGate()
		if rec.State != contract.GateStateOpen || rec.StageRunID == nil || *rec.StageRunID != r || rec.Kind != contract.GateKindFailure {
			t.Fatalf("gate record %+v", rec)
		}
	})
	t.Run("failure gate from a rejected delivery", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		res := w.accept(w.endedOK(d, contract.StageOutcomeRejected))
		w.mustTask(contract.TaskStateBlocked)
		g := derivedOf[contract.EventPayloadGateOpened](res.out)
		if len(g) != 1 || g[0].Kind != contract.GateKindFailure || g[0].Context.Source != contract.ContextSourceDeliver ||
			g[0].Context.DeliveryRejection == nil || *g[0].Context.DeliveryRejection != contract.DeliveryRejectionPathExists ||
			g[0].Context.StageRunID == nil || *g[0].Context.StageRunID != d || !jsonEqual(t, optionMap(g[0].Options), failure.options) {
			t.Fatalf("want a failure gate with context {deliver, path_exists, the run} (G-3d), got %+v", g)
		}
	})
	t.Run("decision gate from a blocked result", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		res := w.accept(w.endedOK(r, contract.StageOutcomeBlocked))
		w.mustTask(contract.TaskStateBlocked)
		g := derivedOf[contract.EventPayloadGateOpened](res.out)
		if len(g) != 1 {
			t.Fatalf("want one gate.opened, got %d", len(g))
		}
		d := g[0]
		var ids []string
		for _, o := range d.Options {
			ids = append(ids, string(o.ID)+"="+string(o.Effect))
		}
		if strings.Join(ids, ",") != "ours=resume,theirs=resume,cancel=cancel" {
			t.Fatalf("decision options %v; want the agent's options in order (resume), then cancel", ids)
		}
		if d.Kind != contract.GateKindDecision || d.DefaultOption != "theirs" || d.Deadline != nil ||
			d.Question != "Which repo is meant?" || d.Context.Source != contract.ContextSourceAgentBlocked ||
			d.Context.StageRunID == nil || *d.Context.StageRunID != r || !slices.Equal(actorsOf(d), kinds["decision"].actors) {
			t.Fatalf("decision gate %+v; want the agent's default and question, no deadline, context agent_blocked", d)
		}
	})
	t.Run("decision deadline needs decision_auto_default and a cancel default", func(t *testing.T) {
		g, err := declarationWith(t, func(d map[string]any) { d["decision_auto_default"] = true })
		if err != nil {
			t.Fatal(err)
		}
		env := newEnv(t)
		env.Graph = g
		w := newWorldEnv(t, env)
		r := w.toRunning()
		res := w.accept(w.endedOK(r, contract.StageOutcomeBlocked)) // the agent's default is "theirs", not cancel
		if d := derivedOf[contract.EventPayloadGateOpened](res.out)[0]; d.Deadline != nil {
			t.Fatalf("decision gate with a resume default got a deadline %s (Q3)", *d.Deadline)
		}
	})
}

// TestGateAnswers: who may answer, with what, and what each effect does. Spec: ADR-0002 §3 (blocked rows), §4;
// event.v1 gate_answered and gate_closed; FR-66; R-8 at core level (the system answer at the deadline).
func TestGateAnswers(t *testing.T) {
	decisionWorld := func(t *testing.T) (*world, contract.UUID, contract.GateRecord) {
		w := newWorld(t)
		r := w.toRunning()
		w.accept(w.endedOK(r, contract.StageOutcomeBlocked))
		w.advance(time.Minute)
		return w, r, *w.openGate()
	}
	failureWorld := func(t *testing.T) (*world, contract.UUID, contract.GateRecord) {
		w := newWorld(t)
		r := w.toRunning()
		w.accept(w.endedFail(r, contract.FailureClassInvalidOutput, w.sig(), nil))
		w.advance(time.Minute)
		return w, r, *w.openGate()
	}

	t.Run("resume re-queues at the gate's stage and the claim carries the answer", func(t *testing.T) {
		w, _, g := decisionWorld(t)
		res := w.accept(w.answered(g.ID, "ours", randy))
		w.mustTask(contract.TaskStateQueued)
		if cs := w.task().CurrentStage; cs == nil || *cs != "execute" {
			t.Fatalf("current_stage %v, want execute (the stage whose run opened the gate)", cs)
		}
		closed := derivedOf[contract.EventPayloadGateClosed](res.out)
		if len(closed) != 1 || closed[0].State != contract.EventPayloadGateClosedStateResolved || closed[0].Option == nil ||
			*closed[0].Option != "ours" || closed[0].ByTimeout || closed[0].AnswerEventID == nil || *closed[0].AnswerEventID != res.in.Event.ID {
			t.Fatalf("gate.closed %+v; want resolved, option ours, not by timeout, answer_event_id = the input", closed)
		}
		ch := derivedOf[contract.EventPayloadTaskStateChanged](res.out)
		if len(ch) != 1 || ch[0].Cause != contract.StateCauseGateResolved || ch[0].GateID == nil || *ch[0].GateID != g.ID {
			t.Fatalf("task.state_changed %+v; want cause gate_resolved with the gate", ch)
		}
		rec := w.lastGate()
		if rec.State != contract.GateStateResolved || rec.Answer == nil || rec.Answer.Option != "ours" ||
			rec.Answer.Actor != randy || rec.Answer.EventID != res.in.Event.ID || rec.ClosedAt == nil {
			t.Fatalf("gate record %+v; want resolved with the answer", rec)
		}
		w.advance(time.Second)
		w.reject(w.claimed("deliver"), contract.RejectReasonInvalidTransition)
		c := w.accept(w.claimed("execute"))
		created := derivedOf[contract.EventPayloadStageRunCreated](c.out)
		if len(created) != 1 || created[0].Stage != "execute" || created[0].Attempt != 2 || created[0].Inputs.GateAnswer == nil ||
			created[0].Inputs.GateAnswer.Option != "ours" || created[0].Inputs.GateAnswer.Reason == nil {
			t.Fatalf("stage_run.created %+v; want execute#2 with inputs.gate_answer {ours, reason}", created)
		}
		w.advance(time.Second)
		w.reject(w.answered(g.ID, "ours", randy), contract.RejectReasonGateClosed)
	})
	t.Run("retry of a rejected delivery resumes at deliver", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		w.accept(w.endedOK(d, contract.StageOutcomeRejected))
		w.advance(time.Minute)
		w.accept(w.answered(w.openGate().ID, "retry", dima))
		if cs := w.task().CurrentStage; cs == nil || *cs != "deliver" {
			t.Fatalf("current_stage %v, want deliver", cs)
		}
		c := w.accept(w.claimed("deliver"))
		if created := derivedOf[contract.EventPayloadStageRunCreated](c.out); len(created) != 1 || created[0].Kind != contract.StageKindDeliver || created[0].Attempt != 2 {
			t.Fatalf("want deliver#2, got %+v", created)
		}
	})
	t.Run("cancel effect cancels with the gate as outcome", func(t *testing.T) {
		w, _, g := failureWorld(t)
		res := w.accept(w.answered(g.ID, "cancel", dima))
		w.mustTask(contract.TaskStateCancelled)
		if o := w.task().Outcome; o == nil || o.Code != contract.OutcomeCodeCancelled || o.GateID == nil || *o.GateID != g.ID {
			t.Fatalf("outcome %+v; want cancelled with gate_id", o)
		}
		if ch := derivedOf[contract.EventPayloadTaskStateChanged](res.out); len(ch) != 1 || ch[0].Cause != contract.StateCauseGateResolved {
			t.Fatalf("task.state_changed %+v; want cause gate_resolved", ch)
		}
	})
	t.Run("refusals", func(t *testing.T) {
		w, _, g := failureWorld(t)
		w.reject(w.answered(g.ID, "approve", randy), contract.RejectReasonUnknownOption)
		w.reject(w.answered(g.ID, "retry", agent), contract.RejectReasonNotAllowedActor)
		w.reject(w.answered(g.ID, "retry", contract.Actor{Kind: contract.ActorKindExternal, ID: "x"}), contract.RejectReasonNotAllowedActor)
		w.reject(w.answered(uuid7(nsGateRnd, 7), "retry", randy), contract.RejectReasonUnknownEntity)
		w.reject(w.answered(g.ID, "cancel", system), contract.RejectReasonNotAllowedActor) // before the deadline
		w.now = parseTS(t, *g.Deadline)
		w.reject(w.answered(g.ID, "retry", system), contract.RejectReasonNotAllowedActor) // not the default
		res := w.accept(w.answered(g.ID, "cancel", system))                               // R-8: the default at the deadline
		w.mustTask(contract.TaskStateCancelled)
		if c := derivedOf[contract.EventPayloadGateClosed](res.out); len(c) != 1 || !c[0].ByTimeout {
			t.Fatalf("gate.closed %+v; want by_timeout for the system answer", c)
		}
	})
	t.Run("a decision gate without a deadline never takes a system answer", func(t *testing.T) {
		w, _, g := decisionWorld(t)
		w.advance(1000 * time.Hour)
		w.reject(w.answered(g.ID, "cancel", system), contract.RejectReasonNotAllowedActor)
	})
	t.Run("cancel of a blocked task closes the gate cancelled", func(t *testing.T) {
		w, _, g := decisionWorld(t)
		res := w.accept(w.cancelled())
		c := derivedOf[contract.EventPayloadGateClosed](res.out)
		if len(c) != 1 || c[0].GateID != g.ID || c[0].State != contract.EventPayloadGateClosedStateCancelled || c[0].Option != nil ||
			c[0].ByTimeout || c[0].AnswerEventID != nil {
			t.Fatalf("gate.closed %+v; want cancelled with no option", c)
		}
		if w.lastGate().State != contract.GateStateCancelled {
			t.Fatalf("gate state %s, want cancelled", w.lastGate().State)
		}
	})
}

// TestAdmitAndStartRecordWhatTheyCarry: submit, claim, admit, started and ended store their facts. Spec: ADR-0002 §2
// (task record, enqueue_seq); ADR-0001 §2 (fencing token = admitting seq, G-8), §5; FR-25; FR-34; db.md owner table.
func TestAdmitAndStartRecordWhatTheyCarry(t *testing.T) {
	w := newWorld(t)
	sub := w.submitted()
	w.accept(sub)
	task := w.state.Task
	p := sub.Payload.(contract.EventPayloadTaskSubmitted)
	if task.Record.ID != w.taskID || task.Record.Seq != sub.Event.Seq || task.EnqueueSeq != sub.Event.Seq ||
		task.Record.State != contract.TaskStateQueued || !tsEqual(task.Record.CreatedAt, sub.Event.Ts) ||
		task.Record.Source != randy || !jsonEqual(t, task.Record.Spec, p.Spec) || task.Record.WorkType != p.WorkType ||
		task.Record.SubmitSHA256 != p.SubmitSHA256 {
		t.Fatalf("task record after submit %+v (enqueue_seq %d)", task.Record, task.EnqueueSeq)
	}
	w.accept(w.claimed("execute"))
	r1 := w.last()
	if run := w.run(r1); run.Stage != "execute" || run.Kind != contract.StageKindExecute || run.Attempt != 1 || run.RetryAfter != nil {
		t.Fatalf("first run %+v; want execute#1 waiting with no retry_after", run)
	}
	adm := w.admitted(r1, false)
	res := w.accept(adm)
	if run := w.run(r1); run.RepoLeaseFencingToken != nil || !jsonEqual(t, run.Route, adm.Payload.(contract.EventPayloadStageRunAdmitted).Route) {
		t.Fatalf("admitted without a repo lease: token %v route %+v", run.RepoLeaseFencingToken, run.Route)
	}
	onlyCommand(t, res.out, contract.CommandKindStartJob, r1, "")
	st := w.started(r1, w.newLeaseRef(r1))
	w.accept(st)
	sp := st.Payload.(contract.EventPayloadStageRunStarted)
	run := w.run(r1)
	if run.StartedAt == nil || !tsEqual(*run.StartedAt, st.Event.Ts) || run.Unit == nil || *run.Unit != sp.Unit ||
		run.RunDir == nil || *run.RunDir != sp.RunDir || !jsonEqual(t, run.HostresLease, sp.HostresLease) ||
		!jsonEqual(t, run.WorkspacePath, sp.WorkspacePath) || !jsonEqual(t, run.TempDir, sp.TempDir) ||
		!jsonEqual(t, run.SessionID, sp.SessionID) {
		t.Fatalf("started did not record what Prepare made: %+v", run)
	}
	w.advance(time.Hour)
	end := w.endedOK(r1, contract.StageOutcomeDone)
	w.accept(end)
	run = w.run(r1)
	ep := end.Payload.(contract.EventPayloadStageRunEnded)
	if run.EndedAt == nil || !tsEqual(*run.EndedAt, end.Event.Ts) || run.RunningS != ep.RunningS ||
		run.ResultSchema == nil || *run.ResultSchema != ep.Result.Schema || !jsonEqual(t, run.Result, ep.Result.Body) {
		t.Fatalf("ended did not record the result: %+v", run)
	}

	d1 := w.last()
	w.advance(time.Second)
	adm = w.admitted(d1, true)
	res = w.accept(adm)
	if run := w.run(d1); run.RepoLeaseFencingToken == nil || *run.RepoLeaseFencingToken != adm.Event.Seq {
		t.Fatalf("repo lease fencing token %v, want the admitting event's seq %d (G-8)", run.RepoLeaseFencingToken, adm.Event.Seq)
	}
	job := res.out.Commands[0].Payload.(contract.CommandPayloadStartJob).Job
	if job.FencingToken == nil || *job.FencingToken != adm.Event.Seq || job.Interruptible || job.Kind != contract.StageKindDeliver {
		t.Fatalf("deliver job: fencing %v interruptible %v kind %s", job.FencingToken, job.Interruptible, job.Kind)
	}

	w.advance(time.Second)
	w.accept(w.started(d1, w.newLeaseRef(d1)))
	w.advance(time.Second)
	sig := w.sig()
	fail := w.endedFail(d1, contract.FailureClassUnreconciled, sig, nil)
	w.accept(fail)
	if run := w.run(d1); run.FailureClass == nil || *run.FailureClass != contract.FailureClassUnreconciled ||
		run.FailureSignature == nil || *run.FailureSignature != sig || run.EndedAt == nil {
		t.Fatalf("ended(failed) did not record the failure: %+v", run)
	}
}
