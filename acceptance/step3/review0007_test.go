package step3_test

// Amendment 3e (brief plan/f3-03e-acceptance-amend.md, review 0007): tests for the five numbered rules of the README.
// The review's findings (R3-n) are examples of each rule, not its whole extent; the oracle (oracle_test.go) carries
// the general form of rules 3, 4 and 5 into every other test.

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
)

// ---------------------------------------------------------------- builders that can disagree with themselves

// endedWith is a successful end whose result schema, routing key and body are chosen independently (R3-4).
func (w *world) endedWith(run contract.UUID, schema contract.OutputContract, key contract.StageOutcome, body map[string]any) task.Input {
	p := contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateSucceeded, RunningS: 300,
		Invocations: []contract.Invocation{},
		Result:      &contract.EventPayloadStageRunEndedResult{Schema: schema, RoutingKey: key, Body: body}}
	return byCommand(w.in(contract.EventKindStageRunEnded, ptr(run), worker, p), w.startJob[run])
}

// blockedBody is a blocked research result with the given question.
func blockedBody(text string, deflt string, options ...[2]string) map[string]any {
	body := researchBody(false)
	body["status"] = "blocked"
	var opts []any
	for _, o := range options {
		opts = append(opts, map[string]any{"id": o[0], "label": o[1]})
	}
	body["question"] = map[string]any{"text": text, "default_option": deflt, "options": opts}
	return body
}

func (w *world) admittedRoute(run contract.UUID, route *contract.Route) task.Input {
	in := w.admitted(run, false)
	p := in.Payload.(contract.EventPayloadStageRunAdmitted)
	p.Route = route
	in.Payload = p
	return in
}

func (w *world) answeredExt(gate contract.UUID, option contract.Key, actor contract.Actor, ext *int) task.Input {
	in := w.answered(gate, option, actor)
	p := in.Payload.(contract.EventPayloadGateAnswered)
	p.ExtendBudgetS = ext
	in.Payload = p
	return in
}

// observedView is lease_observed for the run's lease with an explicit end reason.
func (w *world) observedView(run contract.UUID, state contract.HostresLeaseState, end *contract.HostresEndReason) task.Input {
	gen, rev := w.nextRev(run)
	in := w.observed(run, gen, rev, state)
	p := in.Payload.(contract.EventPayloadStageRunLeaseObserved)
	p.Lease.EndReason = end
	in.Payload = p
	return in
}

func refFor(w *world, run, lease contract.UUID) *contract.HostresLeaseRef {
	return &contract.HostresLeaseRef{SessionID: uuid7(nsSession, 1), RequestID: string(w.startJob[run]), LeaseID: lease, Seq: 4999}
}

// mustInvalidOutputPath: the report ended the run failed(invalid_output), stored no result, closed the run's commands,
// and the ladder opened a failure gate at once (README rule 1).
func mustInvalidOutputPath(t *testing.T, w *world, r result, run contract.UUID) {
	t.Helper()
	rec := w.run(run)
	if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassInvalidOutput ||
		rec.Result != nil || rec.RoutingKey != nil {
		t.Fatalf("run %s#%d = %s (class %v, result %v, key %v); want failed(invalid_output) with no stored result",
			rec.Stage, rec.Attempt, rec.State, rec.FailureClass, rec.Result != nil, rec.RoutingKey)
	}
	if r.out.CloseRun == nil || r.out.CloseRun.StageRunID != run {
		t.Fatalf("the failed run's commands are not closed (CloseRun %+v)", r.out.CloseRun)
	}
	opened := derivedOf[contract.EventPayloadGateOpened](r.out)
	if len(opened) != 1 || opened[0].Kind != contract.GateKindFailure || opened[0].Context.Source != contract.ContextSourceRetryLadder ||
		opened[0].Context.FailureClass == nil || *opened[0].Context.FailureClass != contract.FailureClassInvalidOutput ||
		opened[0].Context.StageRunID == nil || *opened[0].Context.StageRunID != run ||
		len(derivedOf[contract.EventPayloadStageRunCreated](r.out)) != 0 {
		t.Fatalf("want one failure gate {retry_ladder, invalid_output, the run} and no successor, got %s", describe(r.in, r.out))
	}
	w.mustTask(contract.TaskStateBlocked)
}

// ---------------------------------------------------------------- rule 1: everything core emits satisfies its contract

