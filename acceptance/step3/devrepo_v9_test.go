package step3_test

// dev.repo v9 through the pure core (task 8794, an owner decision of 2026-12-10: a gate is for authority, not
// information). The implementer may change the tests: no implement job protects the test author's output and no
// outcome returns a test edit. What the implementer's change does to the tests reaches the review as typed input
// instead (each recorded output's test_weakening). Every exhausted bound ends the task with a named outcome, the newest
// recorded output named in the outcome's delivery_ref so a resubmit can continue from it, and budget_exhausted ends
// the task done(failed) unless its spec asks for the gate. implement's recheck answers a failed check with no change
// and runs the check again on the same tree, once per task. A task pinned to v8 keeps v8's rules.

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// implSchemaOf is the implement schema d's declaration names: faro/result.implement.v5 (result.implement.v4 with the
// outcome recheck and its member) for v9 and v10, its successor faro/result.implement.v6 for v11.
func implSchemaOf(d *devWorld) contract.OutputContract {
	d.t.Helper()
	s, ok := d.env.Graph.Stage("implement")
	if !ok || s.Agent == nil {
		d.t.Fatalf("%s v%d has no implement agent stage", d.ref.Name, d.ref.Version)
	}
	return s.Agent.ResultSchema
}

// reviewSchemaOf is the review schema d's declaration names: faro/result.review.v2 up to dev.repo v11,
// faro/result.review.v3 (with redesign) from v13.
func reviewSchemaOf(d *devWorld) contract.OutputContract {
	d.t.Helper()
	s, ok := d.env.Graph.Stage("review")
	if !ok || s.Agent == nil {
		d.t.Fatalf("%s v%d has no review agent stage", d.ref.Name, d.ref.Version)
	}
	return s.Agent.ResultSchema
}

// flakyTest is the test a recheck holds flaky.
const flakyTest = "./acceptance/step4 TestLeaseReclaim"

// recheckEvidence is an implementer's typed claim that a failed check is a flake.
func recheckEvidence() map[string]any {
	return map[string]any{"tests": []any{flakyTest},
		"evidence": "--- FAIL: TestLeaseReclaim (229.01s) under host load; go test -count=5 ./acceptance/step4/ passes 5 of 5."}
}

// v9Body is a faro/result.implement.v5 or v6 body of status: implBody's members and recheck, recheckEvidence exactly on
// recheck.
func v9Body(status string) map[string]any {
	body := implBody(status)
	body["recheck"] = nil
	if status == "recheck" {
		body["recheck"] = recheckEvidence()
	}
	return body
}

// newDevWorldV9 drives an S task (the step3 world's tier) of the shipped dev.repo: v9's rules with an integrate conflict
// bounded twice (v10, task 9767), implement on faro/result.implement.v6 (task 9877), the protected handoff (v12, task
// 20166) and review on faro/result.review.v3 (v13, task 17744), the design stage skipped at tier S, and a light
// integrate that reuses the passed check or sends a moved main's merged commit to merged_check (v15, task 48775).
func newDevWorldV9(t *testing.T) *devWorld {
	t.Helper()
	d := newDevWorld(t, "dev.repo")
	if got := implSchemaOf(d); got != implV6Schema {
		t.Fatalf("the shipped dev.repo's implement writes %s, want %s", got, implV6Schema)
	}
	return d
}

// v9Tests drives a v9 task through its tests written (b → 1), returning the test author's run and the implement run
// that follows.
func v9Tests(t *testing.T, d *devWorld) (tests, impl contract.UUID) {
	t.Helper()
	tests = d.submit()
	d.admit(tests)
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	return tests, d.next(tests, "implement")
}

// v9Implement admits impl, ends it done recording base → commit and returns the check run that follows.
func v9Implement(t *testing.T, d *devWorld, impl contract.UUID, base, commit contract.GitSHA) contract.UUID {
	t.Helper()
	d.admit(impl)
	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, base, commit))
	return d.next(impl, "check")
}

// v9ToReview drives a v9 task through its tests (b → 1), code (1 → 2) and a passing check to its review run.
func v9ToReview(t *testing.T, d *devWorld) (impl, review contract.UUID) {
	t.Helper()
	_, impl = v9Tests(t, d)
	check := v9Implement(t, d, impl, sha("1"), sha("2"))
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	return impl, d.next(check, "review")
}

