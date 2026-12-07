package step3_test

// The test author's no_tests through the pure core: a test author that finds the criteria need no test changes
// nothing and ends no_tests with its reasons; implement then runs as after done, from the main pin with nothing
// protected, and every later job of the task, the review's above all, carries the reasons so the reviewer can judge
// them. no_tests is valid only with no output (an unchanged tree), its reasons present, and no return outstanding.

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// noTestReasons is the test author's typed no_tests payload.
func noTestReasons() map[string]any {
	return map[string]any{"reasons": []any{"The findings change documentation alone.",
		"AGENTS.md: tests never assert documentation text."}}
}

// wantNoTests requires job's inputs to carry run's no_tests reasons, or none when run is "".
func wantNoTests(t *testing.T, what string, job contract.Job, run contract.UUID) {
	t.Helper()
	got := job.Spec.Agent.Inputs.NoTests
	if run == "" {
		if got != nil {
			t.Fatalf("%s job carries no_tests %+v, want none", what, *got)
		}
		return
	}
	want := []string{"The findings change documentation alone.", "AGENTS.md: tests never assert documentation text."}
	if got == nil || got.StageRunID != run || !slices.Equal(got.Reasons, want) {
		t.Fatalf("%s job no_tests %+v, want run %s's reasons %q", what, got, run, want)
	}
}

// no_tests runs implement as done does: on the main pin, nothing protected, no return, the author's result as input;
// the reasons reach the implement job, the review job with its usual checkout and diff base, and the implement job a
// review's changes create.
func TestNoTestsRunsImplementAndShowsTheReasonsToTheReview(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests := d.submit()
	wantNoTests(t, "write_tests", d.admit(tests), "")
	r := d.finish(tests, testsSchema, "no_tests", testsBody("no_tests"), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("no_tests opened gate %+v", *g)
	}
	if rec := d.run(tests); rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil ||
		*rec.RoutingKey != "no_tests" || rec.Output != nil {
		t.Fatalf("write_tests %s(%v) key %v output %v, want succeeded on no_tests with no output\n%s", rec.State,
			rec.FailureClass, rec.RoutingKey, rec.Output, describe(r.in, r.out))
	}

	impl := d.next(tests, "implement")
	job := d.admit(impl)
	stageResultFrom(t, job, tests, "write_tests", "no_tests")
	sameJSON(t, "the reasons in the author's result", job.Spec.Agent.Inputs.StageResult.Body["no_tests"], noTestReasons())
	if co := job.Repos[0].Checkout; co != nil {
		t.Fatalf("implement checkout %+v, want none: no tests were recorded, so it starts at the main pin", co)
	}
	if job.Dev == nil || len(job.Dev.ProtectedOutputs) != 0 {
		t.Fatalf("implement job dev %+v, want no protected output", job.Dev)
	}
	if writesProtected(job) {
		t.Fatal("the implement job after no_tests writes the repo's protected paths")
	}
	equal(t, "implement session", job.Spec.Agent.Session.Mode, contract.AgentSpecSessionModeNew)
	wantTestReturn(t, "implement after no_tests", job, "", "")
	wantNoTests(t, "implement", job, tests)

	d.finish(impl, implSchema, contract.StageOutcomeDone, implBody("done"), output(impl, sha("b"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	review := d.next(check, "review")
	job = d.admit(review)
	wantCheckout(t, job, sha("2"), impl)
	if base := job.Repos[0].Checkout.DiffBase; base == nil || *base != sha("b") {
		t.Fatalf("review diff base %v, want %s, the base of implement's output", base, sha("b"))
	}
	stageResultFrom(t, job, impl, "implement", contract.StageOutcomeDone)
	wantNoTests(t, "review", job, tests)

	// A reviewer that finds tests were needed returns the change with a blocking finding, as for any finding.
	d.finish(review, reviewSchema, "changes",
		reviewBody("changes", finding("core/task/apply.go", 12, "blocking", "This changes behaviour; it needs a test.")), nil)
	again := d.next(review, "implement")
	job = d.admit(again)
	stageResultFrom(t, job, review, "review", "changes")
	wantNoTests(t, "implement after the review", job, tests)
}

// A task whose test author wrote tests gives no job a no_tests input.
func TestTestedTasksCarryNoNoTestsInput(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests := d.submit()
	d.admit(tests)
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl := d.next(tests, "implement")
	wantNoTests(t, "implement", d.admit(impl), "")
	d.finish(impl, implSchema, contract.StageOutcomeDone, implBody("done"), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("2")), nil)
	wantNoTests(t, "review", d.admit(d.next(check, "review")), "")
}

// no_tests is an unfit result, failed(invalid_output) behind a failure gate with implement never run, when its
// reasons are missing, when the run recorded an output (its tree changed), when it answers an outstanding return
// (only done or test_right answers one), and a done result carrying reasons is unfit too.
func TestNoTestsOutsideItsRuleIsInvalidOutput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		key      contract.StageOutcome
		edit     func(body map[string]any)
		changed  bool
		returned bool
	}{
		{"no_tests without its reasons", "no_tests", func(b map[string]any) { b["no_tests"] = nil }, false, false},
		{"no_tests with the member missing", "no_tests", func(b map[string]any) { delete(b, "no_tests") }, false, false},
		{"no_tests on a changed tree", "no_tests", func(map[string]any) {}, true, false},
		{"done with no_tests reasons", contract.StageOutcomeDone, func(b map[string]any) { b["no_tests"] = noTestReasons() }, true, false},
		{"no_tests answering a return", "no_tests", func(map[string]any) {}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevWorld(t, "dev.repo")
			var run contract.UUID
			base := sha("b")
			if tc.returned {
				_, _, run = toReturn(t, d)
				base = sha("2")
			} else {
				run = d.submit()
			}
			d.admit(run)
			body := testsBody(string(tc.key))
			tc.edit(body)
			var out *contract.StageOutput
			if tc.changed {
				out = output(run, base, sha("5"))
			}
			d.finish(run, testsSchema, tc.key, body, out)
			wantInvalidOutput(t, d, run)
		})
	}
}