// TestRule1ResultMatchesStageContractAndRoutingKey — R3-4: the result schema must be the stage's output contract, the
// routing key one the stage produces, and the body's typed status the routing key; otherwise the run takes the
// invalid_output path, also under a recorded cancel (which still wins for the task).
func TestRule1ResultMatchesStageContractAndRoutingKey(t *testing.T) {
	research, delivery := contract.OutputContractFaroResultResearchV1, contract.OutputContractFaroDeliveryV1
	cases := []struct {
		name    string
		deliver bool
		schema  contract.OutputContract
		key     contract.StageOutcome
		body    map[string]any
	}{
		{"execute: key done, body blocked", false, research, contract.StageOutcomeDone, researchBody(true)},
		{"execute: key blocked, body done", false, research, contract.StageOutcomeBlocked, researchBody(false)},
		{"execute: delivery schema", false, delivery, contract.StageOutcomeDelivered, deliveryBody("")},
		{"execute: delivery schema, research key and body", false, delivery, contract.StageOutcomeDone, researchBody(false)},
		{"deliver: key delivered, body rejected", true, delivery, contract.StageOutcomeDelivered, deliveryBody(contract.DeliveryRejectionPathExists)},
		{"deliver: key rejected, body delivered", true, delivery, contract.StageOutcomeRejected, deliveryBody("")},
		{"deliver: research schema", true, research, contract.StageOutcomeDone, researchBody(false)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			var run contract.UUID
			if c.deliver {
				_, run = w.toDeliverRunning()
			} else {
				run = w.toRunning()
			}
			res := w.accept(w.endedWith(run, c.schema, c.key, c.body))
			mustInvalidOutputPath(t, w, res, run)
		})
	}
	t.Run("a recorded cancel still wins", func(t *testing.T) {
		w := newWorld(t)
		run := w.toRunning()
		w.accept(w.cancelled())
		res := w.accept(w.endedWith(run, research, contract.StageOutcomeDone, researchBody(true)))
		if rec := w.run(run); rec.State != contract.StageRunStateFailed || rec.FailureClass == nil ||
			*rec.FailureClass != contract.FailureClassInvalidOutput || rec.Result != nil {
			t.Fatalf("run %+v; want failed(invalid_output)", rec)
		}
		w.mustTask(contract.TaskStateCancelled)
		noSuccessor(t, res.out)
	})
}

// TestRule1DecisionGateFitsTheContract — R3-10: a blocked result whose question cannot become a valid gate.v1 record
// (label 1..200, option id 1..64, question 1..4000, default among the options, ids unique) takes the invalid_output
// path; at the boundary the gate carries the values unchanged (the oracle validates the record).
func TestRule1DecisionGateFitsTheContract(t *testing.T) {
	label200, id64, text4000 := strings.Repeat("l", 200), strings.Repeat("i", 64), strings.Repeat("q", 4000)
	t.Run("boundary values pass through", func(t *testing.T) {
		w := newWorld(t)
		run := w.toRunning()
		res := w.accept(w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeBlocked,
			blockedBody(text4000, id64, [2]string{id64, label200}, [2]string{"b", "B"})))
		g := derivedOf[contract.EventPayloadGateOpened](res.out)
		if len(g) != 1 || g[0].Question != text4000 || g[0].DefaultOption != contract.Key(id64) ||
			g[0].Options[0].ID != contract.Key(id64) || string(g[0].Options[0].Label) != label200 {
			t.Fatalf("decision gate does not carry the boundary values: %s", describe(res.in, res.out))
		}
	})
	bad := map[string]map[string]any{
		"label of 201":          blockedBody("Which?", "a", [2]string{"a", label200 + "l"}),
		"empty label":           blockedBody("Which?", "a", [2]string{"a", ""}),
		"option id of 65":       blockedBody("Which?", id64+"i", [2]string{id64 + "i", "A"}),
		"empty option id":       blockedBody("Which?", "", [2]string{"", "A"}),
		"question of 4001":      blockedBody(text4000+"q", "a", [2]string{"a", "A"}),
		"empty question":        blockedBody("", "a", [2]string{"a", "A"}),
		"default not an option": blockedBody("Which?", "z", [2]string{"a", "A"}),
		"duplicate option ids":  blockedBody("Which?", "a", [2]string{"a", "A"}, [2]string{"a", "B"}),
		"blocked with no question": func() map[string]any {
			b := researchBody(false)
			b["status"] = "blocked"
			return b
		}(),
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			res := w.accept(w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeBlocked, body))
			mustInvalidOutputPath(t, w, res, run)
		})
	}
}

// TestRule1LimitWithoutResetIsAProtocolFailure — R3-5: a limit failure without resets_at cannot wait for its account,
// so it counts as protocol_error: stored so, and a failure gate opens at once with no retry.
func TestRule1LimitWithoutResetIsAProtocolFailure(t *testing.T) {
	w := newWorld(t)
	run := w.toRunning()
	sig := w.sig()
	res := w.accept(w.endedFail(run, contract.FailureClassLimit, sig, nil))
	mustFailureGate(t, w, res, run, contract.FailureClassProtocolError, sig)
	if c := w.run(run).FailureClass; c == nil || *c != contract.FailureClassProtocolError {
		t.Fatalf("stored failure_class %v, want protocol_error", c)
	}
}

