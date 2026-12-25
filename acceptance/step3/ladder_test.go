package step3_test

// The retry ladder: every failure class is classified; a retry is the next
// stage_run.created in the failure's transaction; limit and transient wait with retry_after; the session-loss group
// resumes, then starts fresh, then gates; the breaker gates the same (stage, class, signature) twice in a row except
// limit and auth; invalid_output, permission_violation and harvest_refused retry once, then gate (task 8796); the
// rest gate at once.

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// rerun drives a waiting run to running: admit at its retry_after (or now), then started.
func (w *world) rerun(id contract.UUID) {
	w.t.Helper()
	if ra := w.run(id).RetryAfter; ra != nil {
		if at := parseTS(w.t, *ra); at.After(w.now) {
			w.now = at
		}
	}
	w.advance(time.Second)
	w.accept(w.admitted(id, w.run(id).Kind == contract.StageKindDeliver))
	w.advance(time.Second)
	w.accept(w.started(id, w.newLeaseRef(id)))
	w.advance(time.Minute)
}

type retryWant struct {
	attempt     int
	retryAfter  *time.Duration // from the failure's ts; nil = no retry_after
	resumedFrom bool           // resumed_from = the failed run (else null)
	anyResume   bool           // resumed_from not pinned (transient)
}

// mustRetry checks the failure created the next attempt in the same transaction.
func mustRetry(t *testing.T, w *world, r result, failed contract.UUID, class contract.FailureClass, want retryWant) contract.UUID {
	t.Helper()
	created := derivedOf[contract.EventPayloadStageRunCreated](r.out)
	if len(created) != 1 || len(derivedOf[contract.EventPayloadGateOpened](r.out)) != 0 {
		t.Fatalf("%s: want one stage_run.created and no gate, got %v", class, describe(r.in, r.out))
	}
	c := created[0]
	failedRun := w.run(failed)
	if c.Stage != failedRun.Stage || c.Kind != failedRun.Kind || c.Attempt != want.attempt {
		t.Fatalf("%s: created %s#%d, want %s#%d", class, c.Stage, c.Attempt, failedRun.Stage, want.attempt)
	}
	if c.Inputs.PreviousFailure == nil || *c.Inputs.PreviousFailure != class {
		t.Fatalf("%s: inputs.previous_failure = %v", class, c.Inputs.PreviousFailure)
	}
	switch {
	case want.retryAfter == nil && c.RetryAfter != nil:
		t.Fatalf("%s: retry_after %s, want none", class, *c.RetryAfter)
	case want.retryAfter != nil && (c.RetryAfter == nil || !parseTS(t, *c.RetryAfter).Equal(parseTS(t, r.in.Event.Ts).Add(*want.retryAfter))):
		t.Fatalf("%s: retry_after %v, want ts + %s", class, c.RetryAfter, *want.retryAfter)
	}
	if !want.anyResume && (want.resumedFrom != (c.ResumedFrom != nil) || c.ResumedFrom != nil && *c.ResumedFrom != failed) {
		t.Fatalf("%s: resumed_from %v, want resume of %s = %v", class, c.ResumedFrom, failed, want.resumedFrom)
	}
	w.mustTask(contract.TaskStateRunning)
	return w.last()
}

// mustFailureGate checks the failure opened a failure gate from the ladder.
func mustFailureGate(t *testing.T, w *world, r result, failed contract.UUID, class contract.FailureClass, sig contract.SHA256) {
	t.Helper()
	opened := derivedOf[contract.EventPayloadGateOpened](r.out)
	if len(opened) != 1 || len(derivedOf[contract.EventPayloadStageRunCreated](r.out)) != 0 {
		t.Fatalf("%s: want a gate and no retry, got %v", class, describe(r.in, r.out))
	}
	g := opened[0]
	if g.Kind != contract.GateKindFailure || g.Context.Source != contract.ContextSourceRetryLadder ||
		g.Context.FailureClass == nil || *g.Context.FailureClass != class ||
		g.Context.FailureSignature == nil || *g.Context.FailureSignature != sig ||
		g.Context.StageRunID == nil || *g.Context.StageRunID != failed {
		t.Fatalf("%s: gate %+v; want failure gate with context {retry_ladder, class, signature, stage_run_id}", class, g)
	}
	w.mustTask(contract.TaskStateBlocked)
	changes := derivedOf[contract.EventPayloadTaskStateChanged](r.out)
	if len(changes) != 1 || changes[0].Cause != contract.StateCauseGateOpened || changes[0].GateID == nil || *changes[0].GateID != g.GateID {
		t.Fatalf("%s: task.state_changed %+v; want cause gate_opened with the gate id", class, changes)
	}
}