// v9ToIntegrate drives a v9 task to its first integrate run, after code 1 → 2 checked, approved and delivered.
func v9ToIntegrate(t *testing.T, d *devWorld) (impl, integ contract.UUID) {
	t.Helper()
	impl, review := v9ToReview(t, d)
	return impl, v9ApproveAndDeliver(t, d, review, sha("2"))
}

// v9ApproveAndDeliver approves review and delivers commit, returning the integrate run that follows.
func v9ApproveAndDeliver(t *testing.T, d *devWorld, review contract.UUID, commit contract.GitSHA) contract.UUID {
	t.Helper()
	d.admit(review)
	d.finish(review, reviewSchemaOf(d), "approve", reviewBody("approve"), nil)
	deliver := d.next(review, "deliver")
	d.admit(deliver)
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(commit), nil)
	return d.next(deliver, "integrate")
}

// wantExhaustedEnd requires the task ended done by an exhausted edge with outcome code: no gate, no run created by the
// end, and the outcome's delivery_ref the newest recorded output's ref@commit (impl's at commit), so a resubmit can
// continue from the last implement tree; the derived task.state_changed carries the same outcome.
func wantExhaustedEnd(t *testing.T, d *devWorld, r result, code contract.OutcomeCode, impl contract.UUID, commit contract.GitSHA) {
	t.Helper()
	if g := d.openGate(); g != nil {
		t.Fatalf("the exhausted bound opened gate %+v, want the task ended %s\nhistory:\n%s", *g, code, strings.Join(d.log, "\n"))
	}
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, code)
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the exhausted bound created %d runs, want none", len(created))
	}
	ref := "refs/faro/out/" + hex(impl) + "@" + string(commit)
	if got := d.task().Outcome.DeliveryRef; got == nil || *got != ref {
		t.Fatalf("outcome delivery_ref %v, want %s: the last implement tree a resubmit continues from", got, ref)
	}
	changed := derivedOf[contract.EventPayloadTaskStateChanged](r.out)
	if len(changed) != 1 || changed[0].To != contract.TaskStateDone || changed[0].Cause != contract.StateCauseGraphEnd ||
		changed[0].Outcome == nil || changed[0].Outcome.Code != code || changed[0].Outcome.DeliveryRef == nil ||
		*changed[0].Outcome.DeliveryRef != ref {
		t.Fatalf("task state changes %+v, want one graph end to done with outcome %s naming %s", changed, code, ref)
	}
}

// v9 drops the tests' protection: no implement job carries the test author's output as protected or resolves a
// protected edit into a return, whatever its input (the tests, a failed check, a review's changes), so the harvest
// records the implementer's test edits as ordinary work. The test author still writes the repo contract's protected
// paths (the oracle machinery: tools and contracts), and test_wrong stays an optional return to it.
func TestDevRepoV9ImplementerMayChangeTheTests(t *testing.T) {
	d := newDevWorldV9(t)
	tests := d.submit()
	if job := d.admit(tests); !writesProtected(job) {
		t.Fatalf("write_tests job dev %+v, want writes_protected_paths", job.Dev)
	}
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	unprotected := func(what string, job contract.Job) {
		t.Helper()
		if job.Dev == nil {
			t.Fatalf("%s job has no dev block", what)
		}
		if len(job.Dev.ProtectedOutputs) != 0 || len(job.Dev.ProtectedExact) != 0 || writesProtected(job) {
			t.Fatalf("%s job dev protects %+v (exact %q, writes protected %v), want nothing protected beyond the repo contract",
				what, job.Dev.ProtectedOutputs, job.Dev.ProtectedExact, writesProtected(job))
		}
		// Since v12 (task 20166) done hands a protected edit on as protected_edit; nothing else returns one.
		for outcome, rule := range job.Spec.Agent.Outcomes {
			want := contract.StageOutcome("")
			if outcome == "done" {
				want = contract.StageOutcomeProtectedEdit
			}
			if got := contract.StageOutcome(optional(rule.ProtectedEdit)); got != want {
				t.Errorf("%s job: outcome %s returns a protected edit as %q, want %q", what, outcome, got, want)
			}
		}
		if rule, ok := job.Spec.Agent.Outcomes["test_wrong"]; !ok || !rule.Allowed {
			t.Errorf("%s job rule for test_wrong %+v, want test_wrong still allowed, an optional return", what, rule)
		}
	}
	impl := d.next(tests, "implement")
	unprotected("first implement", d.admit(impl))
	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)
	again := d.next(check, "implement")
	unprotected("implement after a failed check", d.admit(again))
}

