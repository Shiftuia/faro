package step3_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func TestGateResumeReentersQueueInWriterOrder(t *testing.T) {
	a := newWorld(t)
	run := a.toRunning()
	a.accept(a.endedOK(run, contract.StageOutcomeBlocked))
	b := newWorld(t)
	b.taskID = uuid7(nsTask, 2)
	b.seq = a.seq
	b.now = a.now.Add(time.Second)
	b.accept(b.submitted())
	if a.task().EffectivePriorityClass != b.task().EffectivePriorityClass {
		t.Fatal("fixture tasks must have equal priority")
	}
	a.seq, a.now = b.seq, b.now.Add(time.Second)
	gate := a.openGate()

	cancelled := a.clone()
	cancel := cancelled.accept(cancelled.answered(gate.ID, "cancel", reviewer))
	if cancelled.state.Task.EnqueueSeq != cancel.before.Task.EnqueueSeq {
		t.Fatal("a cancel answer changed enqueue_seq without re-entering the queue")
	}

	resume := a.accept(a.answered(gate.ID, "ours", reviewer))
	a.mustTask(contract.TaskStateQueued)
	before, after := resume.before.Task, resume.out.State.Task
	if before.EnqueueSeq >= b.state.Task.EnqueueSeq || b.state.Task.EnqueueSeq >= after.EnqueueSeq ||
		after.EnqueueSeq != resume.in.Event.Seq || !tsEqual(after.Record.UpdatedAt, resume.in.Event.Ts) {
		t.Fatalf("resume must queue A at the answer's seq/time (%d, %s) behind B (%d), got (%d, %s)",
			resume.in.Event.Seq, resume.in.Event.Ts, b.state.Task.EnqueueSeq, after.EnqueueSeq, after.Record.UpdatedAt)
	}
	if after.Record.Seq != before.Record.Seq || !tsEqual(after.Record.CreatedAt, before.Record.CreatedAt) {
		t.Fatal("gate resume changed the task's original seq or creation time")
	}
}

func TestTimestampPrecisionAtRetryBoundary(t *testing.T) {
	withFraction := func(t0 time.Time, fraction string) contract.Timestamp {
		return contract.Timestamp(t0.UTC().Format("2006-01-02T15:04:05") + "." + fraction + "Z")
	}
	t.Run("wire and typed boundary reject ten digits", func(t *testing.T) {
		for _, field := range []string{"envelope timestamp", "nested reset"} {
			t.Run(field, func(t *testing.T) {
				w := newWorld(t)
				run := w.toRunning()
				in := w.endedFail(run, contract.FailureClassLimit, w.sig(), ptr(w.now))
				p := in.Payload.(contract.EventPayloadStageRunEnded)
				in.Event.Ts = withFraction(w.now, "000000000")
				p.Failure.ResetsAt = ptr(withFraction(w.now, "000000001"))
				expectValidEnvelope(t, in)
				if field == "envelope timestamp" {
					in.Event.Ts = withFraction(w.now, "0000000000")
				} else {
					p.Failure.ResetsAt = ptr(withFraction(w.now, "0000000001"))
				}
				if err := validateInputEnvelope(t, in); err == nil {
					t.Error("wire decoder accepted a timestamp with ten fractional digits")
				}
				if res := w.try(in); res.err == nil {
					t.Errorf("typed Apply accepted ten fractional digits: %s", describe(in, res.out))
				}
			})
		}
	})
	t.Run("one nanosecond before and at deadline", func(t *testing.T) {
		w := newWorld(t)
		run := w.toRunning()
		in := w.endedFail(run, contract.FailureClassLimit, w.sig(), ptr(w.now))
		p := in.Payload.(contract.EventPayloadStageRunEnded)
		in.Event.Ts = withFraction(w.now, "000000000")
		p.Failure.ResetsAt = ptr(withFraction(w.now, "000000001"))
		expectValidEnvelope(t, in)
		res := w.accept(in)
		retry := mustRetry(t, w, res, run, contract.FailureClassLimit,
			retryWant{attempt: 2, retryAfter: dur(time.Nanosecond), resumedFrom: true})
		if got := w.run(retry).RetryAfter; !sameTS(got, p.Failure.ResetsAt) {
			t.Fatalf("stored deadline %v, want %s", got, *p.Failure.ResetsAt)
		}
		early := w.admitted(retry, false)
		early.Event.Ts = in.Event.Ts
		w.reject(early, contract.RejectReasonInvalidTransition)
		at := w.admitted(retry, false)
		at.Event.Ts = *p.Failure.ResetsAt
		w.accept(at)
	})
	t.Run("historical deadline with ten digits fails closed", func(t *testing.T) {
		w := newWorld(t)
		run := w.toRunning()
		w.accept(w.endedFail(run, contract.FailureClassLimit, w.sig(), ptr(w.now.Add(time.Second))))
		retry := w.last()
		w.find(retry).RetryAfter = ptr(withFraction(w.now, "0000000001"))
		in := w.admitted(retry, false)
		in.Event.Ts = withFraction(w.now, "000000000")
		if res := w.try(in); res.err == nil {
			t.Fatalf("Apply accepted a stored retry deadline beyond the supported precision: %s", describe(in, res.out))
		}
	})
	t.Run("whole-second backoff preserves fraction", func(t *testing.T) {
		w := newWorld(t)
		run := w.toRunning()
		in := w.endedFail(run, contract.FailureClassTransient, w.sig(), nil)
		in.Event.Ts = withFraction(w.now, "123456789")
		seconds := w.env.Config.Retry.TransientBackoffS[0]
		res := w.accept(in)
		retry := mustRetry(t, w, res, run, contract.FailureClassTransient,
			retryWant{attempt: 2, retryAfter: dur(time.Duration(seconds) * time.Second), anyResume: true})
		want := withFraction(w.now.Add(time.Duration(seconds)*time.Second), "123456789")
		if got := w.run(retry).RetryAfter; !sameTS(got, &want) {
			t.Fatalf("stored deadline %v, want %s", got, want)
		}
	})
}

func TestTypedResultBodiesHaveValueSemantics(t *testing.T) {
	for _, field := range []string{"open_questions", "findings"} {
		t.Run(field, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			body := researchBody(false)
			switch field {
			case "open_questions":
				body[field] = []string{"why?"}
			case "findings":
				body[field] = []map[string]any{body[field].([]any)[0].(map[string]any)}
			}
			if err := validate("faro/result.research.v1", body); err != nil {
				t.Fatal(err)
			}
			before := mustJSON(t, body)
			w.accept(w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeDone, body))
			if r := w.run(run); r.Result == nil || string(mustJSON(t, *r.Result)) != string(before) {
				t.Fatal("successful report lost data from its typed body")
			}
			// The oracle mutates the returned state after each Apply. Also test subsequent
			// transitions with a persisted body represented by typed Go arrays.
			(*w.find(run).Result)[field] = body[field]
			w.accept(w.admitted(w.last(), true))
		})
	}
}
