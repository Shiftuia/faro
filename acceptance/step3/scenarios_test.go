package step3_test

// Core-level scenarios of docs/acceptance-scenarios.md that phase-3-slice.md row 3 claims at its component boundary:
// R-1, R-2, L-3, L-3b, L-6, R-9 (settle rule), plus the core part of G-2 (cancel while starting). The steps that need
// the engine, the outbox, the worker or hostres (dispatch, CloseRunCommands rows, the watcher) are owned by later
// steps; here they appear as the inputs those components would submit.

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

func (w *world) mustTask(state contract.TaskState) {
	w.t.Helper()
	if got := w.task().State; got != state {
		w.t.Fatalf("task is %s, want %s", got, state)
	}
}

func (w *world) mustRun(id contract.UUID, state contract.StageRunState, cause *contract.StopCause) {
	w.t.Helper()
	r := w.run(id)
	if r.State != state || !sameCause(r.StopCause, cause) {
		w.t.Fatalf("run %s#%d is %s (stop_cause %v), want %s (%v)", r.Stage, r.Attempt, r.State, r.StopCause, state, cause)
	}
}

func sameCause(a, b *contract.StopCause) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

var (
	causeCancel = ptr(contract.StopCauseCancel)
	causeLost   = ptr(contract.StopCauseLeaseLost)
)

func onlyCommand(t *testing.T, out task.Output, kind contract.CommandKind, run contract.UUID, cause contract.StopCause) {
	t.Helper()
	if len(out.Commands) != 1 || out.Commands[0].Record.Kind != kind || *out.Commands[0].Record.StageRunID != run {
		t.Fatalf("want exactly one %s for the run, got %d commands", kind, len(out.Commands))
	}
	if p, ok := out.Commands[0].Payload.(contract.CommandPayloadStopJob); kind == contract.CommandKindStopJob && (!ok || p.Cause != cause) {
		t.Fatalf("stop_job payload %+v, want cause %s", out.Commands[0].Payload, cause)
	}
}

func noCommands(t *testing.T, out task.Output) {
	t.Helper()
	if len(out.Commands) != 0 {
		t.Fatalf("want no command, got %d", len(out.Commands))
	}
}

func noSuccessor(t *testing.T, out task.Output) {
	t.Helper()
	if len(derivedOf[contract.EventPayloadStageRunCreated](out)) > 0 || len(derivedOf[contract.EventPayloadGateOpened](out)) > 0 {
		t.Fatalf("want no stage_run.created and no gate.opened (V-11)")
	}
}

func outcomeIs(t *testing.T, w *world, code contract.OutcomeCode) {
	t.Helper()
	o := w.task().Outcome
	if o == nil || o.Code != code {
		t.Fatalf("task outcome %+v, want %s", o, code)
	}
}

func closes(t *testing.T, out task.Output, run, reporter contract.UUID) {
	t.Helper()
	c := out.CloseRun
	if c == nil || c.StageRunID != run || c.ReportingCommandID == nil || *c.ReportingCommandID != reporter {
		t.Fatalf("CloseRun %+v, want run %s reported by %s (G-1)", c, run, reporter)
	}
}