// maxTimestamp is the last second the contract's timestamp allows (common.v1: years 0001..9999).
var maxTimestamp = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)

// TestRule1TimestampArithmeticFailsClosed — R3-14: a computed deadline or retry_after outside the contract's range,
// or an overflow on the way, is an error with a zero Output (NFR-4); it is never wrapped, clamped or stored.
func TestRule1TimestampArithmeticFailsClosed(t *testing.T) {
	gate := func(secs int) result {
		env := newEnv(t)
		env.Config.Gates.DeadlineS.Failure = secs
		w := newWorldEnv(t, env)
		run := w.toRunning()
		return w.try(w.endedFail(run, contract.FailureClassAuth, w.sig(), nil))
	}
	retry := func(secs int) result {
		env := newEnv(t)
		env.Config.Retry.TransientBackoffS = []int{secs, 300}
		w := newWorldEnv(t, env)
		run := w.toRunning()
		return w.try(w.endedFail(run, contract.FailureClassTransient, w.sig(), nil))
	}
	for name, apply := range map[string]func(int) result{"gate deadline": gate, "retry_after": retry} {
		t.Run(name, func(t *testing.T) {
			w0 := newWorld(t)
			w0.toRunning()
			room := int(maxTimestamp.Unix() - w0.now.Unix()) // the input of the failure is at w0.now
			for _, secs := range []int{math.MaxInt64, math.MaxInt64 / 2, room + 1} {
				if r := apply(secs); r.err == nil {
					t.Errorf("%d s: accepted (%s); want an error (outside the timestamp range)", secs, describe(r.in, r.out))
				}
			}
			r := apply(room)
			if r.err != nil {
				t.Fatalf("%d s (exactly the last valid second): %v", room, r.err)
			}
			var got *contract.Timestamp
			if g := derivedOf[contract.EventPayloadGateOpened](r.out); len(g) == 1 {
				got = g[0].Deadline
			} else if c := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(c) == 1 {
				got = c[0].RetryAfter
			}
			if got == nil || !parseTS(t, *got).Equal(maxTimestamp) {
				t.Fatalf("computed time %v, want %s", got, ts(maxTimestamp))
			}
		})
	}
}

// extendOptions are the failure-gate options whose x-faro-gate-kinds entry needs extend_budget_s.
func extendOptions(t *testing.T) map[string]bool {
	t.Helper()
	opts, _ := dig(schemaJSON(t, "gate.v1.json"), "x-faro-gate-kinds", "failure", "options").(map[string]any)
	out := map[string]bool{}
	for id, o := range opts {
		if note, _ := dig(o, "note").(string); strings.Contains(note, "extend_budget_s") {
			out[id] = true
		}
	}
	if len(out) == 0 {
		t.Fatal("x-faro-gate-kinds names no option that needs extend_budget_s")
	}
	return out
}

// TestRule1GateAnswerPairsOptionAndValue — R3-9: extend_budget_s comes with exactly the options x-faro-gate-kinds says
// need it; a missing or a stray value is refused (schema_invalid) and the gate stays open.
func TestRule1GateAnswerPairsOptionAndValue(t *testing.T) {
	needs := extendOptions(t)
	for _, option := range []contract.Key{"cancel", "retry", "extend_budget"} {
		for _, ext := range []*int{nil, ptr(1800)} {
			w := newWorld(t)
			run := w.toRunning()
			w.accept(w.endedFail(run, contract.FailureClassInvalidOutput, w.sig(), nil))
			g := w.openGate()
			w.advance(time.Minute)
			in := w.answeredExt(g.ID, option, randy, ext)
			if needs[string(option)] == (ext != nil) {
				w.accept(in)
				continue
			}
			w.reject(in, contract.RejectReasonSchemaInvalid)
			if w.openGate() == nil {
				t.Fatalf("%s with extend_budget_s %v closed the gate", option, ext)
			}
		}
	}
	w := newWorld(t)
	run := w.toRunning()
	w.accept(w.endedOK(run, contract.StageOutcomeBlocked))
	w.reject(w.answeredExt(w.openGate().ID, "ours", randy, ptr(1800)), contract.RejectReasonSchemaInvalid)
}

// ---------------------------------------------------------------- rule 2: a run's identity is fixed once observed

