package step3_test

// A limit end's partial commit through the pure core (task 58970): an rw-main run that ends failed(limit) carrying a
// partial_output records it apart from its output, and the stage's next attempt checks out that partial with a
// continuation naming the stage's original base and start and the stopped run's cli and model, never a rebase. Only
// the newest earlier run of the stage decides: a later run without a partial makes the next attempt fresh again. The
// final output keeps the stage's original base, so the review's diff base is what a fresh run's would be.

import (
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// partialAt is the partial_output a limit end of run carries: commit cut from base (and start, when not nil), held by
// the run's own out ref.
func partialAt(run contract.UUID, base, commit contract.GitSHA, start *contract.GitSHA) *contract.PartialOutput {
	return &contract.PartialOutput{RepoID: "hostres", Base: base, Start: start, Commit: commit,
		Ref: "refs/faro/out/" + hex(run)}
}

// limited starts run (already admitted) and ends it failed(limit) with resetsAt (nil: none) carrying partial (nil:
// none).
func (d *devWorld) limited(run contract.UUID, partial *contract.PartialOutput, resetsAt *time.Time) result {
	d.t.Helper()
	d.advance(time.Second)
	d.accept(d.started(run, d.newLeaseRef(run)))
	d.advance(time.Minute)
	in := d.endedFail(run, contract.FailureClassLimit, d.sig(), resetsAt)
	p := in.Payload.(contract.EventPayloadStageRunEnded)
	p.Failure.PartialOutput = partial
	in.Payload = p
	return d.accept(in)
}

// limitedInAnHour is limited with a reset an hour on: with the one configured account the ladder waits for it and
// the class stays limit.
func (d *devWorld) limitedInAnHour(run contract.UUID, partial *contract.PartialOutput) result {
	d.t.Helper()
	reset := d.now.Add(time.Hour)
	return d.limited(run, partial, &reset)
}

// admitRetry admits a retry once its retry_after has come and returns its start job.
func (d *devWorld) admitRetry(run contract.UUID) contract.Job {
	d.t.Helper()
	if ra := d.run(run).RetryAfter; ra != nil {
		if at := parseTS(d.t, *ra); at.After(d.now) {
			d.now = at
		}
	}
	return d.admit(run)
}

// wantContinuation requires job to check out the partial commit from run from with a continuation naming base, start
// and the fixture route's cli and model, and to rebase nothing.
func wantContinuation(t *testing.T, job contract.Job, commit contract.GitSHA, from contract.UUID, base contract.GitSHA,
	start *contract.GitSHA) {
	t.Helper()
	wantCheckout(t, job, commit, from)
	c := job.Repos[0].Checkout
	k := c.Continuation
	if k == nil || k.Base != base || k.CLI != "subscription" || k.Model != "primary-model" ||
		(k.Start == nil) != (start == nil) || (start != nil && *k.Start != *start) {
		t.Fatalf("checkout continuation %+v, want base %s, start %v, cli subscription, model primary-model", k, base, start)
	}
	if c.Rebase != nil || c.DiffBase != nil || c.DeltaBase != nil {
		t.Fatalf("continuation checkout %+v, want no rebase, diff base or delta base", *c)
	}
	if job.Dev == nil {
		t.Fatal("the continuation job has no dev block")
	}
	if job.Dev.Rebase != nil {
		t.Fatalf("continuation job dev.rebase %+v, want none: the partial already holds the rebased change", *job.Dev.Rebase)
	}
}

// wantFresh requires job to check out the tests' output (1 from run tests) with no continuation.
func wantFresh(t *testing.T, job contract.Job, tests contract.UUID) {
	t.Helper()
	wantCheckout(t, job, sha("1"), tests)
	if k := job.Repos[0].Checkout.Continuation; k != nil {
		t.Fatalf("checkout continuation %+v, want none: the stage's newest run left no partial", *k)
	}
}

// The limited run records its partial apart from its output; the next attempt continues from the partial with the
// stage's original base (the tests' commit 1) and previous_failure limit, its done output keeps base 1, and the
// review that follows reads the same diff base b as after a fresh run.
func TestALimitedRunsNextAttemptContinuesFromItsPartial(t *testing.T) {
	d := newDevWorldV9(t)
	tests, impl := v9Tests(t, d)
	fresh := d.admit(impl)
	wantFresh(t, fresh, tests)
	partial := partialAt(impl, sha("1"), sha("9"), nil)
	d.limitedInAnHour(impl, partial)

	rec := d.run(impl)
	if rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassLimit {
		t.Fatalf("the limited run ended %s(%s), want failed(limit)", rec.State, optional(rec.FailureClass))
	}
	if rec.PartialOutput == nil || *rec.PartialOutput != *partial {
		t.Fatalf("the limited run's partial_output %+v, want %+v", rec.PartialOutput, *partial)
	}
	if rec.Output != nil {
		t.Fatalf("the limited run recorded output %+v, want none: a partial is never the stage's output", *rec.Output)
	}

	next := d.next(impl, "implement")
	job := d.admitRetry(next)
	wantContinuation(t, job, sha("9"), impl, sha("1"), nil)
	if pf := job.Spec.Agent.Inputs.PreviousFailure; pf == nil || *pf != contract.FailureClassLimit {
		t.Fatalf("continuation previous_failure %v, want limit", pf)
	}
	if !slices.Equal(job.Dev.ProtectedOutputs, fresh.Dev.ProtectedOutputs) {
		t.Fatalf("continuation protected outputs %+v, want the fresh attempt's %+v", job.Dev.ProtectedOutputs,
			fresh.Dev.ProtectedOutputs)
	}

	d.finish(next, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(next, sha("1"), sha("2")))
	check := d.next(next, "check")
	wantCheckout(t, d.admit(check), sha("2"), next)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	review := d.next(check, "review")
	rj := d.admit(review)
	wantCheckout(t, rj, sha("2"), next)
	if base := rj.Repos[0].Checkout.DiffBase; base == nil || *base != sha("b") {
		t.Fatalf("review diff base %v, want b: the continuation's output keeps the stage's original base", base)
	}
}

// Limit after limit continues from the newest partial: each attempt's partial holds all the work so far from the
// stage's original base.
func TestLimitAfterLimitContinuesFromTheNewestPartial(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	d.limitedInAnHour(impl, partialAt(impl, sha("1"), sha("9"), nil))
	second := d.next(impl, "implement")
	wantContinuation(t, d.admitRetry(second), sha("9"), impl, sha("1"), nil)
	d.limitedInAnHour(second, partialAt(second, sha("1"), sha("8"), nil))
	third := d.next(second, "implement")
	wantContinuation(t, d.admitRetry(third), sha("8"), second, sha("1"), nil)
}

// A limit end without a partial (an unchanged tree, or a refused harvest) leaves the next attempt today's checkout.
func TestALimitWithoutAPartialRetriesFresh(t *testing.T) {
	d := newDevWorldV9(t)
	tests, impl := v9Tests(t, d)
	d.admit(impl)
	d.limitedInAnHour(impl, nil)
	if p := d.run(impl).PartialOutput; p != nil {
		t.Fatalf("a limit end without a partial recorded %+v", *p)
	}
	wantFresh(t, d.admitRetry(d.next(impl, "implement")), tests)
}

// A non-limit failure after a limited run breaks the continuation: the attempt after it starts fresh, as the
// stage's newest earlier run left no partial.
func TestANonLimitFailureAfterAPartialRetriesFresh(t *testing.T) {
	d := newDevWorldV9(t)
	tests, impl := v9Tests(t, d)
	d.admit(impl)
	d.limitedInAnHour(impl, partialAt(impl, sha("1"), sha("9"), nil))
	second := d.next(impl, "implement")
	wantContinuation(t, d.admitRetry(second), sha("9"), impl, sha("1"), nil)
	d.advance(time.Second)
	d.accept(d.started(second, d.newLeaseRef(second)))
	d.advance(time.Minute)
	d.accept(d.endedFail(second, contract.FailureClassTransient, d.sig(), nil))
	wantFresh(t, d.admitRetry(d.next(second, "implement")), tests)
}

// A limit with no route left and no reset counts as protocol_error and opens a failure gate; the run still keeps its
// partial, and the gate's retry continues from it.
func TestAGateRetryAfterALimitTurnedProtocolErrorContinues(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	partial := partialAt(impl, sha("1"), sha("9"), nil)
	d.limited(impl, partial, nil)
	rec := d.run(impl)
	if rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassProtocolError {
		t.Fatalf("the limited run ended %s(%s), want failed(protocol_error) with no route and no reset left",
			rec.State, optional(rec.FailureClass))
	}
	if rec.PartialOutput == nil || *rec.PartialOutput != *partial {
		t.Fatalf("the run's partial_output %+v, want %+v kept through the reclassification", rec.PartialOutput, *partial)
	}
	retried := d.retryGate("implement")
	wantContinuation(t, d.admit(retried), sha("9"), impl, sha("1"), nil)
}

// An implement run that took an integrate conflict as its input rebased (base e, start s); when its limit leaves a
// partial, the next attempt continues from it with base e and start s and carries no dev.rebase, though its input is
// still the conflict. Its output on e roots the review's diff there, as a rebased run's own would.
func TestAContinuationAfterAConflictKeepsTheRebasedBaseAndStartAndDoesNotRebase(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, again, job := conflictOnE(t, d)
	wantRebase(t, job, sha("e"), sha("b"))
	start := sha("5")
	d.limitedInAnHour(again, partialAt(again, sha("e"), sha("9"), &start))
	next := d.next(again, "implement")
	cont := d.admitRetry(next)
	stageResultFrom(t, cont, job.Spec.Agent.Inputs.StageResult.StageRunID, "integrate", contract.StageOutcomeConflict)
	wantContinuation(t, cont, sha("9"), again, sha("e"), &start)

	d.finish(next, implSchema, contract.StageOutcomeDone, implDone(), output(next, sha("e"), sha("3")))
	check := d.next(next, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
	wantDiffBase(t, d.admit(d.next(check, "review")), "the review after the continuation", sha("e"))
}
