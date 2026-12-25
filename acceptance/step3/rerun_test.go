package step3_test

// implement's rerun through the pure core (task 4555; live hostres #3505: the check of the merged tree failed under
// host load, implement found no defect and ended done with no change, refused harvest_refused(no_change)). Since
// task 48775 the merged tree's check is the merged_check stage: an implement run that answers a failed merged check
// may end rerun with its evidence and no output, and the merged check runs again on the same merged commit, with no
// check, review or delivery between. The rerun is bounded by merged_check's own failed edge: a second red merged
// check passes its bound. rerun anywhere else, with an output or without its evidence is unfit.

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

// toRedMergedCheck drives d to its first integrate run, ends it unchecked (main e, merged commit c) and the merged
// check of c failed, returning the runs before it, the merged check and the implement run the failure returns to,
// admitted: its input the merged check's verdict, its checkout the merged commit and the tests' output protected.
func toRedMergedCheck(t *testing.T, d *devWorld) (tests, impl, integ, merged, again contract.UUID) {
	t.Helper()
	tests, impl, _, integ = toIntegrate(t, d)
	merged, again = d.redMergedCheck(integ, sha("e"), sha("c"))
	job := d.admit(again)
	stageResultFrom(t, job, merged, "merged_check", contract.StageOutcomeFailed)
	wantCheckout(t, job, sha("c"), integ)
	return tests, impl, integ, merged, again
}

// A rerun with its evidence and no output succeeds and runs the merged check again at once on the same merged commit;
// its pass runs integrate on that commit, with the delivered branch and the change's own summary in its message, and
// the landing ends the task landed.
func TestARerunAfterARedMergedCheckRunsTheMergedCheckAgain(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, integ, _, again := toRedMergedCheck(t, d)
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

	recheck := d.next(again, "merged_check")
	d.mergedCheckJob(recheck, integ, sha("c"))
	d.finish(recheck, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("c")), nil)
	second := d.next(recheck, "integrate")
	d.reject(d.admitted(second, false), contract.RejectReasonInvalidTransition)
	job := d.wantIntegrateJob(second, recheck, sha("c"), sha("e"))
	equal(t, "kind", job.Kind, contract.StageKindIntegrate)
	if job.Spec.Integrate == nil || len(job.Spec.Integrate.Members) != 1 {
		t.Fatalf("spec %+v, want the integrate part with 1 member", job.Spec)
	}
	task := d.task()
	want := task.Spec.Title + "\n\n" + implSummary + "\n\nfaro task #" + strconv.FormatInt(int64(task.Seq), 10)
	member := job.Spec.Integrate.Members[0]
	equal(t, "the second landing's message, the change's summary and not the rerun's", member.Message, want)
	if b := member.TaskBranch; b == nil || *b != "faro/7-fixture-change" {
		t.Fatalf("task branch %v, want the delivered ref faro/7-fixture-change", b)
	}

	d.finish(second, integrateSchema, contract.StageOutcomeLanded, landedBody(sha("e"), sha("f"), recheck), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "landed")
	if len(d.state.Gates) != 0 {
		t.Fatalf("gates %+v, want none", d.state.Gates)
	}
	runs := []contract.Key{"write_tests", "implement", "check", "review", "deliver", "integrate", "merged_check", "implement",
		"merged_check", "integrate"}
	if !slices.Equal(stagesOf(d), runs) {
		t.Fatalf("runs %v, want %v", stagesOf(d), runs)
	}
}

// The merged check failing again after the rerun passes the bound of merged_check's failed edge, here (v8's
// fixture) its failure gate on the second merged check run: one rerun per task, and nothing else runs.
func TestASecondRedMergedCheckAfterARerunOpensTheGate(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, _, _, again := toRedMergedCheck(t, d)
	d.finish(again, implSchema, "rerun", implRerun(), nil)
	second := d.next(again, "merged_check")
	d.admit(second)
	r := d.finish(second, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("c")), nil)
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the second red merged check created %d runs, want none past the bound", len(created))
	}
	edgeBoundGate(t, d.world, second, "merged_check", "failed", "1")
}

// rerun is unfit, failed(invalid_output) with nothing run after it, when the run answers no failed merged check
// (implement's first run, a conflict, a failed check stage, a review's changes), when its tree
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
			d.finish(again, implSchema, contract.StageOutcomeDone, implDone(), output(again, sha("c"), sha("3")))
			check := d.next(again, "check")
			d.admit(check)
			d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
			review := d.next(check, "review")
			d.admit(review)
			d.finish(review, reviewSchemaOf(d), "changes",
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
			d := newDevWorldV8(t)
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

// A rerun after its own question still answers the red merged check: a decision gate between the merged check's
// return and the rerun changes nothing, and the merged check runs again on the same merged commit.
func TestARerunAfterAQuestionStillAnswersTheRedMergedCheck(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, integ, _, again := toRedMergedCheck(t, d)
	d.finish(again, implSchema, contract.StageOutcomeBlocked, implBody("blocked"), nil)
	asked := d.answerAndResume("implement")
	d.admit(asked)
	d.finish(asked, implSchema, "rerun", implRerun(), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("the rerun after a question opened gate %+v", *g)
	}
	d.mergedCheckJob(d.next(asked, "merged_check"), integ, sha("c"))
}