// Every bound of v9 ends the task with its own outcome instead of opening a failure gate. A review's third changes
// (the bound is 2) ends review_exhausted; the outcome names the newest implement output, the tree the reviews refused.
func TestDevRepoV9ExhaustedReviewBoundEndsReviewExhausted(t *testing.T) {
	d := newDevWorldV9(t)
	impl, review := v9ToReview(t, d)
	commit := sha("2")
	var r result
	for round, digit := range []string{"3", "4", ""} {
		d.admit(review)
		r = d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("a.go", round+1, "blocking", "Wrong.")), nil)
		if digit == "" {
			break
		}
		impl = d.next(review, "implement")
		stageResultFrom(t, d.admit(impl), review, "review", "changes")
		base := commit
		commit = sha(digit)
		d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, base, commit))
		check := d.next(impl, "check")
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", commit), nil)
		review = d.next(check, "review")
	}
	wantExhaustedEnd(t, d, r, "review_exhausted", impl, commit)
}

// The other bounds end the task too, each with its own outcome and the newest implement output named: a third failed
// check (check_exhausted), a second test_wrong (test_return_exhausted) and a third integrate conflict
// (conflict_exhausted: since v10 a conflict returns to implement twice, its rework rebased on the conflict's main). A
// second red merged check (integrate_failed) and a fourth moved main (unchecked_exhausted) are merged_check_test.go's.
func TestDevRepoV9ExhaustedBoundsEndTheTask(t *testing.T) {
	t.Run("check_exhausted", func(t *testing.T) {
		d := newDevWorldV9(t)
		_, impl := v9Tests(t, d)
		var r result
		base := sha("1")
		for i, digit := range []string{"2", "3", "4"} {
			check := v9Implement(t, d, impl, base, sha(digit))
			d.admit(check)
			r = d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha(digit)), nil)
			if i < 2 {
				impl, base = d.next(check, "implement"), sha(digit)
			}
		}
		wantExhaustedEnd(t, d, r, "check_exhausted", impl, sha("4"))
	})
	t.Run("test_return_exhausted", func(t *testing.T) {
		d := newDevWorldV9(t)
		_, impl := v9Tests(t, d)
		d.admit(impl)
		d.finish(impl, implSchemaOf(d), "test_wrong", v9Body("test_wrong"), output(impl, sha("1"), sha("2")))
		returned := d.next(impl, "write_tests")
		d.admit(returned)
		d.finish(returned, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(returned, sha("2"), sha("3")))
		again := d.next(returned, "implement")
		d.admit(again)
		r := d.finish(again, implSchemaOf(d), "test_wrong", v9Body("test_wrong"), output(again, sha("3"), sha("4")))
		wantExhaustedEnd(t, d, r, "test_return_exhausted", again, sha("4"))
	})
	for _, tc := range []struct {
		code    contract.OutcomeCode
		outcome contract.StageOutcome
		returns int
	}{
		{"conflict_exhausted", contract.StageOutcomeConflict, 2},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			d := newDevWorldV9(t)
			_, integ := v9ToIntegrate(t, d)
			r, impl, commit := integrateUntilExhausted(t, d, integ, tc.outcome, tc.returns)
			wantExhaustedEnd(t, d, r, tc.code, impl, commit)
		})
	}
}

// A task pinned to dev.repo v9 as released keeps its conflict bound of 1 after v10 ships: its second conflict ends it
// conflict_exhausted, the rework's output named.
func TestDevRepoV9PinnedTaskEndsOnItsSecondConflict(t *testing.T) {
	d := newDevWorldOf(t, "dev.repo", shipped.Released(t, "dev.repo", 9))
	if d.ref.Version != 9 {
		t.Fatalf("the released declaration is dev.repo v%d, want v9", d.ref.Version)
	}
	_, integ := v9ToIntegrate(t, d)
	r, impl, commit := integrateUntilExhausted(t, d, integ, contract.StageOutcomeConflict, 1)
	wantExhaustedEnd(t, d, r, "conflict_exhausted", impl, commit)
}

