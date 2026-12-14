package step3_test

// The explicit rebase base through the pure core (explicit-rebase-base): an implement job whose input is an integrate
// conflict carries dev.rebase, onto the conflict's main from the task's diff base, and every diff_base is the root of
// the newest output's chain of bases through the task's outputs, never a scan of integrate results. The shipped
// dev.repo walks from tests (b → 1) and code (1 → 2) to its first integrate as integrate_test.go's toIntegrate does.

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// wantRebase requires job's dev block to carry dev.rebase onto onto from from.
func wantRebase(t *testing.T, job contract.Job, onto, from contract.GitSHA) {
	t.Helper()
	if job.Dev == nil || job.Dev.Rebase == nil || job.Dev.Rebase.Onto != onto || job.Dev.Rebase.From != from {
		t.Fatalf("job dev %+v, want dev.rebase onto %s from %s", job.Dev, onto, from)
	}
	if job.Dev.Start != nil {
		t.Fatalf("start job dev.start %s, want none before Prepare", *job.Dev.Start)
	}
}

// wantNoRebase requires job to carry no dev.rebase.
func wantNoRebase(t *testing.T, job contract.Job, what string) {
	t.Helper()
	if job.Dev != nil && job.Dev.Rebase != nil {
		t.Fatalf("%s job dev.rebase %+v, want none: only a job whose input is an integrate result rebases", what, *job.Dev.Rebase)
	}
}

// wantDiffBase requires job's checkout to name base as its diff_base.
func wantDiffBase(t *testing.T, job contract.Job, what string, base contract.GitSHA) {
	t.Helper()
	if c := job.Repos[0].Checkout; c == nil || c.DiffBase == nil || *c.DiffBase != base {
		t.Fatalf("%s checkout %+v, want diff base %s, the root of the newest output's chain", what, c, base)
	}
}

// reviewedAndDelivered drives a check of commit after run impl, an approving review (its job returned) and a delivery
// to the integrate run that follows.
func reviewedAndDelivered(t *testing.T, d *devWorld, impl contract.UUID, commit contract.GitSHA) (review contract.Job, integ contract.UUID) {
	t.Helper()
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", commit), nil)
	rev := d.next(check, "review")
	review = d.admit(rev)
	d.finish(rev, reviewSchemaOf(d), "approve", reviewBody("approve"), nil)
	deliver := d.next(rev, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(commit), nil)
	return review, d.next(deliver, "integrate")
}

// conflictOnE ends the first integrate run of toIntegrate in a conflict naming main's commit e, and returns the
// implement run that takes it as its input with that run's job.
func conflictOnE(t *testing.T, d *devWorld) (tests, impl, again contract.UUID, job contract.Job) {
	t.Helper()
	tests, impl, _, integ := toIntegrate(t, d)
	d.admit(integ)
	d.finish(integ, integrateSchema, contract.StageOutcomeConflict, integrateBody("conflict", sha("e"), ""), nil)
	again = d.next(integ, "implement")
	return tests, impl, again, d.admit(again)
}

// The implement run that takes an integrate conflict as its input rebases: its job checks out the newest implement
// output and carries dev.rebase onto the conflict's main e from the task's diff base b. No earlier job rebases; the
// implement run a red merged check returns to rebases, if at all, onto that result's main e from b.
func TestAnImplementJobAfterAConflictCarriesItsRebase(t *testing.T) {
	t.Run("a conflict", func(t *testing.T) {
		d := newDevWorldV8(t)
		tests := d.submit()
		wantNoRebase(t, d.admit(tests), "write_tests")
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		impl := d.next(tests, "implement")
		wantNoRebase(t, d.admit(impl), "the first implement")
		d.finish(impl, implSchema, contract.StageOutcomeDone, implDone(), output(impl, sha("1"), sha("2")))
		review, integ := reviewedAndDelivered(t, d, impl, sha("2"))
		wantNoRebase(t, review, "review")
		d.admit(integ)
		d.finish(integ, integrateSchema, contract.StageOutcomeConflict, integrateBody("conflict", sha("e"), ""), nil)
		again := d.next(integ, "implement")
		job := d.admit(again)
		wantCheckout(t, job, sha("2"), impl)
		wantRebase(t, job, sha("e"), sha("b"))
	})
	t.Run("a red merged check", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, impl, _, integ := toIntegrate(t, d)
		d.admit(integ)
		d.finish(integ, integrateSchema, contract.StageOutcomeFailed, integrateBody("failed", sha("e"), sha("c")), nil)
		again := d.next(integ, "implement")
		job := d.admit(again)
		wantCheckout(t, job, sha("2"), impl)
		// Task 20162 leaves the rebase after a red merged check to the implementation: the harvest no longer refuses
		// what the run takes from main either way. When the job does rebase, it is onto that result's main e from the
		// task's diff base b, as after a conflict.
		if job.Dev != nil && job.Dev.Rebase != nil {
			wantRebase(t, job, sha("e"), sha("b"))
		}
	})
}