// TestScenarioR1CancelDuringBackoff — R-1 (G-5, FR-106): a limit failure creates attempt 2 at once, waiting with
// retry_after = resets_at; a cancel stops it at once with no command and cancels the task; nothing is admitted at
// retry_after.
func TestScenarioR1CancelDuringBackoff(t *testing.T) {
	w := newWorld(t)
	r1 := w.toRunning()
	resets := w.now.Add(5 * time.Hour)
	r := w.accept(w.endedFail(r1, contract.FailureClassLimit, w.sig(), &resets))
	w.mustTask(contract.TaskStateRunning)
	r2 := w.last()
	run2 := w.run(r2)
	if r2 == r1 || run2.State != contract.StageRunStateWaiting || run2.Attempt != 2 || run2.Stage != "execute" ||
		run2.RetryAfter == nil || !parseTS(t, *run2.RetryAfter).Equal(resets) {
		t.Fatalf("attempt 2 = %+v; want execute#2 waiting with retry_after = resets_at", run2)
	}
	created := derivedOf[contract.EventPayloadStageRunCreated](r.out)
	if len(created) != 1 || created[0].Inputs.PreviousFailure == nil || *created[0].Inputs.PreviousFailure != contract.FailureClassLimit ||
		created[0].ResumedFrom == nil || *created[0].ResumedFrom != r1 {
		t.Fatalf("stage_run.created %+v; want previous_failure limit, resumed_from attempt 1", created)
	}
	// The guard: before retry_after the admit decision is refused; at retry_after it would be accepted.
	w.advance(time.Minute)
	w.reject(w.admitted(r2, false), contract.RejectReasonInvalidTransition)
	branch := w.clone()
	branch.now = resets
	branch.accept(branch.admitted(r2, false))

	w.advance(time.Minute)
	c := w.accept(w.cancelled())
	w.mustTask(contract.TaskStateCancelled)
	w.mustRun(r2, contract.StageRunStateStopped, causeCancel)
	noCommands(t, c.out)
	outcomeIs(t, w, contract.OutcomeCodeCancelled)

	w.now = resets
	w.reject(w.admitted(r2, false), contract.RejectReasonInvalidTransition)
	if _, ok := w.startJob[r2]; ok {
		t.Fatal("attempt 2 got a start_job")
	}
}

// TestScenarioR2CancelWaitingDeliver — R-2 (G-5): a deliver run waiting for the repo lease is cancelled at once:
// stopped(cancel), no pending_intent, no command, task cancelled; a stale admit later is refused, so no push ever.
func TestScenarioR2CancelWaitingDeliver(t *testing.T) {
	w := newWorld(t)
	r1 := w.toRunning()
	w.accept(w.endedOK(r1, contract.StageOutcomeDone))
	d1 := w.last()
	if w.run(d1).Kind != contract.StageKindDeliver || w.run(d1).State != contract.StageRunStateWaiting {
		t.Fatalf("want deliver#1 waiting, got %+v", w.run(d1))
	}
	w.advance(time.Hour)
	c := w.accept(w.cancelled())
	w.mustTask(contract.TaskStateCancelled)
	w.mustRun(d1, contract.StageRunStateStopped, causeCancel)
	noCommands(t, c.out)
	if w.task().PendingIntent != nil {
		t.Fatalf("pending_intent %v on a cancel of a waiting deliver", *w.task().PendingIntent)
	}
	w.advance(time.Second)
	w.reject(w.admitted(d1, true), contract.RejectReasonInvalidTransition)
	if _, ok := w.startJob[d1]; ok {
		t.Fatal("the cancelled deliver got a start_job")
	}
}

// TestScenarioL3ResultInGraceAfterLeaseLoss — L-3 (G-1): R is stopping(lease_lost); a valid result in grace ends it
// succeeded; in that transaction the run's commands close (the reporter done, the stop_job cancelled) and the
// deliver run is created; T stays running.
func TestScenarioL3ResultInGraceAfterLeaseLoss(t *testing.T) {
	w := newWorld(t)
	r1 := w.toRunning()
	gen, rev := w.nextRev(r1)
	lost := w.accept(w.observed(r1, gen, rev, contract.HostresLeaseStateDraining))
	w.mustRun(r1, contract.StageRunStateStopping, causeLost)
	onlyCommand(t, lost.out, contract.CommandKindStopJob, r1, contract.StopCauseLeaseLost)

	w.advance(10 * time.Second)
	e := w.accept(w.endedOK(r1, contract.StageOutcomeDone))
	w.mustRun(r1, contract.StageRunStateSucceeded, causeLost)
	w.mustTask(contract.TaskStateRunning)
	closes(t, e.out, r1, w.startJob[r1])
	created := derivedOf[contract.EventPayloadStageRunCreated](e.out)
	if len(created) != 1 || created[0].Stage != "deliver" || created[0].Kind != contract.StageKindDeliver || created[0].Attempt != 1 {
		t.Fatalf("want the deliver run created in the same transaction, got %+v", created)
	}
	if run := w.run(r1); run.RoutingKey == nil || *run.RoutingKey != contract.StageOutcomeDone || run.Result == nil {
		t.Fatalf("the result in grace is not stored on R: %+v", run)
	}
}