// integrateUntilExhausted ends integrate run integ with outcome returns+1 times. Each of the first returns ends goes
// back to implement, whose rework (on the main the outcome named) passes its check, is approved and delivered to the
// next integrate run; the last end is returned with the newest implement run and its commit.
func integrateUntilExhausted(t *testing.T, d *devWorld, integ contract.UUID, outcome contract.StageOutcome,
	returns int) (r result, impl contract.UUID, commit contract.GitSHA) {
	t.Helper()
	mains, merged, reworks := []string{"e", "f", "a"}, []string{"c", "d", "9"}, []string{"5", "6"}
	for i := 0; ; i++ {
		d.admit(integ)
		r = d.finish(integ, integrateSchema, outcome, integrateBody(string(outcome), sha(mains[i]), sha(merged[i])), nil)
		if i == returns {
			return r, impl, commit
		}
		if g := d.openGate(); g != nil {
			t.Fatalf("integrate's %s number %d opened gate %+v, want a return to implement (bound %d)", outcome, i+1, *g, returns)
		}
		impl, commit = d.next(integ, "implement"), sha(reworks[i])
		check := v9Implement(t, d, impl, sha(mains[i]), commit)
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", commit), nil)
		integ = v9ApproveAndDeliver(t, d, d.next(check, "review"), commit)
	}
}

// recheck answers a failed check that is not the change's doing: with the flaky tests and its evidence and no output,
// it runs the check again at once on the same tree (the failed check's commit, from the implement run that recorded
// it), with no gate. The implement job after a failed check allows it, on an unchanged tree; a second recheck in the
// task passes its bound of 1 and ends the task check_exhausted.
func TestDevRepoV9RecheckRunsTheCheckAgainOnTheSameTree(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	if rule := d.admitRule(impl, "recheck"); rule.Allowed {
		t.Fatalf("the first implement job allows recheck (%+v), want it only after a failed check", rule)
	}
	d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)

	flaky := d.next(check, "implement")
	rule := d.admitRule(flaky, "recheck")
	if !rule.Allowed || rule.TreePolicy == nil || *rule.TreePolicy != contract.TreePolicyUnchanged ||
		len(rule.RequiredMembers) != 1 || rule.RequiredMembers[0] != "recheck" {
		t.Fatalf("implement job rule for recheck after a failed check %+v, want allowed on an unchanged tree requiring recheck", rule)
	}
	d.finish(flaky, implSchemaOf(d), "recheck", v9Body("recheck"), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("recheck opened gate %+v, want the check to run again", *g)
	}
	if rec := d.run(flaky); rec.State != contract.StageRunStateSucceeded || rec.Output != nil {
		t.Fatalf("recheck run %s with output %+v, want succeeded with none", rec.State, rec.Output)
	}
	again := d.next(flaky, "check")
	wantCheckout(t, d.admit(again), sha("2"), impl)
	d.finish(again, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)

	second := d.next(again, "implement")
	d.admit(second)
	r := d.finish(second, implSchemaOf(d), "recheck", v9Body("recheck"), nil)
	wantExhaustedEnd(t, d, r, "check_exhausted", impl, sha("2"))
}

// admitRule admits run and returns its job's resolved rule for outcome.
func (d *devWorld) admitRule(run contract.UUID, outcome string) contract.AgentOutcome {
	d.t.Helper()
	job := d.admit(run)
	rule, ok := job.Spec.Agent.Outcomes[outcome]
	if !ok {
		d.t.Fatalf("%s job carries no rule for %s (rules %+v)", job.Stage, outcome, job.Spec.Agent.Outcomes)
	}
	return rule
}

