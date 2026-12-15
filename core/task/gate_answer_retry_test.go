package task

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// answeredExecute starts the task's execute stage, fails it with budget_exhausted, answers the failure gate with
// extend_budget (1800 s, a reason), and claims the resumed run, returning it unadmitted.
func (d *applyDriver) answeredExecute() contract.UUID {
	d.t.Helper()
	first := d.startedExecute()
	d.accept(d.endedFailed(first, contract.FailureClassBudgetExhausted, nil))
	if len(d.state.Gates) != 1 {
		d.t.Fatalf("budget_exhausted opened %d gates, want one failure gate", len(d.state.Gates))
	}
	ext, reason := 1800, contract.ReasonText("more time")
	d.accept(d.input(contract.EventKindGateAnswered, nil, driverOwner, contract.EventPayloadGateAnswered{
		GateID: d.state.Gates[0].ID, Option: "extend_budget", Reason: &reason, ExtendBudgetS: &ext,
	}))
	return d.claim("execute")
}

// limitRetry ends the admitted run with a limit that resets an hour later, moves the clock past the reset and
// returns the retry the ladder queued, resumed from the run.
func (d *applyDriver) limitRetry(run contract.UUID) contract.UUID {
	d.t.Helper()
	reset := formatUTC(d.now.Add(time.Hour))
	d.accept(d.endedFailed(run, contract.FailureClassLimit, &reset))
	retry := d.run(d.newestRun())
	if retry.ID == run || retry.ResumedFrom == nil || *retry.ResumedFrom != run || len(d.state.Gates) != 1 {
		d.t.Fatalf("after a limit with a reset: newest run %+v and %d gates, want a retry resumed from %s and no new gate",
			retry, len(d.state.Gates), run)
	}
	d.now = d.now.Add(time.Hour + time.Second)
	return retry.ID
}

// startInputs admits run on the driver's route and returns the inputs of the one start_job it commands.
func (d *applyDriver) startInputs(run contract.UUID) contract.AgentSpecInputs {
	d.t.Helper()
	out := d.accept(d.admitted(run, &driverRoute, ""))
	for _, c := range out.Commands {
		if p, ok := c.Payload.(contract.CommandPayloadStartJob); ok && p.Job.Spec.Agent != nil {
			return p.Job.Spec.Agent.Inputs
		}
	}
	d.t.Fatalf("admitting %s commanded no agent start_job", run)
	return contract.AgentSpecInputs{}
}

// keepsExtendBudgetAnswer reports whether inputs carry the owner's extend_budget answer, its reason and 1800 s.
func keepsExtendBudgetAnswer(in contract.AgentSpecInputs) bool {
	return in.GateAnswer != nil && in.GateAnswer.Option == "extend_budget" && in.GateAnswer.Reason != nil &&
		*in.GateAnswer.Reason == "more time" && in.ExtendBudgetS != nil && *in.ExtendBudgetS == 1800
}

// A run resumed by the owner's answer that fails with a limit is retried by the ladder; the retry, and the retry
// of that retry, still carry the owner's answer and its extend_budget_s, alongside the limit as previous_failure.
func TestARetryOfAnAnsweredRunKeepsTheOwnersAnswer(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	resumed := d.answeredExecute()
	if in := d.startInputs(resumed); !keepsExtendBudgetAnswer(in) || in.PreviousFailure != nil {
		t.Fatalf("the answered run's inputs = %+v, want the extend_budget answer and no previous_failure", in)
	}

	retry := d.limitRetry(resumed)
	in := d.startInputs(retry)
	if !keepsExtendBudgetAnswer(in) {
		t.Errorf("the limit retry lost the owner's answer: gate_answer %+v, extend_budget_s %v", in.GateAnswer, in.ExtendBudgetS)
	}
	if in.PreviousFailure == nil || *in.PreviousFailure != contract.FailureClassLimit {
		t.Errorf("the limit retry's previous_failure = %v, want limit", in.PreviousFailure)
	}

	again := d.limitRetry(retry)
	in = d.startInputs(again)
	if !keepsExtendBudgetAnswer(in) {
		t.Errorf("the second limit retry lost the owner's answer: gate_answer %+v, extend_budget_s %v", in.GateAnswer, in.ExtendBudgetS)
	}
	if in.PreviousFailure == nil || *in.PreviousFailure != contract.FailureClassLimit {
		t.Errorf("the second limit retry's previous_failure = %v, want limit", in.PreviousFailure)
	}
}

// A halt of the limit retry of an answered run requeues the stage; the fresh run the next claim creates keeps the
// owner's answer, in its stage_run.created inputs and its job, with no previous_failure.
func TestAFreshRunAfterAHaltedRetryKeepsTheOwnersAnswer(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	resumed := d.answeredExecute()
	d.startInputs(resumed)
	retry := d.limitRetry(resumed)
	d.startInputs(retry)

	out, err := Halt(d.state, d.input(contract.EventKindSwitchSet, nil, driverOwner, nil), d.env, d.ids)
	if err != nil {
		t.Fatalf("halt: %v", err)
	}
	d.state = out.State
	if n, cause := stopJobs(out); n != 1 || cause != contract.StopCauseHalted {
		t.Fatalf("halt stopped %d runs with cause %q, want the retry with halted", n, cause)
	}
	d.accept(d.ended(retry, stoppedPayload()))
	if d.state.Task.Record.State != contract.TaskStateQueued {
		t.Fatalf("after the halted retry ended the task is %s, want queued", d.state.Task.Record.State)
	}

	created := d.accept(d.input(contract.EventKindTaskClaimed, nil, driverSystem, contract.EventPayloadTaskClaimed{Stage: "execute"}))
	seen := false
	for _, ev := range created.Derived {
		if p, ok := ev.Payload.(contract.EventPayloadStageRunCreated); ok {
			seen = true
			if p.Inputs.GateAnswer == nil || p.Inputs.GateAnswer.Option != "extend_budget" ||
				p.Inputs.ExtendBudgetS == nil || *p.Inputs.ExtendBudgetS != 1800 {
				t.Errorf("stage_run.created inputs = %+v, want the extend_budget answer with 1800", p.Inputs)
			}
		}
	}
	if !seen {
		t.Fatal("the claim created no run")
	}
	in := d.startInputs(d.newestRun())
	if !keepsExtendBudgetAnswer(in) || in.PreviousFailure != nil {
		t.Errorf("the fresh run's inputs = %+v, want the extend_budget answer and no previous_failure", in)
	}
}