// TestScenarioL3bRecordedCancelWins — L-3b and variants b2–b4 (V-11, FR-100, Q18): once a cancel is recorded, the
// run's end cancels the task whatever the run reports; its result or failure is stored; no successor, retry or gate.
func TestScenarioL3bRecordedCancelWins(t *testing.T) {
	t.Run("L-3b result in grace", func(t *testing.T) {
		w := newWorld(t)
		r1 := w.toRunning()
		c := w.accept(w.cancelled())
		w.mustRun(r1, contract.StageRunStateStopping, causeCancel)
		w.mustTask(contract.TaskStateRunning)
		onlyCommand(t, c.out, contract.CommandKindStopJob, r1, contract.StopCauseCancel)
		w.advance(5 * time.Second)
		e := w.accept(w.endedOK(r1, contract.StageOutcomeDone))
		w.mustTask(contract.TaskStateCancelled)
		outcomeIs(t, w, contract.OutcomeCodeCancelled)
		noSuccessor(t, e.out)
		closes(t, e.out, r1, w.startJob[r1])
		run := w.run(r1)
		if run.State != contract.StageRunStateSucceeded || run.Result == nil || run.RoutingKey == nil ||
			*run.RoutingKey != contract.StageOutcomeDone || run.ResultSchema == nil ||
			*run.ResultSchema != contract.OutputContractFaroResultResearchV1 {
			t.Fatalf("the result is not stored on R: %+v", run)
		}
		if !jsonEqual(t, map[string]any(*run.Result), researchBody(false)) {
			t.Fatalf("stored result %v differs from the reported body", *run.Result)
		}
	})
	t.Run("b2 failure in grace", func(t *testing.T) {
		w := newWorld(t)
		r1 := w.toRunning()
		w.accept(w.cancelled())
		w.advance(5 * time.Second)
		e := w.accept(w.endedFail(r1, contract.FailureClassTransient, w.sig(), nil))
		w.mustTask(contract.TaskStateCancelled)
		noSuccessor(t, e.out)
		run := w.run(r1)
		if run.State != contract.StageRunStateFailed || run.FailureClass == nil || *run.FailureClass != contract.FailureClassTransient ||
			run.RetryAfter != nil || len(w.state.Runs) != 1 {
			t.Fatalf("want R failed(transient) stored, no attempt 2: %+v (%d runs)", run, len(w.state.Runs))
		}
	})
	t.Run("b3 running deliver with pending intent", func(t *testing.T) {
		w := newWorld(t)
		_, d1 := w.toDeliverRunning()
		c := w.accept(w.cancelled())
		noCommands(t, c.out)
		w.mustRun(d1, contract.StageRunStateRunning, nil)
		if pi := w.task().PendingIntent; pi == nil || *pi != contract.PendingIntentCancel {
			t.Fatalf("pending_intent %v, want cancel (deliver is not interruptible)", pi)
		}
		w.advance(time.Minute)
		e := w.accept(w.endedOK(d1, contract.StageOutcomeDelivered))
		w.mustTask(contract.TaskStateCancelled)
		outcomeIs(t, w, contract.OutcomeCodeCancelled)
		noSuccessor(t, e.out)
		if run := w.run(d1); run.State != contract.StageRunStateSucceeded || run.Result == nil ||
			run.RoutingKey == nil || *run.RoutingKey != contract.StageOutcomeDelivered {
			t.Fatalf("the delivery is not stored: %+v", run)
		}
	})
	t.Run("b4 cancel after lease loss", func(t *testing.T) {
		w := newWorld(t)
		r1 := w.toRunning()
		gen, rev := w.nextRev(r1)
		w.accept(w.observed(r1, gen, rev, contract.HostresLeaseStateDraining))
		w.mustRun(r1, contract.StageRunStateStopping, causeLost)
		w.advance(time.Second)
		c := w.accept(w.cancelled())
		w.mustRun(r1, contract.StageRunStateStopping, causeCancel)
		w.mustTask(contract.TaskStateRunning)
		noCommands(t, c.out)
		w.advance(time.Second)
		e := w.accept(w.endedOK(r1, contract.StageOutcomeDone))
		w.mustTask(contract.TaskStateCancelled)
		noSuccessor(t, e.out)
	})
}

