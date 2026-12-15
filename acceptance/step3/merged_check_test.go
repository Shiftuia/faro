package step3_test

// Integrate reuses the passed check, and a moved main's merged commit goes to its own check stage (task 48775; owner
// 2026-12-14: integrate re-ran the whole check on the host for every task, a second full test run even when main had
// not moved). Through the pure core on the shipped dev.repo v15:
//   - AC-1: integrate runs no check. Its landing names the check run it reuses (checked_by, its job's from_run); a
//     main that moved ends it unchecked with the merged commit recorded as its output, and the merged_check stage
//     checks that commit before integrate runs again on it.
//   - AC-2: the merged check is a run of a check-kind stage on the check capacity, so the queue places it as any check
//     (step6's busy_host_check_test.go), while integrate holds only the light capacity.
//   - AC-3: a landing must name the passed check its job named; a red merged check returns to implement once, on the
//     merged commit, and a second ends the task integrate_failed; main moving a fourth time ends it
//     unchecked_exhausted. Nothing reaches landed without a passed check of its tree.

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// unchecked ends integrate run integ, admitted, unchecked: main moved to main, and the change squashed onto it is the
// merged commit merged, recorded as the run's output. It returns the merged_check run that follows.
func (d *devWorld) unchecked(integ contract.UUID, main, merged contract.GitSHA) contract.UUID {
	d.t.Helper()
	r := d.finish(integ, integrateSchema, "unchecked", integrateBody("unchecked", main, merged), output(integ, main, merged))
	if g := d.openGate(); g != nil {
		d.t.Fatalf("unchecked opened gate %+v\n%s", *g, describe(r.in, r.out))
	}
	rec := d.run(integ)
	if rec.State != contract.StageRunStateSucceeded || rec.Output == nil || rec.Output.Commit != merged || rec.Output.Base != main {
		d.t.Fatalf("unchecked integrate run %s(%v) output %+v, want succeeded recording %s on %s", rec.State, rec.FailureClass,
			rec.Output, merged, main)
	}
	return d.next(integ, "merged_check")
}

// mergedCheckJob admits merged check run m and requires its job to check merged out from integrate run integ, as a
// check job on the check capacity.
func (d *devWorld) mergedCheckJob(m, integ contract.UUID, merged contract.GitSHA) contract.Job {
	d.t.Helper()
	rec := d.run(m)
	if rec.Kind != contract.StageKindCheck {
		d.t.Fatalf("merged_check run kind %s, want check: the queue places a check-kind run as any check", rec.Kind)
	}
	job := d.admit(m)
	equal(d.t, "merged check job kind", job.Kind, contract.StageKindCheck)
	equal(d.t, "merged check capacity", job.Capacity.Key, contract.Key("check"))
	if job.Spec.Check == nil || job.Spec.Integrate != nil || job.Spec.Agent != nil {
		d.t.Fatalf("merged check spec %+v, want the check part alone", job.Spec)
	}
	wantCheckout(d.t, job, merged, integ)
	return job
}

// redMergedCheck ends integrate run integ unchecked (main, merged) and its merged check failed on merged, returning
// the merged check run and the implement run its failure returns to.
func (d *devWorld) redMergedCheck(integ contract.UUID, main, merged contract.GitSHA) (m, impl contract.UUID) {
	d.t.Helper()
	d.admit(integ)
	m = d.unchecked(integ, main, merged)
	d.mergedCheckJob(m, integ, merged)
	d.finish(m, checkSchema, contract.StageOutcomeFailed, checkBody("failed", merged), nil)
	if g := d.openGate(); g != nil {
		d.t.Fatalf("the first red merged check opened gate %+v, want a return to implement", *g)
	}
	return m, d.next(m, "implement")
}

// wantIntegrateJob admits integrate run integ and requires a light job landing commit, the result of check run from,
// diffed from base, with no check part.
func (d *devWorld) wantIntegrateJob(integ, from contract.UUID, commit, base contract.GitSHA) contract.Job {
	d.t.Helper()
	job := d.admit(integ)
	equal(d.t, "integrate capacity", job.Capacity.Key, contract.Key("light"))
	if job.Spec.Integrate == nil || job.Spec.Check != nil {
		d.t.Fatalf("integrate spec %+v, want the integrate part alone: integrate runs no check", job.Spec)
	}
	wantCheckout(d.t, job, commit, from)
	if got := job.Repos[0].Checkout.DiffBase; got == nil || *got != base {
		d.t.Fatalf("integrate diff base %v, want %s", got, base)
	}
	return job
}

// AC-1, equal tree: main did not move, so integrate lands the commit the check passed without any check of its own;
// its landing names that check run as checked_by and the task ends landed with no merged_check run.
func TestIntegrateOnAnUnmovedMainLandsReusingTheCheck(t *testing.T) {
	d := newDevWorldV9(t)
	_, review := v9ToReview(t, d)
	check := d.passedCheck()
	integ := v9ApproveAndDeliver(t, d, review, sha("2"))
	d.wantIntegrateJob(integ, check, sha("2"), sha("b"))
	d.land(integ, sha("b"), sha("f"))
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
	if rec := d.run(integ); rec.Result == nil || (*rec.Result)["checked_by"] != string(check) {
		t.Fatalf("stored landing %v, want checked_by the check run %s", rec.Result, check)
	}
	if want := []contract.Key{"write_tests", "implement", "check", "review", "deliver", "integrate"}; !slices.Equal(stagesOf(d), want) {
		t.Fatalf("runs %v, want %v: no merged check when main did not move", stagesOf(d), want)
	}
}