// TestRule2DeliverTakesItsRepoLease — R3-1: a vault deliver is admitted only with its repo lease, fenced by the
// admitting seq; the unfenced admit is refused and leaves the run waiting.
func TestRule2DeliverTakesItsRepoLease(t *testing.T) {
	w := newWorld(t)
	r1 := w.toRunning()
	w.accept(w.endedOK(r1, contract.StageOutcomeDone))
	d1 := w.last()
	w.advance(time.Second)
	w.reject(w.admitted(d1, false), contract.RejectReasonInvalidTransition)
	if w.run(d1).State != contract.StageRunStateWaiting {
		t.Fatal("the refused admit moved the deliver")
	}
	in := w.admitted(d1, true)
	res := w.accept(in)
	job := res.out.Commands[0].Payload.(contract.CommandPayloadStartJob).Job
	if tok := w.run(d1).RepoLeaseFencingToken; tok == nil || *tok != in.Event.Seq || job.FencingToken == nil || *job.FencingToken != in.Event.Seq {
		t.Fatalf("fencing token run %v job %v; want the admitting seq %d (G-8)", tok, job.FencingToken, in.Event.Seq)
	}
}

// TestRule2LeaseIdentityIsFixed — R3-2: once a run has an observed view or a recorded ref, stage_run.started must
// name that lease; a different lease or null is refused (invalid_transition).
func TestRule2LeaseIdentityIsFixed(t *testing.T) {
	for _, viaStop := range []bool{false, true} {
		w := newWorld(t)
		w.accept(w.submitted())
		w.accept(w.claimed("execute"))
		r1 := w.last()
		w.accept(w.admitted(r1, false))
		w.leases++
		a := uuid7(nsLease, w.leases)
		w.accept(w.observedLease(r1, a, 0, 3, contract.HostresLeaseStateGranted))
		started := w.started
		if viaStop {
			w.accept(w.cancelled())
			started = w.startedByStop
		}
		w.advance(time.Second)
		w.reject(started(r1, w.newLeaseRef(r1)), contract.RejectReasonInvalidTransition)
		w.reject(started(r1, nil), contract.RejectReasonInvalidTransition)
		w.accept(started(r1, refFor(w, r1, a)))
		if ref := w.run(r1).HostresLease; ref == nil || ref.LeaseID != a {
			t.Fatalf("via stop %v: recorded ref %+v, want lease %s", viaStop, ref, a)
		}
		w.leases++
		w.reject(w.observedLease(r1, uuid7(nsLease, w.leases), 0, 9, contract.HostresLeaseStateGranted), contract.RejectReasonStaleRun)
	}
}

// TestRule2RetryKeepsItsRoute — R3-6: a ladder retry of limit or transient, and any run that resumes a session, is
// admitted only with its predecessor's route (cli, model, effort, account); another route or none is refused.
func TestRule2RetryKeepsItsRoute(t *testing.T) {
	base := contract.Route{CLI: contract.CLIClaude, Model: "claude-opus-5-5", Effort: contract.EffortHigh,
		AccountID: "claude-max", Source: contract.RouteSourceRoutingTable}
	changed := map[string]*contract.Route{"no route": nil}
	for name, edit := range map[string]func(r *contract.Route){
		"other account": func(r *contract.Route) { r.AccountID = "claude-team" },
		"other model":   func(r *contract.Route) { r.Model = "claude-sonnet-5-5" },
		"other effort":  func(r *contract.Route) { r.Effort = contract.EffortLow },
	} {
		r := base
		edit(&r)
		changed[name] = &r
	}
	same := base
	same.Source = contract.RouteSourceResume
	for _, class := range []contract.FailureClass{contract.FailureClassLimit, contract.FailureClassTransient, contract.FailureClassLost} {
		t.Run(string(class), func(t *testing.T) {
			w := newWorld(t)
			r1 := w.toRunning()
			var reset *time.Time
			if class == contract.FailureClassLimit {
				reset = ptr(w.now.Add(time.Hour))
			}
			w.accept(w.endedFail(r1, class, w.sig(), reset))
			r2 := w.last()
			w.advance(2 * time.Hour) // past any backoff
			for name, route := range changed {
				b := w.clone()
				if r := b.try(b.admittedRoute(r2, route)); r.err != nil || rejection(r.out) == nil ||
					rejection(r.out).ReasonCode != contract.RejectReasonInvalidTransition {
					t.Errorf("%s: admit with %s: %s (err %v); want invalid_transition", class, name, describe(r.in, r.out), r.err)
				}
			}
			w.accept(w.admittedRoute(r2, &same))
		})
	}
}

// ---------------------------------------------------------------- rule 3: intents and own actions settle