// recheck is refused anywhere but right after a failed check, and there only on an unchanged tree with its member:
// each is failed(invalid_output) behind a failure gate, and no check runs.
func TestDevRepoV9RecheckOutsideAFailedCheckIsInvalidOutput(t *testing.T) {
	afterFailedCheck := func(t *testing.T, d *devWorld) contract.UUID {
		_, impl := v9Tests(t, d)
		check := v9Implement(t, d, impl, sha("1"), sha("2"))
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("2")), nil)
		return d.next(check, "implement")
	}
	for _, tc := range []struct {
		name string
		to   func(t *testing.T, d *devWorld) contract.UUID
		body map[string]any
		out  bool
	}{
		{"right after the tests", func(t *testing.T, d *devWorld) contract.UUID { _, impl := v9Tests(t, d); return impl },
			v9Body("recheck"), false},
		{"after a review's changes", func(t *testing.T, d *devWorld) contract.UUID {
			_, review := v9ToReview(t, d)
			d.admit(review)
			d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("a.go", 1, "blocking", "Wrong.")), nil)
			return d.next(review, "implement")
		}, v9Body("recheck"), false},
		{"after a red merged check", func(t *testing.T, d *devWorld) contract.UUID {
			_, integ := v9ToIntegrate(t, d)
			_, impl := d.redMergedCheck(integ, sha("e"), sha("c"))
			return impl
		}, v9Body("recheck"), false},
		{"with an output", afterFailedCheck, v9Body("recheck"), true},
		{"without its member", afterFailedCheck, func() map[string]any {
			body := v9Body("recheck")
			body["recheck"] = nil
			return body
		}(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevWorldV9(t)
			run := tc.to(t, d)
			d.admit(run)
			var out *contract.StageOutput
			if tc.out {
				out = output(run, sha("2"), sha("9"))
			}
			d.finish(run, implSchemaOf(d), "recheck", tc.body, out)
			wantInvalidOutput(t, d, run)
		})
	}
}

// deletedTest is what a harvest records on an output whose change deletes TestTwo from pkg/a_test.go.
func deletedTest() []contract.TestWeakening {
	name := "TestTwo"
	return []contract.TestWeakening{{Path: "pkg/a_test.go", Kind: contract.TestWeakeningKindDeletedTest, Name: &name}}
}

// The review reads what the implementer's change does to the tests: its job's inputs carry, per implement run whose
// recorded output names test weakenings, that run and its items. Its changes go back to implement on the declared
// edge, and the next review still reads the earlier run's items beside the newer run's (none here). A review of a
// change that weakens nothing carries none.
func TestDevRepoV9ReviewReadsTheTestWeakeningOfTheChange(t *testing.T) {
	t.Run("a deleted test", func(t *testing.T) {
		d := newDevWorldV9(t)
		_, impl := v9Tests(t, d)
		d.admit(impl)
		out := output(impl, sha("1"), sha("2"))
		out.TestWeakening = deletedTest()
		d.finish(impl, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), out)
		check := d.next(impl, "check")
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
		review := d.next(check, "review")
		want := []contract.RunTestWeakening{{StageRunID: impl, Items: deletedTest()}}
		sameJSON(t, "review inputs test_weakening", d.admit(review).Spec.Agent.Inputs.TestWeakening, want)

		d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes",
			finding("pkg/a_test.go", 1, "blocking", "TestTwo is deleted with no reason in the summary.")), nil)
		fixed := d.next(review, "implement")
		stageResultFrom(t, d.admit(fixed), review, "review", "changes")
		d.finish(fixed, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(fixed, sha("2"), sha("3")))
		check = d.next(fixed, "check")
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("3")), nil)
		sameJSON(t, "second review inputs test_weakening", d.admit(d.next(check, "review")).Spec.Agent.Inputs.TestWeakening, want)
	})
	t.Run("nothing weakened", func(t *testing.T) {
		d := newDevWorldV9(t)
		_, review := v9ToReview(t, d)
		if got := d.admit(review).Spec.Agent.Inputs.TestWeakening; got != nil {
			t.Fatalf("review inputs test_weakening %+v, want none", got)
		}
	})
}

// submitWith is submit with edit applied to the task's spec first.
func (d *devWorld) submitWith(edit func(*contract.TaskSpec)) contract.UUID {
	d.t.Helper()
	in := d.submitted()
	p := in.Payload.(contract.EventPayloadTaskSubmitted)
	p.WorkType, p.Spec.WorkType = d.ref, d.ref.Name
	p.Spec.Repos = []contract.TaskRepo{{RepoID: "hostres", Kind: contract.RepoKindPrimary}}
	edit(&p.Spec)
	in.Payload = p
	d.accept(in)
	d.advance(time.Second)
	d.accept(d.claimed(d.env.Graph.Entry()))
	return d.last()
}