// AC-1, different tree: main moved, so integrate ends unchecked with the merged commit as its output; merged_check
// checks that commit out and passes; integrate runs again on it (from_run the merged check, diffed from the main it was
// built on, the change's summary still in the message) and lands, naming the merged check as checked_by.
func TestAMovedMainSendsTheMergedCommitToTheMergedCheckThenLands(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	first := d.wantIntegrateJob(integ, d.passedCheck(), sha("2"), sha("b"))
	m := d.unchecked(integ, sha("e"), sha("c"))
	d.mergedCheckJob(m, integ, sha("c"))
	d.finish(m, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("c")), nil)

	again := d.next(m, "integrate")
	job := d.wantIntegrateJob(again, m, sha("c"), sha("e"))
	equal(t, "the second landing's message", job.Spec.Integrate.Message, first.Spec.Integrate.Message)
	if c := job.Spec.Integrate.TaskBranchCommit; c == nil || *c != sha("2") {
		t.Fatalf("task branch commit %v, want the delivered commit %s, not the merged one", c, sha("2"))
	}
	d.finish(again, integrateSchema, contract.StageOutcomeLanded, landedBody(sha("e"), sha("f"), m), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
	want := []contract.Key{"write_tests", "implement", "check", "review", "deliver", "integrate", "merged_check", "integrate"}
	if !slices.Equal(stagesOf(d), want) {
		t.Fatalf("runs %v, want %v", stagesOf(d), want)
	}
}

// A landing after a merged check must name that merged check: the change's own earlier check passed another tree.
func TestALandingAfterAMergedCheckNamingTheEarlierCheckIsInvalidOutput(t *testing.T) {
	d := newDevWorldV9(t)
	_, review := v9ToReview(t, d)
	check := d.passedCheck()
	integ := v9ApproveAndDeliver(t, d, review, sha("2"))
	d.admit(integ)
	m := d.unchecked(integ, sha("e"), sha("c"))
	d.admit(m)
	d.finish(m, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("c")), nil)
	again := d.next(m, "integrate")
	d.admit(again)
	d.finish(again, integrateSchema, contract.StageOutcomeLanded, landedBody(sha("e"), sha("f"), check), nil)
	wantInvalidOutput(t, d, again)
}

// Main moving again while a merged check runs sends the newer merged commit to another merged check, at most three
// times per task: the fourth unchecked ends the task unchecked_exhausted with no gate and no run, its delivery_ref the
// newest merged commit.
func TestMainMovingAFourthTimeEndsTheTaskUncheckedExhausted(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	mains, merged := []string{"a", "c", "e"}, []string{"5", "6", "7"}
	for i := range mains {
		d.admit(integ)
		m := d.unchecked(integ, sha(mains[i]), sha(merged[i]))
		d.mergedCheckJob(m, integ, sha(merged[i]))
		d.finish(m, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha(merged[i])), nil)
		integ = d.next(m, "integrate")
	}
	d.admit(integ)
	r := d.finish(integ, integrateSchema, "unchecked", integrateBody("unchecked", sha("f"), sha("8")), output(integ, sha("f"), sha("8")))
	wantExhaustedEnd(t, d, r, "unchecked_exhausted", integ, sha("8"))
}

// AC-3: a red merged check returns to implement with that check's verdict as its input, its checkout the merged
// commit integrate recorded (the change on the moved main), and implement may end rerun there on an unchanged tree. The
// fix is checked, reviewed and delivered; the next integrate squashes it from the main the merged commit was built on.
func TestARedMergedCheckReturnsToImplementOnTheMergedCommit(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	m, impl := d.redMergedCheck(integ, sha("e"), sha("c"))
	job := d.admit(impl)
	stageResultFrom(t, job, m, "merged_check", contract.StageOutcomeFailed)
	wantCheckout(t, job, sha("c"), integ)
	if rule := job.Spec.Agent.Outcomes["rerun"]; !rule.Allowed {
		t.Fatalf("implement job rule for rerun after a red merged check %+v, want allowed", rule)
	}

	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, sha("c"), sha("3")))
	check := d.next(impl, "check")
	wantCheckout(t, d.admit(check), sha("3"), impl)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
	again := v9ApproveAndDeliver(t, d, d.next(check, "review"), sha("3"))
	d.wantIntegrateJob(again, check, sha("3"), sha("e"))
	d.land(again, sha("e"), sha("f"))
	outcomeIs(t, d.world, "landed")
}

// AC-3: a second red merged check passes the bound of one: the task ends integrate_failed, its delivery_ref the newest
// merged commit, with no gate and no run.
func TestASecondRedMergedCheckEndsTheTaskIntegrateFailed(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	_, impl := d.redMergedCheck(integ, sha("e"), sha("c"))
	d.admit(impl)
	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, sha("c"), sha("3")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
	again := v9ApproveAndDeliver(t, d, d.next(check, "review"), sha("3"))
	d.admit(again)
	m := d.unchecked(again, sha("a"), sha("d"))
	d.admit(m)
	r := d.finish(m, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("d")), nil)
	wantExhaustedEnd(t, d, r, "integrate_failed", again, sha("d"))
}