// TestRule3ConsumedIntentIsCleared — R3-7: the end that applies pending_intent = cancel clears it.
func TestRule3ConsumedIntentIsCleared(t *testing.T) {
	for _, ok := range []bool{true, false} {
		w := newWorld(t)
		_, d1 := w.toDeliverRunning()
		w.accept(w.cancelled())
		if w.task().PendingIntent == nil {
			t.Fatal("no pending intent recorded")
		}
		if ok {
			w.accept(w.endedOK(d1, contract.StageOutcomeDelivered))
		} else {
			w.accept(w.endedFail(d1, contract.FailureClassLost, w.sig(), nil))
		}
		w.mustTask(contract.TaskStateCancelled)
		if pi := w.task().PendingIntent; pi != nil {
			t.Fatalf("pending_intent %s stays on the cancelled task", *pi)
		}
	}
}

// TestRule3OwnReleaseDoesNotStop — R3-3: a view that left granted by faro's own release (end_reason client_release)
// settles the projection without a stop; a genuine loss still stops the run with one stop_job.
func TestRule3OwnReleaseDoesNotStop(t *testing.T) {
	own := ptr(contract.HostresEndReasonClientRelease)
	cases := []struct {
		state contract.HostresLeaseState
		end   *contract.HostresEndReason
		stops bool
	}{
		{contract.HostresLeaseStateReleased, own, false},
		{contract.HostresLeaseStateDraining, own, false},
		{contract.HostresLeaseStateGranted, nil, false},
		{contract.HostresLeaseStateExpired, ptr(contract.HostresEndReasonSessionExpired), true},
		{contract.HostresLeaseStateDraining, ptr(contract.HostresEndReasonSessionExpired), true},
		{contract.HostresLeaseStateRevoked, ptr(contract.HostresEndReasonOperatorRevoke), true},
		{contract.HostresLeaseStateUnknown, nil, true},
	}
	for _, c := range cases {
		w := newWorld(t)
		r1 := w.toRunning()
		res := w.accept(w.observedView(r1, c.state, c.end))
		if l := w.run(r1).Lease; l == nil || l.State != c.state {
			t.Fatalf("%s: view not stored", c.state)
		}
		if c.stops {
			w.mustRun(r1, contract.StageRunStateStopping, causeLost)
			onlyCommand(t, res.out, contract.CommandKindStopJob, r1, contract.StopCauseLeaseLost)
			continue
		}
		w.mustRun(r1, contract.StageRunStateRunning, nil)
		noCommands(t, res.out)
		w.advance(time.Second)
		e := w.accept(w.endedOK(r1, contract.StageOutcomeDone))
		if len(derivedOf[contract.EventPayloadStageRunCreated](e.out)) != 1 {
			t.Fatalf("%s(%v): the run did not complete normally after faro's own release", c.state, c.end)
		}
	}
}

// ---------------------------------------------------------------- rule 4: inputs validated, outputs never alias

// TestRule4NestedEnumsFailClosed — R3-12: an unknown value of any enum anywhere in the stored state (not only the
// lifecycle states) is an error with exactly task.Output{} (checked by the oracle), whatever the input.
func TestRule4NestedEnumsFailClosed(t *testing.T) {
	byName := map[string]fixture{}
	for _, f := range fixtures() {
		byName[f.name] = f
	}
	mutations := []struct {
		fixture string
		what    string
		edit    func(s *task.State)
	}{
		{"exec-retry-waiting", "run failure_class", func(s *task.State) { s.Runs[0].Record.FailureClass = ptr(contract.FailureClass("future_class")) }},
		{"blocked-failure", "gate option effect", func(s *task.State) { s.Gates[0].Options[1].Effect = "explode" }},
		{"blocked-failure", "gate allowed actor", func(s *task.State) { s.Gates[0].AllowedActors[0] = "robot" }},
		{"blocked-failure", "gate context source", func(s *task.State) { s.Gates[0].Context.Source = "oracle" }},
		{"blocked-failure", "gate context failure_class", func(s *task.State) {
			s.Gates[0].Context.FailureClass = ptr(contract.FailureClass("future_class"))
		}},
		{"blocked-failure", "gate kind", func(s *task.State) { s.Gates[0].Kind = "approval" }},
		{"queued", "task tier", func(s *task.State) { s.Task.Record.Spec.Tier = "XL" }},
		{"queued", "task priority_class", func(s *task.State) { s.Task.Record.Spec.PriorityClass = "p9" }},
		{"queued", "task source actor", func(s *task.State) { s.Task.Record.Source.Kind = "robot" }},
		{"queued", "task repo kind", func(s *task.State) { s.Task.Record.Spec.Repos[0].Kind = "mirror" }},
		{"exec-stopping-cancel", "run stop_cause", func(s *task.State) { s.Runs[0].Record.StopCause = ptr(contract.StopCause("panic")) }},
		{"deliver-waiting", "run routing_key", func(s *task.State) { s.Runs[0].Record.RoutingKey = ptr(contract.StageOutcome("maybe")) }},
		{"deliver-waiting", "run result_schema", func(s *task.State) {
			s.Runs[0].Record.ResultSchema = ptr(contract.OutputContract("faro/other.v1"))
		}},
		{"exec-stopping-lost", "lease state", func(s *task.State) { s.Runs[0].Record.Lease.State = "melted" }},
		{"exec-stopping-lost", "lease end_reason", func(s *task.State) {
			s.Runs[0].Record.Lease.EndReason = ptr(contract.HostresEndReason("gremlins"))
		}},
		{"exec-running", "route effort", func(s *task.State) { s.Runs[0].Record.Route.Effort = "ludicrous" }},
		{"exec-running", "route cli", func(s *task.State) { s.Runs[0].Record.Route.CLI = "gemini" }},
		{"exec-running", "run kind", func(s *task.State) { s.Runs[0].Record.Kind = "review" }},
		{"deliver-pending-cancel", "pending_intent", func(s *task.State) { s.Task.Record.PendingIntent = ptr(contract.PendingIntent("pause")) }},
		{"done", "outcome code", func(s *task.State) { s.Task.Record.Outcome.Code = "abandoned" }},
	}
	for _, m := range mutations {
		t.Run(m.what, func(t *testing.T) {
			f, ok := byName[m.fixture]
			if !ok {
				t.Fatalf("no fixture %s", m.fixture)
			}
			w := newWorld(t)
			f.build(w)
			m.edit(&w.state)
			inputs := []task.Input{w.cancelled()}
			if len(w.state.Runs) > 0 {
				last := w.last()
				gen, rev := w.nextRev(last)
				inputs = append(inputs, w.observedLease(last, w.leaseOf(last), gen, rev, contract.HostresLeaseStateGranted))
			}
			for _, in := range inputs {
				if r := w.try(in); r.err == nil {
					t.Errorf("%s with an unknown %s: no error (%s)", in.Event.Kind, m.what, describe(r.in, r.out))
				}
			}
		})
	}
}