// Every diff_base is the root of the newest output's chain: follow each output's base while it is another recorded
// output's commit of the task. An output recorded on a conflict's main roots every later review and integrate there,
// through a review's changes and a decision gate alike; a rebased check's output roots the landing at main's pin;
// and an output whose base no output of the task holds roots there with no integrate result in the history at all.
func TestDiffBaseIsTheRootOfTheNewestOutputsChain(t *testing.T) {
	t.Run("an output on a conflict's main", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, _, again, _ := conflictOnE(t, d)
		d.finish(again, implSchema, contract.StageOutcomeDone, implDone(), output(again, sha("e"), sha("3")))
		check := d.next(again, "check")
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
		rev := d.next(check, "review")
		wantDiffBase(t, d.admit(rev), "the review after the return", sha("e"))
		d.finish(rev, reviewSchemaOf(d), "changes", reviewBody("changes", finding("core/task/apply.go", 42, "blocking", "Still wrong.")), nil)

		fix := d.next(rev, "implement")
		job := d.admit(fix)
		wantCheckout(t, job, sha("3"), again)
		wantNoRebase(t, job, "the implement after a review's changes")
		d.finish(fix, implSchema, contract.StageOutcomeDone, implDone(), output(fix, sha("3"), sha("4")))
		review, integ := reviewedAndDelivered(t, d, fix, sha("4"))
		wantDiffBase(t, review, "the second review", sha("e"))
		wantDiffBase(t, d.admit(integ), "the second integrate", sha("e"))
	})
	t.Run("a returned run that asked a question", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, _, asked, _ := conflictOnE(t, d)
		d.finish(asked, implSchema, contract.StageOutcomeBlocked, implBody("blocked"), output(asked, sha("e"), sha("3")))
		g := d.openGate()
		if g == nil || g.Kind != contract.GateKindDecision {
			t.Fatalf("open gate %+v, want implement's decision gate", g)
		}
		d.advance(time.Minute)
		d.accept(d.answered(g.ID, "ours", reviewer))
		d.advance(time.Second)
		d.accept(d.claimed("implement"))
		resumed := d.next(asked, "implement")
		job := d.admit(resumed)
		wantCheckout(t, job, sha("3"), asked)
		wantNoRebase(t, job, "the resumed implement")
		d.finish(resumed, implSchema, contract.StageOutcomeDone, implDone(), output(resumed, sha("3"), sha("4")))
		review, integ := reviewedAndDelivered(t, d, resumed, sha("4"))
		wantDiffBase(t, review, "the review after the question", sha("e"))
		wantDiffBase(t, d.admit(integ), "the integrate after the question", sha("e"))
	})
	t.Run("a rebased check's output", rebasedCheckRootsTheLanding)
	t.Run("no integrate result", func(t *testing.T) {
		d := newDevWorldV8(t)
		tests := d.submit()
		d.admit(tests)
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		impl := d.next(tests, "implement")
		d.admit(impl)
		// An output recorded on a commit no output of the task holds: the chain stops there, at a, not at the tests' b.
		d.finish(impl, implSchema, contract.StageOutcomeDone, implDone(), output(impl, sha("a"), sha("2")))
		review, integ := reviewedAndDelivered(t, d, impl, sha("2"))
		wantDiffBase(t, review, "the review", sha("a"))
		wantDiffBase(t, d.admit(integ), "the integrate", sha("a"))
	})
}

// rebasedCheckRootsTheLanding: a check rebased by rebase_retry records its output on main's pin 8; the integrate that
// lands it measures from 8, not from the tests' base b.
func rebasedCheckRootsTheLanding(t *testing.T) {
	d := newDevWorldV8(t)
	tests := d.submit()
	d.admit(tests)
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl := d.next(tests, "implement")
	d.admit(impl)
	d.finish(impl, implSchema, contract.StageOutcomeDone, implDone(), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.failRun(check, contract.FailureClassToolchainMissing)
	rebased := d.answerGate(rebaseOption(t), "check")
	wantRebasing(t, d.admit(rebased), sha("2"), impl, sha("b"), true)
	onMain := output(rebased, sha("8"), sha("9"))
	d.finish(rebased, checkSchema, contract.StageOutcomePassed, checkBody("passed", onMain.Commit), onMain)
	rev := d.next(rebased, "review")
	d.admit(rev)
	d.finish(rev, reviewSchemaOf(d), "approve", reviewBody("approve"), nil)
	deliver := d.next(rev, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(onMain.Commit), nil)
	integ := d.next(deliver, "integrate")
	job := d.admit(integ)
	wantCheckout(t, job, sha("9"), rebased)
	wantDiffBase(t, job, "the integrate after a rebased check", sha("8"))
}
