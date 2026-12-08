package step3_test

// implement's rerun through the pure core (task 4555; live hostres #3505: integrate's check failed on the merged tree
// under host load, implement found no defect, re-ran the check green on the unchanged tree, ended done with no change
// and was refused harvest_refused(no_change)). In dev.repo v6 an implement run that answers an integrate run whose
// check failed may end rerun with its evidence and no output: integrate runs again on the change already checked,
// with no check, review or delivery between. The rerun is bounded by integrate's own failed edge: a second red check
// on the merged tree opens its failure gate. rerun anywhere else, with an output or without its evidence is unfit.

import (
	"slices"
	"strconv"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// rerunEvidence is the implementer's typed claim that the merged tree's failure is not its change's.
func rerunEvidence() map[string]any {
	return map[string]any{
		"failed":  "acceptance/step4 TestMergedTree on the merged tree (integrate run's check, exit 3).",
		"reran":   "go test -count=1 ./acceptance/step4/\nmake check",
		"results": "ok  \tacceptance/step4\t229.120s\nmake check exit 0 on the unchanged tree.",
	}
}

// rerunSummary is the rerun result's summary: it describes the rerun, not the change, so the landing never takes it.
const rerunSummary = "No defect in the change: the merged tree's check failed under host load and passes re-run."

// implRerun is a rerun implement result carrying rerunSummary.
func implRerun() map[string]any {
	body := implBody("rerun")
	body["summary"] = rerunSummary
	return body
}

// toRedMergedCheck drives the shipped dev.repo to its first integrate run and ends it failed on the merged commit,
// returning the runs before it and the implement run the failure returns to, admitted.
func toRedMergedCheck(t *testing.T, d *devWorld) (tests, impl, check, integ, again contract.UUID) {
	t.Helper()
	tests, impl, check, integ = toIntegrate(t, d)
	d.admit(integ)
	body := integrateBody("failed", sha("e"), sha("c"))
	d.finish(integ, integrateSchema, contract.StageOutcomeFailed, body, nil)
	again = returnsToImplement(t, d, tests, integ, impl, sha("2"), contract.StageOutcomeFailed, body)
	return tests, impl, check, integ, again
}

// A rerun with its evidence and no output succeeds and runs integrate again at once, holding the repo lease, on the
// commit the check passed with the task's diff base, the delivered branch and the change's own summary in its message;
// its landing ends the task landed after eight runs.
func TestARerunAfterARedMergedCheckRunsIntegrateAgain(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	_, _, check, _, again := toRedMergedCheck(t, d)
	r := d.finish(again, implSchema, "rerun", implRerun(), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("the rerun opened gate %+v\n%s", *g, describe(r.in, r.out))
	}
	rec := d.run(again)
	if rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil || *rec.RoutingKey != "rerun" || rec.Output != nil {
		t.Fatalf("rerun run %s(%v) key %v output %v, want succeeded on rerun with no output\n%s", rec.State,
			rec.FailureClass, rec.RoutingKey, rec.Output, describe(r.in, r.out))
	}
	sameJSON(t, "the rerun's evidence in its result", (*rec.Result)["rerun"], rerunEvidence())

	second := d.next(again, "integrate")
	d.reject(d.admitted(second, false), contract.RejectReasonInvalidTransition)
	job := d.admit(second)
	equal(t, "kind", job.Kind, contract.StageKindIntegrate)
	wantCheckout(t, job, sha("2"), check)
	if base := job.Repos[0].Checkout.DiffBase; base == nil || *base != sha("b") {
		t.Fatalf("second integrate diff base %v, want the task's oldest base %s", base, sha("b"))
	}
	if job.Spec.Integrate == nil {
		t.Fatalf("spec %+v, want the integrate part", job.Spec)
	}
	task := d.task()
	want := task.Spec.Title + "\n\n" + implSummary + "\n\nfaro task #" + strconv.FormatInt(int64(task.Seq), 10)
	equal(t, "the second landing's message, the change's summary and not the rerun's", job.Spec.Integrate.Message, want)
	if b := job.Spec.Integrate.TaskBranch; b == nil || *b != "faro/7-fixture-change" {
		t.Fatalf("task branch %v, want the delivered ref faro/7-fixture-change", b)
	}

	d.finish(second, integrateSchema, contract.StageOutcomeLanded, integrateBody("landed", sha("e"), sha("f")), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
	if len(d.state.Gates) != 0 {
		t.Fatalf("gates %+v, want none", d.state.Gates)
	}
	want8 := []contract.Key{"write_tests", "implement", "check", "review", "deliver", "integrate", "implement", "integrate"}
	if !slices.Equal(stagesOf(d), want8) {
		t.Fatalf("runs %v, want %v", stagesOf(d), want8)
	}
}

// The merged tree's check failing again after the rerun opens the failure gate of integrate's failed edge on the
// second integrate run: one rerun per task, and nothing else runs.
func TestASecondRedMergedCheckAfterARerunOpensTheGate(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	_, _, _, _, again := toRedMergedCheck(t, d)
	d.finish(again, implSchema, "rerun", implRerun(), nil)
	second := d.next(again, "integrate")
	d.admit(second)
	r := d.finish(second, integrateSchema, contract.StageOutcomeFailed, integrateBody("failed", sha("e"), sha("4")), nil)
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the second red merged check created %d runs, want none past the bound", len(created))
	}
	edgeBoundGate(t, d.world, second, "integrate", "failed", "1")
}

// rerun is unfit, failed(invalid_output) behind a failure gate with nothing run after it, when the run answers no
// failed merged check (implement's first run, a conflict, a failed check stage, a review's changes), when its tree
// changed, when its evidence is missing; a done result carrying rerun evidence is unfit too.
func TestRerunOutsideARedMergedCheckIsInvalidOutput(t *testing.T) {
	afterRed := func(t *testing.T, d *devWorld) contract.UUID {
		_, _, _, _, again := toRedMergedCheck(t, d)
		return again
	}
	for _, tc := range []struct {
		name    string
		to      func(t *testing.T, d *devWorld) contract.UUID
		key     contract.StageOutcome
		edit    func(body map[string]any)
		changed bool
	}{
		{"rerun on implement's first run", func(t *testing.T, d *devWorld) contract.UUID {
			tests := d.submit()
			d.admit(tests)
			d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
			impl := d.next(tests, "implement")
			d.admit(impl)
			return impl
		}, "rerun", func(map[string]any) {}, false},
		{"rerun after a conflict", func(t *testing.T, d *devWorld) contract.UUID {
			tests, impl, _, integ := toIntegrate(t, d)
			d.admit(integ)
			body := integrateBody("conflict", sha("e"), "")
			d.finish(integ, integrateSchema, contract.StageOutcomeConflict, body, nil)
			return returnsToImplement(t, d, tests, integ, impl, sha("2"), contract.StageOutcomeConflict, body)
		}, "rerun", func(map[string]any) {}, false},
		{"rerun after a failed check stage", func(t *testing.T, d *devWorld) contract.UUID {
			tests := d.submit()
			d.admit(tests)
			d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
			impl := d.next(tests, "implement")
			d.admit(impl)
			d.finish(impl, implSchema, contract.StageOutcomeDone, implDone(), output(impl, sha("1"), sha("2")))
			check := d.next(impl, "check")
			d.admit(check)
			d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)
			again := d.next(check, "implement")
			d.admit(again)
			return again
		}, "rerun", func(map[string]any) {}, false},
		{"rerun after the change was redone past a red merged check", func(t *testing.T, d *devWorld) contract.UUID {
			again := afterRed(t, d)
			d.finish(again, implSchema, contract.StageOutcomeDone, implDone(), output(again, sha("2"), sha("3")))
			check := d.next(again, "check")
			d.admit(check)
			d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
			review := d.next(check, "review")
			d.admit(review)
			d.finish(review, reviewSchema, "changes",
				reviewBody("changes", finding("core/task/apply.go", 12, "blocking", "Rename it.")), nil)
			third := d.next(review, "implement")
			d.admit(third)
			return third
		}, "rerun", func(map[string]any) {}, false},
		{"rerun on a changed tree", afterRed, "rerun", func(map[string]any) {}, true},
		{"rerun without its evidence", afterRed, "rerun", func(b map[string]any) { b["rerun"] = nil }, false},
		{"rerun with the member missing", afterRed, "rerun", func(b map[string]any) { delete(b, "rerun") }, false},
		{"done carrying rerun evidence", afterRed, contract.StageOutcomeDone,
			func(b map[string]any) { b["rerun"] = rerunEvidence() }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevWorld(t, "dev.repo")
			run := tc.to(t, d)
			body := implBody(string(tc.key))
			tc.edit(body)
			var out *contract.StageOutput
			if tc.changed {
				out = output(run, sha("2"), sha("5"))
			}
			d.finish(run, implSchema, tc.key, body, out)
			wantInvalidOutput(t, d, run)
		})
	}
}

// A rerun after its own question still answers the red merged check: a decision gate between the integrate return
// and the rerun changes nothing, and integrate runs again.
func TestARerunAfterAQuestionStillAnswersTheRedMergedCheck(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	_, _, check, _, again := toRedMergedCheck(t, d)
	d.finish(again, implSchema, contract.StageOutcomeBlocked, implBody("blocked"), nil)
	asked := d.answerAndResume("implement")
	d.admit(asked)
	d.finish(asked, implSchema, "rerun", implRerun(), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("the rerun after a question opened gate %+v", *g)
	}
	second := d.next(asked, "integrate")
	wantCheckout(t, d.admit(second), sha("2"), check)
}