// TestRule4ReturnedValuesDoNotAliasInputs — R3-8: changing a measured lease view's nullable usage counters in the
// returned state, after Apply, changes neither the input observation nor the input state; the same for the next
// transition, whose input state holds that view. (The oracle runs the general form on every transition.)
func TestRule4ReturnedValuesDoNotAliasInputs(t *testing.T) {
	w := newWorld(t)
	r1 := w.toRunning()
	in := w.observed(r1, 0, 5, contract.HostresLeaseStateExpired)
	if in.Payload.(contract.EventPayloadStageRunLeaseObserved).Lease.Usage == nil {
		t.Fatal("the view carries no usage; the test proves nothing")
	}
	s := cloneState(t, w.state)
	inBefore, sBefore := mustJSON(t, in), mustJSON(t, s)
	out, err := task.Apply(s, in, w.env, newIDs(nsDerived))
	if err != nil {
		t.Fatal(err)
	}
	usage := func(o task.Output) any { return &o.State.Runs[0].Record.Lease.Usage }
	scribbleUsage(t, usage(out))
	if !bytes.Equal(mustJSON(t, in), inBefore) || !bytes.Equal(mustJSON(t, s), sBefore) {
		t.Fatal("the returned usage counters alias the input observation or state")
	}
	s2 := out.State // a state that holds the stored view, as the engine would pass it next
	s2 = cloneState(t, s2)
	s2Before := mustJSON(t, s2)
	out2, err := task.Apply(s2, w.cancelled(), w.env, newIDs(nsDerived+1))
	if err != nil {
		t.Fatal(err)
	}
	scribbleUsage(t, usage(out2))
	if !bytes.Equal(mustJSON(t, s2), s2Before) {
		t.Fatal("the usage counters returned by the next transition alias its input state")
	}
}

func scribbleUsage(t *testing.T, p any) {
	t.Helper()
	b := mustJSON(t, p)
	scribble(reflect.ValueOf(p).Elem(), 0)
	if bytes.Equal(mustJSON(t, p), b) {
		t.Fatal("scribble changed nothing; the test proves nothing")
	}
}

// ---------------------------------------------------------------- rule 5: spec is data