// mustFailureGateNoSignature is mustFailureGate for a gate whose context carries no failure_signature (K-6 AC-1).
func mustFailureGateNoSignature(t *testing.T, w *world, r result, failed contract.UUID, class contract.FailureClass) {
	t.Helper()
	opened := derivedOf[contract.EventPayloadGateOpened](r.out)
	if len(opened) != 1 || len(derivedOf[contract.EventPayloadStageRunCreated](r.out)) != 0 {
		t.Fatalf("%s: want a gate and no retry, got %v", class, describe(r.in, r.out))
	}
	g := opened[0]
	if g.Kind != contract.GateKindFailure || g.Context.Source != contract.ContextSourceRetryLadder ||
		g.Context.FailureClass == nil || *g.Context.FailureClass != class ||
		g.Context.FailureSignature != nil ||
		g.Context.StageRunID == nil || *g.Context.StageRunID != failed {
		t.Fatalf("%s: gate %+v; want failure gate {retry_ladder, class, no signature, stage_run_id}", class, g)
	}
	w.mustTask(contract.TaskStateBlocked)
}

// mustStoredFailure checks the stored run: state failed, class, and the signature (nil = must be null).
func mustStoredFailure(t *testing.T, w *world, id contract.UUID, class contract.FailureClass, sig *contract.SHA256) {
	t.Helper()
	run := w.run(id)
	if run.State != contract.StageRunStateFailed || run.FailureClass == nil || *run.FailureClass != class {
		t.Fatalf("stored run state %v class %v, want failed/%s", run.State, run.FailureClass, class)
	}
	switch {
	case sig == nil && run.FailureSignature != nil:
		t.Fatalf("stored failure_signature %s, want null", *run.FailureSignature)
	case sig != nil && (run.FailureSignature == nil || *run.FailureSignature != *sig):
		t.Fatalf("stored failure_signature %v, want %s", run.FailureSignature, *sig)
	}
}

func dur(d time.Duration) *time.Duration { return &d }

