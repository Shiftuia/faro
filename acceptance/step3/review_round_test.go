package step3_test

// A later review round judges what changed since the round before and that round's findings, not the whole change
// afresh (task 14505): the round's job carries the earlier review's stored result as inputs.previous_review and the
// commit that review read as its checkout's delta_base, beside the unchanged diff_base the whole change is measured
// from. A stage's first round, and every job of another stage, carries neither.

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// reviewResult is the stage_result a review run of d's declaration stores as body, in a later job's inputs.
func reviewResult(d *devWorld, run contract.UUID, key contract.StageOutcome, body map[string]any) contract.StageResult {
	return contract.StageResult{Stage: "review", StageRunID: run, Schema: reviewSchemaOf(d), RoutingKey: key,
		Body: contract.StageResultBody(body)}
}

// wantFirstRound requires job to carry no earlier review and no delta base.
func wantFirstRound(t *testing.T, what string, job contract.Job) {
	t.Helper()
	if got := job.Spec.Agent.Inputs.PreviousReview; got != nil {
		t.Fatalf("%s inputs previous_review %+v, want none", what, *got)
	}
	if co := job.Repos[0].Checkout; co != nil && co.DeltaBase != nil {
		t.Fatalf("%s checkout delta_base %s, want none", what, *co.DeltaBase)
	}
}

// wantLaterRound requires a review job of a later round: checkout commit from run, diff_base the task's base b, the
// delta from deltaBase, the commit the earlier round read, and that round's whole stored result as previous_review.
func wantLaterRound(t *testing.T, what string, job contract.Job, commit contract.GitSHA, run contract.UUID,
	deltaBase contract.GitSHA, previous contract.StageResult) {
	t.Helper()
	wantCheckout(t, job, commit, run)
	co := job.Repos[0].Checkout
	if co.DiffBase == nil || *co.DiffBase != sha("b") {
		t.Fatalf("%s diff_base %v, want %s: the whole change stays measured from the task's base", what, co.DiffBase, sha("b"))
	}
	if co.DeltaBase == nil || *co.DeltaBase != deltaBase {
		t.Fatalf("%s delta_base %v, want %s, the commit the earlier round read", what, co.DeltaBase, deltaBase)
	}
	got := job.Spec.Agent.Inputs.PreviousReview
	if got == nil {
		t.Fatalf("%s inputs carry no previous_review, want run %s's result", what, previous.StageRunID)
	}
	sameJSON(t, what+" inputs previous_review", *got, previous)
}

// AC-1: round 1 reads commit 2 with nothing earlier. Its changes go to implement (2 → 3), whose check fails, and a
// second fix (3 → 4) passes: round 2 reads 4 with the delta from 2, the commit round 1 read (not 3, an output no round
// read), and round 1's findings; its own stage input stays the implement result that explains the tree. Round 3 reads
// round 2's findings and the delta from 4. The implement jobs between carry neither.
func TestALaterReviewRoundReadsThePreviousFindingsAndTheDeltaSinceTheCommitItRead(t *testing.T) {
	d := newDevWorldV9(t)
	_, first := v9ToReview(t, d)
	wantFirstRound(t, "round 1 review", d.admit(first))
	roundOne := reviewBody("changes", finding("src/cap.go", 12, "blocking", "The cap is never applied to the note."))
	d.finish(first, reviewSchemaOf(d), "changes", roundOne, nil)

	fix := d.next(first, "implement")
	wantFirstRound(t, "implement after round 1", d.admit(fix))
	d.finish(fix, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(fix, sha("2"), sha("3")))
	check := d.next(fix, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("3")), nil)
	again := d.next(check, "implement")
	d.admit(again)
	d.finish(again, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(again, sha("3"), sha("4")))
	check = d.next(again, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("4")), nil)

	second := d.next(check, "review")
	job := d.admit(second)
	wantLaterRound(t, "round 2 review", job, sha("4"), again, sha("2"), reviewResult(d, first, "changes", roundOne))
	stageResultFrom(t, job, again, "implement", contract.StageOutcomeDone)
	roundTwo := reviewBody("changes", finding("src/cap.go", 14, "blocking", "The cap is applied after the write."))
	d.finish(second, reviewSchemaOf(d), "changes", roundTwo, nil)

	fix = d.next(second, "implement")
	wantFirstRound(t, "implement after round 2", d.admit(fix))
	d.finish(fix, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(fix, sha("4"), sha("5")))
	check = d.next(fix, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("5")), nil)
	wantLaterRound(t, "round 3 review", d.admit(d.next(check, "review")), sha("5"), fix, sha("4"),
		reviewResult(d, second, "changes", roundTwo))
}