// TestRule5DecisionGateFromGateKinds — R3-11 (second half): a decision gate's agent options take the effect of the
// "<agent option ids>" entry, its fixed options and actors and default come from x-faro-gate-kinds.decision.
func TestRule5DecisionGateFromGateKinds(t *testing.T) {
	spec, _ := dig(schemaJSON(t, "gate.v1.json"), "x-faro-gate-kinds", "decision").(map[string]any)
	opts, _ := spec["options"].(map[string]any)
	agentEffect := ""
	fixed := map[string]string{}
	for id, o := range opts {
		eff, _ := dig(o, "effect").(string)
		if strings.HasPrefix(id, "<") {
			agentEffect = eff
		} else {
			fixed[id] = eff
		}
	}
	w := newWorld(t)
	run := w.toRunning()
	res := w.accept(w.endedOK(run, contract.StageOutcomeBlocked))
	g := derivedOf[contract.EventPayloadGateOpened](res.out)[0]
	gotFixed := map[string]string{}
	var agentIDs []string
	for _, o := range g.Options {
		if _, isFixed := fixed[string(o.ID)]; isFixed {
			gotFixed[string(o.ID)] = string(o.Effect)
			continue
		}
		agentIDs = append(agentIDs, string(o.ID))
		if string(o.Effect) != agentEffect {
			t.Errorf("agent option %s has effect %s; x-faro-gate-kinds gives %s", o.ID, o.Effect, agentEffect)
		}
	}
	if !jsonEqual(t, gotFixed, fixed) || strings.Join(agentIDs, ",") != "ours,theirs" {
		t.Errorf("fixed options %v (want %v), agent options %v (want ours,theirs in order)", gotFixed, fixed, agentIDs)
	}
	if spec["default"] != "<agent default>" || g.DefaultOption != "theirs" {
		t.Errorf("default %s; x-faro-gate-kinds says %v", g.DefaultOption, spec["default"])
	}
}

// TestRule5GateKindTableIsGenerated — R3-11, ADR-0002 §4 ("generated into the Go table"): a generated Go file holds
// the x-faro-gate-kinds table, and no hand-written core file spells a gate option id or effect as a string literal.
func TestRule5GateKindTableIsGenerated(t *testing.T) {
	kinds, _ := schemaJSON(t, "gate.v1.json")["x-faro-gate-kinds"].(map[string]any)
	words := map[string]bool{}
	for _, k := range kinds {
		for id, o := range dig(k, "options").(map[string]any) {
			if !strings.HasPrefix(id, "<") {
				words[id] = true
			}
			if e, _ := dig(o, "effect").(string); e != "" {
				words[e] = true
			}
		}
	}
	generated := false
	for _, dir := range []string{"contract", "core/task", "core/graph", "core"} {
		entries, err := os.ReadDir(filepath.Join(repoRoot, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(repoRoot, dir, e.Name())
			src := readFile(t, path)
			isGen := bytes.HasPrefix(src, []byte("// Code generated"))
			if isGen && bytes.Contains(src, []byte("x-faro-gate-kinds")) {
				generated = true
			}
			if isGen || dir == "contract" {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, err := strconv.Unquote(lit.Value); err == nil && words[s] {
						t.Errorf("%s/%s spells the gate option or effect %q by hand; take it from the generated table", dir, e.Name(), s)
					}
				}
				return true
			})
		}
	}
	if !generated {
		t.Error("no generated Go file (\"// Code generated\") under contract/ or core/ holds the x-faro-gate-kinds table")
	}
}

// TestRule5GateEdgeNeedsItsContext — R3-11: a gate edge is loadable only from an outcome that carries what its kind
// needs: decision ⇐ (result.research.v1, blocked) [the agent's question]; failure ⇐ (delivery.v1, rejected) [the
// delivery rejection]. Both the loader and graph.New refuse the other pairings.
func TestRule5GateEdgeNeedsItsContext(t *testing.T) {
	setTarget := func(from, on, gate string) func(d map[string]any) {
		return func(d map[string]any) {
			for _, e := range d["edges"].([]any) {
				em := e.(map[string]any)
				if em["from"] == from && em["on"] == on {
					em["to"] = map[string]any{"stage": nil, "gate": gate, "end": nil}
				}
			}
		}
	}
	for name, edit := range map[string]func(d map[string]any){
		"execute/blocked → failure":   setTarget("execute", "blocked", "failure"),
		"deliver/rejected → decision": setTarget("deliver", "rejected", "decision"),
	} {
		g, err := declarationWith(t, edit)
		if err == nil || g != nil {
			t.Errorf("%s: the loader accepts it", name)
		}
		var d map[string]any
		if err := json.Unmarshal(researchBytes(t), &d); err != nil {
			t.Fatal(err)
		}
		edit(d)
		decl := decodeAs[contract.WorkType](t, "faro/work-type.v1", mustJSON(t, d))
		if _, err := graph.New(decl); err == nil {
			t.Errorf("%s: graph.New accepts it", name)
		}
	}
}

