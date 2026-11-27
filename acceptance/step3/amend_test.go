package step3_test

// Amendment 3c: two behaviours the implementation (5b1b3ba) chose and the orchestrator accepted.
//   1. A failure streak resets across a resolved failure gate: after a human answers "retry" (or "extend_budget"),
//      the ladder and the breaker count only the failures since the resume.
//   2. gate.v1 answer.extend_budget_s (optional, integer 60..86400) is stored with the answer and forwarded into the
//      resumed run's stage_run.created inputs.extend_budget_s.

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// resumeAfterGate answers the open failure gate with option (and extend), then claims the gate's stage and drives the
// new run to running. It returns the new run.
func (w *world) resumeAfterGate(option contract.Key, extend *int) contract.UUID {
	w.t.Helper()
	g := w.openGate()
	if g == nil || g.Kind != contract.GateKindFailure {
		w.t.Fatalf("want an open failure gate, got %+v", g)
	}
	w.advance(time.Minute)
	in := w.answered(g.ID, option, randy)
	p := in.Payload.(contract.EventPayloadGateAnswered)
	p.ExtendBudgetS = extend
	in.Payload = p
	w.accept(in)
	w.mustTask(contract.TaskStateQueued)
	w.advance(time.Second)
	w.accept(w.claimed(*w.task().CurrentStage))
	next := w.last()
	w.rerun(next)
	return next
}

// TestFailureStreakResetsAcrossAResolvedGate. Spec: amendment 3c (orchestrator decision on 5b1b3ba); ADR-0001 §6
// (ladder, breaker); specs/0003-core-task.md ("reset across gate resumes").
func TestFailureStreakResetsAcrossAResolvedGate(t *testing.T) {
	t.Run("transient backoff starts again at 60 s", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		for i, backoff := range []time.Duration{60 * time.Second, 300 * time.Second} {
			res := w.accept(w.endedFail(r, contract.FailureClassTransient, w.sig(), nil))
			r = mustRetry(t, w, res, r, contract.FailureClassTransient, retryWant{attempt: i + 2, retryAfter: &backoff, anyResume: true})
			w.rerun(r)
		}
		sig := w.sig()
		res := w.accept(w.endedFail(r, contract.FailureClassTransient, sig, nil))
		mustFailureGate(t, w, res, r, contract.FailureClassTransient, sig)

		r4 := w.resumeAfterGate("retry", nil)
		// The same class and signature as the run that opened the gate: neither the breaker nor the streak counts it.
		res = w.accept(w.endedFail(r4, contract.FailureClassTransient, sig, nil))
		r5 := mustRetry(t, w, res, r4, contract.FailureClassTransient, retryWant{attempt: 5, retryAfter: dur(60 * time.Second), anyResume: true})
		w.rerun(r5)
		res = w.accept(w.endedFail(r5, contract.FailureClassTransient, w.sig(), nil))
		mustRetry(t, w, res, r5, contract.FailureClassTransient, retryWant{attempt: 6, retryAfter: dur(300 * time.Second), anyResume: true})
	})
	t.Run("session loss resumes again", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		for i, c := range []contract.FailureClass{contract.FailureClassLost, contract.FailureClassStalled, contract.FailureClassSpawnError} {
			res := w.accept(w.endedFail(r, c, w.sig(), nil))
			r = mustRetry(t, w, res, r, c, retryWant{attempt: i + 2, resumedFrom: i < 2})
			w.rerun(r)
		}
		sig := w.sig()
		res := w.accept(w.endedFail(r, contract.FailureClassLeaseLost, sig, nil))
		mustFailureGate(t, w, res, r, contract.FailureClassLeaseLost, sig)

		r5 := w.resumeAfterGate("retry", nil)
		res = w.accept(w.endedFail(r5, contract.FailureClassLeaseLost, sig, nil))
		mustRetry(t, w, res, r5, contract.FailureClassLeaseLost, retryWant{attempt: 6, resumedFrom: true})
	})
	t.Run("deliver gets its one new attempt again", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		res := w.accept(w.endedFail(d, contract.FailureClassLost, w.sig(), nil))
		d = mustRetry(t, w, res, d, contract.FailureClassLost, retryWant{attempt: 2})
		w.rerun(d)
		sig := w.sig()
		res = w.accept(w.endedFail(d, contract.FailureClassLost, sig, nil))
		mustFailureGate(t, w, res, d, contract.FailureClassLost, sig)

		d3 := w.resumeAfterGate("retry", nil)
		res = w.accept(w.endedFail(d3, contract.FailureClassLost, w.sig(), nil))
		mustRetry(t, w, res, d3, contract.FailureClassLost, retryWant{attempt: 4})
	})
	t.Run("without a gate in between the streak still counts", func(t *testing.T) {
		// Control: the reset is caused by the gate, not by time or by the attempt number.
		w := newWorld(t)
		r := w.toRunning()
		sig := w.sig()
		res := w.accept(w.endedFail(r, contract.FailureClassTransient, sig, nil))
		r = mustRetry(t, w, res, r, contract.FailureClassTransient, retryWant{attempt: 2, retryAfter: dur(60 * time.Second), anyResume: true})
		w.rerun(r)
		w.advance(48 * time.Hour)
		res = w.accept(w.endedFail(r, contract.FailureClassTransient, sig, nil))
		mustFailureGate(t, w, res, r, contract.FailureClassTransient, sig)
	})
}