// TestScenarioL6LeaseViewWhileStopping — L-6 (G-10, FR-93): a terminal lease view submitted while R is stopping is
// accepted and stored; stage_run.ended does not overwrite it; a replay of the same rev and a lower rev change nothing;
// the run shows the terminal view's usage and waited_ms.
func TestScenarioL6LeaseViewWhileStopping(t *testing.T) {
	w := newWorld(t)
	r1 := w.toRunning()
	w.accept(w.cancelled())
	w.mustRun(r1, contract.StageRunStateStopping, causeCancel)
	lease := w.leaseOf(r1)

	w.advance(time.Second)
	obs := w.accept(w.observedLease(r1, lease, 0, 9, contract.HostresLeaseStateExpired))
	noCommands(t, obs.out)
	w.mustRun(r1, contract.StageRunStateStopping, causeCancel)
	stored := func() {
		t.Helper()
		l := w.run(r1).Lease
		if l == nil || l.Rev != 9 || l.State != contract.HostresLeaseStateExpired || l.Usage == nil || l.WaitedMs == nil || *l.WaitedMs != 2300 {
			t.Fatalf("stored lease %+v; want expired rev 9 with usage and waited_ms 2300", l)
		}
	}
	stored()
	ignored := func(in task.Input) {
		t.Helper()
		before := mustJSON(t, w.state)
		r := w.accept(in)
		if len(r.out.Derived) != 0 || len(r.out.Commands) != 0 || !jsonEqual(t, w.state, jsonRaw(before)) {
			t.Fatalf("a view that is not newer must be ignored (no change, no derived event, no command)")
		}
	}
	w.advance(time.Second)
	ignored(w.observedLease(r1, lease, 0, 9, contract.HostresLeaseStateExpired))
	ignored(w.observedLease(r1, lease, 0, 8, contract.HostresLeaseStateDraining))

	w.advance(time.Second)
	w.accept(w.endedStopped(r1))
	w.mustRun(r1, contract.StageRunStateStopped, causeCancel)
	stored()
	ignored(w.observedLease(r1, lease, 0, 9, contract.HostresLeaseStateExpired))
	ignored(w.observedLease(r1, lease, 0, 8, contract.HostresLeaseStateDraining))
	stored()
}

// jsonRaw lets jsonEqual compare a value with bytes marshalled earlier.
type jsonRaw []byte

func (j jsonRaw) MarshalJSON() ([]byte, error) { return j, nil }

