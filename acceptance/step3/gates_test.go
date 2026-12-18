package step3_test

// Gates (gate.v1 x-faro-gate-kinds) and what admit, started and ended record on the run and
// the task.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

type gateKindSpec struct {
	deflt   string
	options map[string]string
}

// gateKindsFromSchema reads the structured table through gateKinds (gate_kinds_schema_test.go).
func gateKindsFromSchema(t *testing.T) map[string]gateKindSpec {
	t.Helper()
	out := map[string]gateKindSpec{}
	for kind, s := range gateKinds(t) {
		spec := gateKindSpec{deflt: s.deflt, options: map[string]string{}}
		for _, o := range s.options {
			spec.options[o.id] = o.effect
		}
		out[kind] = spec
	}
	return out
}

func gateActorIDs(t *testing.T, cfg contract.Config, kind string) []string {
	t.Helper()
	var gates struct {
		AllowedActors map[string][]string `json:"allowed_actors"`
	}
	if err := json.Unmarshal(mustJSON(t, cfg.Gates), &gates); err != nil {
		t.Fatal(err)
	}
	ids := gates.AllowedActors[kind]
	if len(ids) == 0 {
		t.Fatalf("missing configured actors for %s", kind)
	}
	slices.Sort(ids)
	return ids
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
// x-faro-gate-kinds and config, and every gate kind of the contract is covered. A failure gate on a run that is not a
// check stage's offers every failure option but the rebase_resume ones (rebase_retry_test.go covers a check's), and
// one no exhausted edge opened leaves out the edge_resume ones (one_more_traversal_test.go covers an edge's), and one
// no protected partial opened leaves out approve_protected and reject_protected (protected_partial_test.go).
// INV-15
func TestGatesFollowGateKinds(t *testing.T) {
	kinds := gateKindsFromSchema(t)
	for _, k := range schemaEnum(t, "common.v1.json", "$defs", "gate_kind") {
		if _, ok := kinds[k]; !ok {
			t.Errorf("gate kind %s has no x-faro-gate-kinds entry", k)
		}
	}
	failure := kinds["failure"]
	for id, effect := range failure.options {
		if effect == string(contract.GateEffectRebaseResume) || effect == string(contract.GateEffectEdgeResume) || protectedOnly(id) {
			delete(failure.options, id)
		}
	}

	t.Run("failure gate from the ladder", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		res := w.accept(w.endedFail(r, contract.FailureClassAuth, w.sig(), nil))
		g := derivedOf[contract.EventPayloadGateOpened](res.out)[0]
		if !jsonEqual(t, optionMap(g.Options), failure.options) || string(g.DefaultOption) != failure.deflt ||
			!slices.Equal(actorsOf(g), gateActorIDs(t, w.env.Config, "failure")) {
			t.Fatalf("failure gate options %v default %s actors %v; want %v, %s, %v (x-faro-gate-kinds)",
				optionMap(g.Options), g.DefaultOption, actorsOf(g), failure.options, failure.deflt, gateActorIDs(t, w.env.Config, "failure"))
		}
		// R-8: a failure gate waits for an allowed actor; nothing answers it by time.
		if g.Deadline != nil {
			t.Fatalf("failure gate deadline %s, want none", *g.Deadline)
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
			g[0].Context.DeliveryRejection == nil || *g[0].Context.DeliveryRejection != "path_exists" ||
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
			d.Context.StageRunID == nil || *d.Context.StageRunID != r || !slices.Equal(actorsOf(d), gateActorIDs(t, w.env.Config, "decision")) {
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

// TestGateAnswers: who may answer, with what, and what each effect does.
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
		w.accept(w.endedFail(r, contract.FailureClassProtocolError, w.sig(), nil))
		w.advance(time.Minute)
		return w, r, *w.openGate()
	}

	t.Run("resume re-queues at the gate's stage and the claim carries the answer", func(t *testing.T) {
		w, _, g := decisionWorld(t)
		res := w.accept(w.answered(g.ID, "ours", reviewer))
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
			rec.Answer.Actor != reviewer || rec.Answer.EventID != res.in.Event.ID || rec.ClosedAt == nil {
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
		w.reject(w.answered(g.ID, "ours", reviewer), contract.RejectReasonGateClosed)
	})
	t.Run("retry of a rejected delivery resumes at deliver", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		w.accept(w.endedOK(d, contract.StageOutcomeRejected))
		w.advance(time.Minute)
		w.accept(w.answered(w.openGate().ID, "retry", maintainer))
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
		res := w.accept(w.answered(g.ID, "cancel", maintainer))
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
		w.reject(w.answered(g.ID, "approve", reviewer), contract.RejectReasonUnknownOption)
		w.reject(w.answered(g.ID, "retry", agent), contract.RejectReasonNotAllowedActor)
		w.reject(w.answered(g.ID, "retry", contract.Actor{Kind: contract.ActorKindExternal, ID: "x"}), contract.RejectReasonNotAllowedActor)
		w.reject(w.answered(uuid7(nsGateRnd, 7), "retry", reviewer), contract.RejectReasonUnknownEntity)
		w.reject(w.answered(g.ID, "cancel", system), contract.RejectReasonNotAllowedActor)
		// R-8: a failure gate has no deadline, so its default never applies by itself.
		w.advance(1000 * time.Hour)
		w.reject(w.answered(g.ID, "cancel", system), contract.RejectReasonNotAllowedActor)
		w.reject(w.answered(g.ID, "retry", system), contract.RejectReasonNotAllowedActor)
		w.mustTask(contract.TaskStateBlocked)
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

// TestAdmitAndStartRecordWhatTheyCarry: submit, claim, admit, started and ended store their facts.
func TestAdmitAndStartRecordWhatTheyCarry(t *testing.T) {
	w := newWorld(t)
	sub := w.submitted()
	w.accept(sub)
	task := w.state.Task
	p := sub.Payload.(contract.EventPayloadTaskSubmitted)
	if task.Record.ID != w.taskID || task.Record.Seq != sub.Event.Seq || task.EnqueueSeq != sub.Event.Seq ||
		task.Record.State != contract.TaskStateQueued || !tsEqual(task.Record.CreatedAt, sub.Event.Ts) ||
		task.Record.Source != reviewer || !jsonEqual(t, task.Record.Spec, p.Spec) || task.Record.WorkType != p.WorkType ||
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
		run.RunDir == nil || *run.RunDir != sp.RunDir || !jsonEqual(t, run.BrokerRef, sp.BrokerRef) ||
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