// TestExtendBudgetReachesTheResumedRun. Spec: amendment 3c; gate.v1 answer.extend_budget_s and answer_request;
// event.v1 gate_answered and stage_run_created inputs.extend_budget_s; ADR-0002 §4 (extend_budget → resume).
func TestExtendBudgetReachesTheResumedRun(t *testing.T) {
	for _, tc := range []struct {
		option contract.Key
		extend *int
	}{{"extend_budget", ptr(1800)}, {"extend_budget", ptr(60)}, {"extend_budget", ptr(86400)}, {"retry", nil}} {
		w := newWorld(t)
		r := w.toRunning()
		w.accept(w.endedFail(r, contract.FailureClassBudgetExhausted, w.sig(), nil))
		g := *w.openGate()
		w.advance(time.Minute)
		in := w.answered(g.ID, tc.option, randy)
		p := in.Payload.(contract.EventPayloadGateAnswered)
		p.ExtendBudgetS = tc.extend
		in.Payload = p
		w.accept(in)
		rec := w.lastGate()
		if rec.Answer == nil || !jsonEqual(t, rec.Answer.ExtendBudgetS, tc.extend) {
			t.Fatalf("%s: gate answer %+v; want extend_budget_s %v stored with the answer", tc.option, rec.Answer, tc.extend)
		}
		w.advance(time.Second)
		c := w.accept(w.claimed("execute"))
		created := derivedOf[contract.EventPayloadStageRunCreated](c.out)
		if len(created) != 1 || created[0].Inputs.GateAnswer == nil || created[0].Inputs.GateAnswer.Option != tc.option ||
			!jsonEqual(t, created[0].Inputs.ExtendBudgetS, tc.extend) {
			t.Fatalf("%s: stage_run.created inputs %+v; want gate_answer %s and extend_budget_s %v", tc.option,
				created, tc.option, tc.extend)
		}
		// Only the claim right after the answer carries it: a later run of the task starts without it.
		w.rerun(w.last())
		res := w.accept(w.endedFail(w.last(), contract.FailureClassLost, w.sig(), nil))
		if next := derivedOf[contract.EventPayloadStageRunCreated](res.out); len(next) != 1 ||
			next[0].Inputs.ExtendBudgetS != nil || next[0].Inputs.GateAnswer != nil {
			t.Fatalf("%s: a ladder retry after the resumed run still carries the gate answer: %+v", tc.option, next)
		}
	}
}

// TestExtendBudgetIsBoundedInTheContract: gate.v1 answer.extend_budget_s is optional and an integer in 60..86400.
// Spec: amendment 3c; gate.v1 $defs/answer; NFR-4.
func TestExtendBudgetIsBoundedInTheContract(t *testing.T) {
	w := newWorld(t)
	r := w.toRunning()
	w.accept(w.endedFail(r, contract.FailureClassBudgetExhausted, w.sig(), nil))
	g := *w.openGate()
	w.advance(time.Minute)
	in := w.answered(g.ID, "extend_budget", randy)
	p := in.Payload.(contract.EventPayloadGateAnswered)
	p.ExtendBudgetS = ptr(600) // extend_budget needs its amount (README rule 1, review 0007 R3-9)
	in.Payload = p
	w.accept(in)
	rec := w.lastGate()
	if rec.Answer == nil {
		t.Fatal("no answer on the resolved gate")
	}
	for v, ok := range map[int]bool{59: false, 60: true, 3600: true, 86400: true, 86401: false, 0: false, -60: false} {
		a := *rec.Answer
		a.ExtendBudgetS = ptr(v)
		g := rec
		g.Answer = &a
		if err := validate("faro/gate.v1", g); (err == nil) != ok {
			t.Errorf("gate.v1 answer.extend_budget_s = %d: valid %v, want %v (%v)", v, err == nil, ok, err)
		}
	}
	a := *rec.Answer
	a.ExtendBudgetS = nil
	g2 := rec
	g2.Answer = &a
	if err := validate("faro/gate.v1", g2); err != nil {
		t.Errorf("gate.v1 answer without extend_budget_s is rejected (it must stay optional): %v", err)
	}
}