// TestRule5ContentHashIsJCS — R3-13: the declaration hash is SHA-256 over RFC 8785 (JCS). Known answers computed
// independently (sorted members, no whitespace, ES6 numbers): research.json as committed, and with version 1000000,
// spelled 1000000 or 1000000.0 (JCS serialises both as 1000000).
func TestRule5ContentHashIsJCS(t *testing.T) {
	const (
		researchJCS = "acedd0cf9ca9ce42b9f926ce03c3b61b803349cb3b69fea21f4a0d737d468d79"
		millionJCS  = "a60432df655f7b4c9093f1e282be81907ad63c6f3981e0ee12027f986860d653"
	)
	if got := loadResearch(t).Ref.SHA256; got != researchJCS {
		t.Errorf("research.json sha256 %s, want %s (RFC 8785)", got, researchJCS)
	}
	src := researchBytes(t)
	if !bytes.Contains(src, []byte(`"version": 1,`)) {
		t.Fatal("research.json changed layout; update the test")
	}
	for _, spelling := range []string{"1000000", "1000000.0", "1e6", "1000000.000"} {
		b := bytes.Replace(src, []byte(`"version": 1,`), []byte(`"version": `+spelling+`,`), 1)
		decls, err := worktype.Load(map[string][]byte{"research.json": b})
		if err != nil {
			t.Fatalf("version %s: %v", spelling, err)
		}
		if got := decls[0].Ref.SHA256; got != millionJCS {
			t.Errorf("version %s: sha256 %s, want %s (JCS writes 1000000)", spelling, got, millionJCS)
		}
	}
}

// TestRule5LoaderDiagnosticsAreStable — R3-16: a file with two independent errors reports the one first in
// (instance path, keyword) order, the same on every load.
func TestRule5LoaderDiagnosticsAreStable(t *testing.T) {
	src := researchBytes(t)
	b := bytes.Replace(src, []byte(`"decision_auto_default": false`), []byte(`"decision_auto_default": "no"`), 1)
	b = bytes.Replace(b, []byte(`"resource_profile": "light"`), []byte(`"resource_profile": "heavy"`), 1)
	if bytes.Equal(b, src) || bytes.Count(b, []byte(`"no"`)) != 1 || !bytes.Contains(b, []byte("heavy")) {
		t.Fatal("research.json changed layout; update the test")
	}
	var first string
	for i := 0; i < 50; i++ {
		_, err := worktype.Load(map[string][]byte{"research.json": b})
		if err == nil {
			t.Fatal("Load accepts a declaration with two schema errors")
		}
		if i == 0 {
			first = err.Error()
			continue
		}
		if err.Error() != first {
			t.Fatalf("load %d reports %q, load 0 reported %q", i, err.Error(), first)
		}
	}
	if !strings.Contains(first, "/decision_auto_default") || strings.Contains(first, "/stages/") {
		t.Errorf("diagnostic %q; want the error at /decision_auto_default, first in (instance path, keyword) order", first)
	}
}

// TestRule5SettleRuleCases — R3-15: the oracle derives the settle result from the before-state and the input; these
// steps make sure it meets a higher healthy view, a replay, an older view, a new generation and a frozen terminal view.
func TestRule5SettleRuleCases(t *testing.T) {
	w := newWorld(t)
	r1 := w.toRunning()
	lease := w.leaseOf(r1)
	steps := []struct {
		gen, rev int
		state    contract.HostresLeaseState
	}{
		{0, 2, contract.HostresLeaseStateGranted}, // stored
		{0, 5, contract.HostresLeaseStateGranted}, // higher healthy: stored, no stop
		{0, 5, contract.HostresLeaseStateGranted}, // replay: ignored
		{0, 4, contract.HostresLeaseStateGranted}, // older: ignored
		{1, 1, contract.HostresLeaseStateGranted}, // new generation, lower rev: stored
	}
	for _, s := range steps {
		w.advance(time.Second)
		w.accept(w.observedLease(r1, lease, s.gen, s.rev, s.state))
		w.mustRun(r1, contract.StageRunStateRunning, nil)
	}
	if l := w.run(r1).Lease; l.Rev != 1 || w.runGen(r1) != 1 {
		t.Fatalf("stored rev %d gen %d, want rev 1 gen 1", l.Rev, w.runGen(r1))
	}
	w.accept(w.endedOK(r1, contract.StageOutcomeDone))
	w.accept(w.observedLease(r1, lease, 1, 2, contract.HostresLeaseStateReleased))
	frozen := mustJSON(t, w.run(r1).Lease)
	w.accept(w.observedLease(r1, lease, 2, 9, contract.HostresLeaseStateGranted))
	if !bytes.Equal(mustJSON(t, w.run(r1).Lease), frozen) {
		t.Fatal("a terminal run's terminal view changed")
	}
	if w.runGen(r1) != 1 {
		t.Fatal("the frozen view's generation changed")
	}
}