// TestRetryLadder.
// INV-13
func TestRetryLadder(t *testing.T) {
	group := map[contract.FailureClass]string{
		contract.FailureClassLimit: "limit", contract.FailureClassTransient: "transient",
		contract.FailureClassStalled: "resume", contract.FailureClassLost: "resume",
		contract.FailureClassSpawnError: "resume", contract.FailureClassCapacityLost: "resume",
		contract.FailureClassGitFetchTimeout: "resume",
		contract.FailureClassAuth:            "gate", contract.FailureClassBudgetExhausted: "gate",
		contract.FailureClassInvalidOutput: "once", contract.FailureClassProtocolError: "gate",
		contract.FailureClassPermissionViolation: "once", contract.FailureClassUnreconciled: "gate",
		contract.FailureClassToolchainMissing: "gate", contract.FailureClassHarvestRefused: "once",
		contract.FailureClassSecretInOutput: "gate", contract.FailureClassRebaseConflict: "gate",
		contract.FailureClassMcpSignedOut: "gate", contract.FailureClassRouteIncompatible: "route_incompatible",
	}
	for _, c := range schemaEnum(t, "common.v1.json", "$defs", "failure_class") {
		if group[contract.FailureClass(c)] == "" {
			t.Errorf("failure class %s has no ladder rule in this test (ADR-0001 §6)", c)
		}
	}

	t.Run("limit waits for resets_at and is exempt from the breaker", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		sig := w.sig()
		for attempt := 2; attempt <= 4; attempt++ {
			reset := w.now.Add(3 * time.Hour)
			res := w.accept(w.endedFail(r, contract.FailureClassLimit, sig, &reset))
			next := mustRetry(t, w, res, r, contract.FailureClassLimit, retryWant{attempt: attempt, retryAfter: dur(3 * time.Hour), resumedFrom: true})
			w.rerun(next)
			r = next
		}
	})
	t.Run("transient backs off 60 s, then 300 s, then gates", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		for i, backoff := range []time.Duration{60 * time.Second, 300 * time.Second} {
			res := w.accept(w.endedFail(r, contract.FailureClassTransient, w.sig(), nil))
			next := mustRetry(t, w, res, r, contract.FailureClassTransient, retryWant{attempt: i + 2, retryAfter: &backoff, anyResume: true})
			w.rerun(next)
			r = next
		}
		sig := w.sig()
		res := w.accept(w.endedFail(r, contract.FailureClassTransient, sig, nil))
		mustFailureGate(t, w, res, r, contract.FailureClassTransient, sig)
	})
	t.Run("breaker: the same transient signature twice in a row gates at once", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		sig := w.sig()
		res := w.accept(w.endedFail(r, contract.FailureClassTransient, sig, nil))
		next := mustRetry(t, w, res, r, contract.FailureClassTransient, retryWant{attempt: 2, retryAfter: dur(60 * time.Second), anyResume: true})
		w.rerun(next)
		res = w.accept(w.endedFail(next, contract.FailureClassTransient, sig, nil))
		mustFailureGate(t, w, res, next, contract.FailureClassTransient, sig)
	})
	t.Run("execute: resume twice, then fresh, then gate", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		steps := []struct {
			class  contract.FailureClass
			resume bool
		}{{contract.FailureClassLost, true}, {contract.FailureClassStalled, true}, {contract.FailureClassSpawnError, false}}
		for i, s := range steps {
			res := w.accept(w.endedFail(r, s.class, w.sig(), nil))
			next := mustRetry(t, w, res, r, s.class, retryWant{attempt: i + 2, resumedFrom: s.resume})
			w.rerun(next)
			r = next
		}
		sig := w.sig()
		res := w.accept(w.endedFail(r, contract.FailureClassCapacityLost, sig, nil))
		mustFailureGate(t, w, res, r, contract.FailureClassCapacityLost, sig)
	})
	t.Run("execute: resume_attempts 0 starts fresh at once", func(t *testing.T) {
		env := newEnv(t)
		env.Config.Retry.ResumeAttempts = 0
		w := newWorldEnv(t, env)
		r := w.toRunning()
		res := w.accept(w.endedFail(r, contract.FailureClassLost, w.sig(), nil))
		next := mustRetry(t, w, res, r, contract.FailureClassLost, retryWant{attempt: 2, resumedFrom: false})
		w.rerun(next)
		sig := w.sig()
		res = w.accept(w.endedFail(next, contract.FailureClassLost, sig, nil))
		mustFailureGate(t, w, res, next, contract.FailureClassLost, sig)
	})
	t.Run("breaker: the same session-loss signature twice gates at once", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		sig := w.sig()
		res := w.accept(w.endedFail(r, contract.FailureClassLost, sig, nil))
		next := mustRetry(t, w, res, r, contract.FailureClassLost, retryWant{attempt: 2, resumedFrom: true})
		w.rerun(next)
		res = w.accept(w.endedFail(next, contract.FailureClassLost, sig, nil))
		mustFailureGate(t, w, res, next, contract.FailureClassLost, sig)
	})
	t.Run("deliver: one new attempt, then gate", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		res := w.accept(w.endedFail(d, contract.FailureClassCapacityLost, w.sig(), nil))
		next := mustRetry(t, w, res, d, contract.FailureClassCapacityLost, retryWant{attempt: 2, resumedFrom: false})
		w.rerun(next)
		sig := w.sig()
		res = w.accept(w.endedFail(next, contract.FailureClassLost, sig, nil))
		mustFailureGate(t, w, res, next, contract.FailureClassLost, sig)
	})
	for class, g := range group {
		switch g {
		case "gate":
			t.Run(string(class)+" gates at once", func(t *testing.T) {
				w := newWorld(t)
				r := w.toRunning()
				sig := w.sig()
				res := w.accept(w.endedFail(r, class, sig, nil))
				mustFailureGate(t, w, res, r, class, sig)
			})
		case "once":
			t.Run(string(class)+" retries once, then gates", func(t *testing.T) {
				w := newWorld(t)
				r := w.toRunning()
				res := w.accept(w.endedFail(r, class, w.sig(), nil))
				next := mustRetry(t, w, res, r, class, retryWant{attempt: 2, anyResume: true})
				w.rerun(next)
				sig := w.sig()
				res = w.accept(w.endedFail(next, class, sig, nil))
				mustFailureGate(t, w, res, next, class, sig)
			})
		case "route_incompatible":
			t.Run(string(class)+" moves to next candidate when one remains, else gates", func(t *testing.T) {
				w := newWorld(t)
				r := w.toRunning()
				sig := w.sig()
				res := w.accept(w.endedFail(r, class, sig, nil))
				mustFailureGate(t, w, res, r, class, sig)

				env := newEnv(t)
				env.Config.Routing.Table[0].Candidates = append(env.Config.Routing.Table[0].Candidates,
					contract.Candidate{CLI: contract.CLISubscription, Model: "backup-model", Effort: contract.EffortHigh})
				w2 := newWorldEnv(t, env)
				r2 := w2.toRunning()
				res2 := w2.accept(w2.endedFail(r2, class, w2.sig(), nil))
				mustRetry(t, w2, res2, r2, class, retryWant{attempt: 2, resumedFrom: false})
			})
		}
	}
	t.Run("deliver unreconciled gates at once (G-1e)", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		sig := w.sig()
		res := w.accept(w.endedFail(d, contract.FailureClassUnreconciled, sig, nil))
		mustFailureGate(t, w, res, d, contract.FailureClassUnreconciled, sig)
	})
}