// An implement run that runs out of its wall budget ends a task of a declaration listing budget_exhausted in
// ends_on_failure (v9 to v15; the frozen v14 here, since the shipped v16 gates it, task 68561) done(failed) in its
// failure's transaction, with no gate and no retry; a task whose spec lists budget_exhausted in gate_on_failure opens
// the failure gate instead, as a v8 task does.
func TestDevRepoV9BudgetExhaustedEndsTheTaskUnlessItsSpecAsksForTheGate(t *testing.T) {
	endsOnBudget := func(t *testing.T) *devWorld {
		t.Helper()
		return newDevWorldOf(t, "dev.repo", shipped.Released(t, "dev.repo", 14))
	}
	toBudget := func(d *devWorld, tests contract.UUID) contract.UUID {
		d.admit(tests)
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		impl := d.next(tests, "implement")
		d.admit(impl)
		d.failRun(impl, contract.FailureClassBudgetExhausted)
		return impl
	}
	t.Run("the declaration ends it", func(t *testing.T) {
		d := endsOnBudget(t)
		impl := toBudget(d, d.submit())
		if g := d.openGate(); g != nil {
			t.Fatalf("budget_exhausted opened gate %+v, want the task ended", *g)
		}
		d.mustTask(contract.TaskStateDone)
		outcomeIs(t, d.world, "failed")
		if last := d.last(); last != impl {
			t.Fatalf("after budget_exhausted the newest run is %s at %s, want no retry", last, d.run(last).Stage)
		}
	})
	t.Run("the spec asks for the gate", func(t *testing.T) {
		d := endsOnBudget(t)
		impl := toBudget(d, d.submitWith(func(s *contract.TaskSpec) {
			s.GateOnFailure = []contract.FailureClass{contract.FailureClassBudgetExhausted}
		}))
		g := d.openGate()
		if g == nil || g.Kind != contract.GateKindFailure || g.StageRunID == nil || *g.StageRunID != impl {
			t.Fatalf("open gate %+v, want the failure gate on implement run %s", g, impl)
		}
		d.mustTask(contract.TaskStateBlocked)
	})
}

// A task pinned to v8 keeps v8's rules after v9 ships: its implement job protects the tests' output, a review's third
// changes opens the edge-bound failure gate, and budget_exhausted opens the failure gate. Its protected test return is
// retired (task 20166): no rule of its implement job returns a protected edit.
func TestDevRepoV8TaskKeepsV8Rules(t *testing.T) {
	t.Run("protection and the review bound", func(t *testing.T) {
		d := newDevWorldV8(t)
		if d.ref.Version != 8 {
			t.Fatalf("the released dev.repo is v%d, want v8", d.ref.Version)
		}
		tests := d.submit()
		d.admit(tests)
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		job := d.admit(d.next(tests, "implement"))
		if job.Dev == nil || len(job.Dev.ProtectedOutputs) != 1 || job.Dev.ProtectedOutputs[0].FromRun != tests {
			t.Fatalf("v8 implement job dev %+v, want the tests' output protected", job.Dev)
		}
		for outcome, rule := range job.Spec.Agent.Outcomes {
			if rule.ProtectedEdit != nil {
				t.Errorf("v8 implement rule for %s returns a protected edit as %s, want none", outcome, *rule.ProtectedEdit)
			}
		}
		d2 := newDevWorldV8(t)
		reviewChangesThrice(t, d2)
		d2.mustTask(contract.TaskStateBlocked)
	})
	t.Run("budget_exhausted", func(t *testing.T) {
		d := newDevWorldV8(t)
		tests := d.submit()
		d.admit(tests)
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		impl := d.next(tests, "implement")
		d.admit(impl)
		d.failRun(impl, contract.FailureClassBudgetExhausted)
		if g := d.openGate(); g == nil || g.Kind != contract.GateKindFailure {
			t.Fatalf("open gate %+v, want v8's failure gate on budget_exhausted", g)
		}
		d.mustTask(contract.TaskStateBlocked)
	})
}