// TestScenarioR9SettleRule — R-9 and variants 9b, 9c at core level (V-5): after a history reset the first view of a
// lease in the new gen is stored whatever its rev; a late view of the old gen is ignored; a replay is ignored; a lease
// hostres no longer knows (unknown) stops a running run; a terminal run keeps its stored terminal view.
func TestScenarioR9SettleRule(t *testing.T) {
	t.Run("R-9 new gen baseline", func(t *testing.T) {
		w := newWorld(t)
		r1 := w.toRunning()
		lease := w.leaseOf(r1)
		first := w.accept(w.observedLease(r1, lease, 0, 8, contract.HostresLeaseStateDraining))
		w.mustRun(r1, contract.StageRunStateStopping, causeLost)
		onlyCommand(t, first.out, contract.CommandKindStopJob, r1, contract.StopCauseLeaseLost)

		w.advance(time.Second)
		base := w.accept(w.observedLease(r1, lease, 1, 4, contract.HostresLeaseStateExpired))
		noCommands(t, base.out)
		if l := w.run(r1).Lease; l == nil || l.Rev != 4 || l.State != contract.HostresLeaseStateExpired || w.runGen(r1) != 1 {
			t.Fatalf("stored %+v gen %d; want expired@4 in gen 1 (the new baseline)", l, w.runGen(r1))
		}
		w.advance(time.Second)
		for _, in := range []task.Input{
			w.observedLease(r1, lease, 0, 9, contract.HostresLeaseStateDraining), // late gen-0 view
			w.observedLease(r1, lease, 1, 4, contract.HostresLeaseStateExpired),  // replay of lease:1:L:4
		} {
			r := w.accept(in)
			if len(r.out.Derived) != 0 || len(r.out.Commands) != 0 {
				t.Fatalf("%s: want ignored", *in.Event.IdempotencyKey)
			}
			if l := w.run(r1).Lease; l.Rev != 4 || w.runGen(r1) != 1 {
				t.Fatalf("stored view moved to rev %d gen %d", l.Rev, w.runGen(r1))
			}
		}
	})
	t.Run("9b unknown lease stops a running run", func(t *testing.T) {
		w := newWorld(t)
		m := w.toRunning()
		r := w.accept(w.observed(m, 1, 1, contract.HostresLeaseStateUnknown))
		w.mustRun(m, contract.StageRunStateStopping, causeLost)
		onlyCommand(t, r.out, contract.CommandKindStopJob, m, contract.StopCauseLeaseLost)
		w.advance(time.Second)
		again := w.accept(w.observed(m, 1, 2, contract.HostresLeaseStateUnknown))
		noCommands(t, again.out)
	})
	t.Run("9c terminal run keeps its terminal view", func(t *testing.T) {
		w := newWorld(t)
		q := w.toRunning()
		w.accept(w.endedOK(q, contract.StageOutcomeDone))
		w.advance(time.Second)
		w.accept(w.observed(q, 0, 5, contract.HostresLeaseStateReleased)) // G-10: final usage after the end
		view := mustJSON(t, w.run(q).Lease)
		for _, in := range []task.Input{
			w.observed(q, 1, 2, contract.HostresLeaseStateGranted),
			w.observed(q, 1, 7, contract.HostresLeaseStateReleased),
		} {
			w.advance(time.Second)
			r := w.accept(in)
			noCommands(t, r.out)
			if !jsonEqual(t, w.run(q).Lease, jsonRaw(view)) || w.runGen(q) != 0 {
				t.Fatalf("Q's stored terminal view changed to %+v (gen %d)", w.run(q).Lease, w.runGen(q))
			}
		}
	})
}

// TestScenarioG2CancelInStarting — G-2 steps 1 and 3 at core level (FR-100, V-3): a cancel of a starting run is
// stopping(cancel) + stop_job at once; the stop handler's stage_run.started records the prepared run (with the resolved
// lease, or null when it never landed); ended(stopped) cancels the task and closes the run's commands.
func TestScenarioG2CancelInStarting(t *testing.T) {
	for _, landed := range []bool{true, false} {
		w := newWorld(t)
		w.accept(w.submitted())
		w.accept(w.claimed("execute"))
		r1 := w.last()
		w.accept(w.admitted(r1, false))
		w.advance(time.Second)
		c := w.accept(w.cancelled())
		w.mustRun(r1, contract.StageRunStateStopping, causeCancel)
		onlyCommand(t, c.out, contract.CommandKindStopJob, r1, contract.StopCauseCancel)

		var lease *contract.HostresLeaseRef
		if landed {
			lease = w.newLeaseRef(r1)
		}
		w.advance(time.Second)
		w.accept(w.startedByStop(r1, lease))
		run := w.run(r1)
		if run.State != contract.StageRunStateStopping || run.StartedAt == nil || run.Unit == nil || run.RunDir == nil ||
			!jsonEqual(t, run.HostresLease, lease) {
			t.Fatalf("landed=%v: started by the stop handler must record the prepared run and its resolved lease: %+v", landed, run)
		}
		w.reject(w.startedByStop(r1, lease), contract.RejectReasonStaleRun)
		w.advance(time.Second)
		e := w.accept(w.endedStopped(r1))
		w.mustRun(r1, contract.StageRunStateStopped, causeCancel)
		w.mustTask(contract.TaskStateCancelled)
		closes(t, e.out, r1, w.stopJob[r1])
	}
}
