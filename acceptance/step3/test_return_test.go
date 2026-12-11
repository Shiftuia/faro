package step3_test

// The test return through the pure core: in a declaration whose implement stage declares the test_return edge, an
// implementer that holds a protected test wrong ends test_wrong; the task goes back to the test author with that
// result and the implementer's recorded tree, the return outstanding until the author answers it with fixed tests
// (done) or test_right; implement then runs fresh on the answer, once allowed to end done on an unchanged tree. Every
// other declaration, and a task pinned to dev.repo v1, routes test_wrong and test_right as before.

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// wrongTest is the implementer's typed claim against one protected test, in faro/result.implement.v4's shape: the
// list of wrong tests, each with its reason, and one evidence block.
func wrongTest() map[string]any {
	return wrongTests(1)
}

// wrongTests is the implementer's typed claim against n protected tests (fixture_test.go TestFixture, then
// TestFixture2 and on), each with its own reason, under one evidence block.
func wrongTests(n int) map[string]any {
	tests := make([]any, 0, n)
	for i := 1; i <= n; i++ {
		name := "acceptance/step3/fixture_test.go TestFixture"
		if i > 1 {
			name += strconv.Itoa(i)
		}
		tests = append(tests, map[string]any{"test": name,
			"reason": "The test wants an error the brief never asks for (case " + strconv.Itoa(i) + ")."})
	}
	return map[string]any{"tests": tests,
		"evidence": "AC-1 says the call succeeds; the tests assert it fails:\n\tfixture_test.go:12: want an error"}
}

// rightTest is the test author's typed answer that the disputed test stands.
func rightTest() map[string]any {
	return map[string]any{"reason": "AC-1 names the refusal; the code must return the error."}
}

// implBody is a faro/result.implement.v3 body of status, carrying wrongTest exactly on test_wrong and rerunEvidence
// exactly on rerun.
func implBody(status string) map[string]any {
	body := devBody(status)
	body["test_wrong"], body["rerun"] = nil, nil
	switch status {
	case "test_wrong":
		body["test_wrong"] = wrongTest()
	case "rerun":
		body["rerun"] = rerunEvidence()
	}
	return body
}

// testsBody is a faro/result.tests.v3 body of status, carrying rightTest exactly on test_right and noTestReasons
// exactly on no_tests.
func testsBody(status string) map[string]any {
	body := devBody(status)
	body["test_right"], body["no_tests"] = nil, nil
	switch status {
	case "test_right":
		body["test_right"] = rightTest()
	case "no_tests":
		body["no_tests"] = noTestReasons()
	}
	return body
}

// wantTestReturn requires job's dev block to carry the test return side of the run from, or none when side is "".
func wantTestReturn(t *testing.T, what string, job contract.Job, side contract.TestReturnSide, from contract.UUID) {
	t.Helper()
	if job.Dev == nil {
		t.Fatalf("%s job has no dev block", what)
	}
	got := job.Dev.TestReturn
	if side == "" {
		if got != nil {
			t.Fatalf("%s job carries test return %+v, want none", what, *got)
		}
		return
	}
	if got == nil || got.Side != side || got.FromRun != from {
		t.Fatalf("%s job test return %+v, want side %s from run %s", what, got, side, from)
	}
}

// wantInvalidOutput requires run failed(invalid_output), keeping no output or result, and the ladder's one retry of
// its stage (task 8796): the newest run is the stage's next attempt, waiting, and no gate is open.
func wantInvalidOutput(t *testing.T, d *devWorld, run contract.UUID) {
	t.Helper()
	rec := d.run(run)
	if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassInvalidOutput {
		t.Fatalf("run %s is %s(%v), want failed(invalid_output)\nhistory:\n%s", run, rec.State, rec.FailureClass,
			strings.Join(d.log, "\n"))
	}
	if rec.Output != nil || rec.Result != nil {
		t.Fatalf("invalid run %s kept output %+v and result %v", run, rec.Output, rec.Result)
	}
	if g := d.openGate(); g != nil {
		t.Fatalf("the first invalid_output opened gate %+v, want the ladder's retry\nhistory:\n%s", *g, strings.Join(d.log, "\n"))
	}
	next := d.run(d.last())
	if next.ID == run || next.Stage != rec.Stage || next.Attempt != rec.Attempt+1 || next.State != contract.StageRunStateWaiting {
		t.Fatalf("after the invalid run the newest run is %s#%d (%s), want %s#%d waiting\nhistory:\n%s",
			next.Stage, next.Attempt, next.State, rec.Stage, rec.Attempt+1, strings.Join(d.log, "\n"))
	}
}

// toReturn drives the shipped dev.repo through tests written (B0 → T1) and an implement run that writes code
// (T1 → I1) and then holds a test wrong, returning those runs and the write_tests run the return created.
func toReturn(t *testing.T, d *devWorld) (tests, impl, returned contract.UUID) {
	t.Helper()
	tests = d.submit()
	wantTestReturn(t, "first write_tests", d.admit(tests), "", "")
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl = d.next(tests, "implement")
	wantTestReturn(t, "first implement", d.admit(impl), "", "")
	d.finish(impl, implSchema, "test_wrong", implBody("test_wrong"), output(impl, sha("1"), sha("2")))
	if g := d.openGate(); g != nil {
		t.Fatalf("test_wrong opened gate %+v, want the test author to answer without the owner", *g)
	}
	d.mustTask(contract.TaskStateRunning)
	return tests, impl, d.next(impl, "write_tests")
}

// The returned test author gets the implementer's test_wrong as its input, continues from the implementer's recorded
// tree, may write the protected paths, and its job names the return it answers.
func TestTestWrongReturnsTheTaskToTheTestAuthor(t *testing.T) {
	d := newDevWorldV8(t)
	_, impl, returned := toReturn(t, d)
	job := d.admit(returned)
	stageResultFrom(t, job, impl, "implement", "test_wrong")
	sameJSON(t, "the disputed test as input", job.Spec.Agent.Inputs.StageResult.Body["test_wrong"], wrongTest())
	wantCheckout(t, job, sha("2"), impl)
	if !writesProtected(job) {
		t.Fatal("returned write_tests job does not write the repo's protected paths")
	}
	wantTestReturn(t, "returned write_tests", job, contract.TestReturnSideAnswer, impl)
}

// The live defect of task 5623: an implementer that holds many tests wrong returns them all at once. Its test_wrong
// listing 20 tests, each with its reason, is accepted: the task goes to the test author with no gate, and the
// author's job carries the whole list and the evidence, so one answer covers every disputed test.
func TestManyWrongTestsReturnToTheTestAuthorInOneReturn(t *testing.T) {
	d := newDevWorldV8(t)
	tests := d.submit()
	d.admit(tests)
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl := d.next(tests, "implement")
	d.admit(impl)
	body := implBody("test_wrong")
	body["test_wrong"] = wrongTests(20)
	r := d.finish(impl, implSchema, "test_wrong", body, output(impl, sha("1"), sha("2")))
	if rec := d.run(impl); rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil || *rec.RoutingKey != "test_wrong" {
		t.Fatalf("implement %s(%v) key %v, want succeeded on test_wrong\n%s", rec.State, rec.FailureClass, rec.RoutingKey,
			describe(r.in, r.out))
	}
	if g := d.openGate(); g != nil {
		t.Fatalf("a test_wrong listing 20 tests opened gate %+v, want the test author to answer", *g)
	}
	returned := d.next(impl, "write_tests")
	job := d.admit(returned)
	stageResultFrom(t, job, impl, "implement", "test_wrong")
	sameJSON(t, "every disputed test as input", job.Spec.Agent.Inputs.StageResult.Body["test_wrong"], wrongTests(20))
	wantTestReturn(t, "returned write_tests", job, contract.TestReturnSideAnswer, impl)
}

// Fixed tests answer the return: implement runs fresh in a new session on the fixed commit, every tests output
// protected, its input the author's done, and its job lets an unchanged tree end done. Only that run does: once the
// answered rerun has passed on to check, a later implement run is ordinary again.
func TestFixedTestsRunImplementFreshOnThem(t *testing.T) {
	d := newDevWorldV8(t)
	tests, impl, returned := toReturn(t, d)
	d.admit(returned)
	d.finish(returned, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(returned, sha("2"), sha("3")))

	rerun := d.next(returned, "implement")
	job := d.admit(rerun)
	stageResultFrom(t, job, returned, "write_tests", contract.StageOutcomeDone)
	wantCheckout(t, job, sha("3"), returned)
	want := []contract.ProtectedOutput{
		{Stage: "write_tests", FromRun: tests, Base: sha("b"), Commit: sha("1")},
		{Stage: "write_tests", FromRun: returned, Base: sha("2"), Commit: sha("3")},
	}
	if !slices.Equal(job.Dev.ProtectedOutputs, want) {
		t.Fatalf("rerun protected outputs %+v, want every tests output %+v", job.Dev.ProtectedOutputs, want)
	}
	if writesProtected(job) {
		t.Fatal("the rerun implement job writes the repo's protected paths")
	}
	equal(t, "rerun session", job.Spec.Agent.Session.Mode, contract.AgentSpecSessionModeNew)
	wantTestReturn(t, "rerun implement", job, contract.TestReturnSideRerun, impl)

	// The worker records an unchanged done as an empty commit on the checkout: the check takes that commit.
	d.finish(rerun, implSchema, contract.StageOutcomeDone, implBody("done"), output(rerun, sha("3"), sha("4")))
	check := d.next(rerun, "check")
	wantCheckout(t, d.admit(check), sha("4"), rerun)
	d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", sha("4")), nil)
	again := d.next(check, "implement")
	job = d.admit(again)
	stageResultFrom(t, job, check, "check", contract.StageOutcomeFailed)
	wantTestReturn(t, "implement after a failed check", job, "", "")
}

// test_right answers the return with the tests kept: implement runs fresh on its own recorded tree with the author's
// reason as input, the first tests output alone protected.
func TestTestRightKeepsTheTestsAndRunsImplementFresh(t *testing.T) {
	d := newDevWorldV8(t)
	tests, impl, returned := toReturn(t, d)
	d.admit(returned)
	r := d.finish(returned, testsSchema, "test_right", testsBody("test_right"), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("test_right opened gate %+v", *g)
	}
	if rec := d.run(returned); rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil || *rec.RoutingKey != "test_right" {
		t.Fatalf("returned write_tests %s(%v) key %v, want succeeded on test_right\n%s", rec.State, rec.FailureClass,
			rec.RoutingKey, describe(r.in, r.out))
	}
	rerun := d.next(returned, "implement")
	job := d.admit(rerun)
	stageResultFrom(t, job, returned, "write_tests", "test_right")
	sameJSON(t, "the author's reason as input", job.Spec.Agent.Inputs.StageResult.Body["test_right"], rightTest())
	wantCheckout(t, job, sha("2"), impl)
	want := []contract.ProtectedOutput{{Stage: "write_tests", FromRun: tests, Base: sha("b"), Commit: sha("1")}}
	if !slices.Equal(job.Dev.ProtectedOutputs, want) {
		t.Fatalf("rerun protected outputs %+v, want %+v", job.Dev.ProtectedOutputs, want)
	}
	equal(t, "rerun session", job.Spec.Agent.Session.Mode, contract.AgentSpecSessionModeNew)
	wantTestReturn(t, "rerun implement", job, contract.TestReturnSideRerun, impl)
}

// test_right is valid only while a return is outstanding: the entry run's, and a run resumed after a question that
// no return preceded, is an unfit result, failed(invalid_output) behind a failure gate, and implement never runs.
// (Once answered, a return leaves no write_tests run to answer: past the bound the gate's retry runs implement.)
func TestTestRightWithoutAReturnIsInvalidOutput(t *testing.T) {
	t.Run("the first write_tests run", func(t *testing.T) {
		d := newDevWorldV8(t)
		tests := d.submit()
		d.admit(tests)
		d.finish(tests, testsSchema, "test_right", testsBody("test_right"), nil)
		wantInvalidOutput(t, d, tests)
	})
	t.Run("after a question with no return", func(t *testing.T) {
		d := newDevWorldV8(t)
		asked := d.submit()
		d.admit(asked)
		d.finish(asked, testsSchema, contract.StageOutcomeBlocked, testsBody("blocked"), output(asked, sha("b"), sha("1")))
		resumed := d.answerAndResume("write_tests")
		wantTestReturn(t, "resumed write_tests", d.admit(resumed), "", "")
		d.finish(resumed, testsSchema, "test_right", testsBody("test_right"), nil)
		wantInvalidOutput(t, d, resumed)
	})
}

// answerAndResume answers the open decision gate with its first option and claims stage, returning the resumed run.
func (d *devWorld) answerAndResume(stage contract.Key) contract.UUID {
	d.t.Helper()
	g := d.openGate()
	if g == nil || g.Kind != contract.GateKindDecision {
		d.t.Fatalf("open gate %+v, want a decision gate\nhistory:\n%s", g, strings.Join(d.log, "\n"))
	}
	before := d.last()
	d.advance(time.Minute)
	d.accept(d.answered(g.ID, "ours", reviewer))
	d.advance(time.Second)
	d.accept(d.claimed(stage))
	return d.next(before, stage)
}

// A question asked while answering a return keeps the return outstanding: the resumed test author's job still names
// it, its test_right is valid, and its fixed tests give implement the rerun's unchanged done. The return is task
// state, not something the author's own result carries.
func TestQuestionDuringAReturnKeepsItOutstanding(t *testing.T) {
	for _, answer := range []contract.StageOutcome{contract.StageOutcomeDone, "test_right"} {
		t.Run(string(answer), func(t *testing.T) {
			d := newDevWorldV8(t)
			_, impl, returned := toReturn(t, d)
			d.admit(returned)
			d.finish(returned, testsSchema, contract.StageOutcomeBlocked, testsBody("blocked"), nil)
			resumed := d.answerAndResume("write_tests")
			job := d.admit(resumed)
			wantTestReturn(t, "resumed write_tests", job, contract.TestReturnSideAnswer, impl)
			wantCheckout(t, job, sha("2"), impl)
			var out *contract.StageOutput
			if answer == contract.StageOutcomeDone {
				out = output(resumed, sha("2"), sha("3"))
			}
			d.finish(resumed, testsSchema, answer, testsBody(string(answer)), out)
			rerun := d.next(resumed, "implement")
			job = d.admit(rerun)
			stageResultFrom(t, job, resumed, "write_tests", answer)
			wantTestReturn(t, "rerun implement", job, contract.TestReturnSideRerun, impl)
		})
	}
}

// Two tests outputs around a question are no return: the implement run after them is an ordinary first one (whose
// unchanged done is an empty commit, as on any run right after the tests: outcome_rules_test.go), and neither
// write_tests job names a return.
func TestTestsAcrossAGateAreNoReturn(t *testing.T) {
	d := newDevWorldV8(t)
	asked := d.submit()
	d.admit(asked)
	d.finish(asked, testsSchema, contract.StageOutcomeBlocked, testsBody("blocked"), output(asked, sha("b"), sha("1")))
	resumed := d.answerAndResume("write_tests")
	wantTestReturn(t, "resumed write_tests", d.admit(resumed), "", "")
	d.finish(resumed, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(resumed, sha("1"), sha("2")))
	impl := d.next(resumed, "implement")
	wantTestReturn(t, "implement after a question", d.admit(impl), "", "")
}

// A task returns a test once: the rerun's own test_wrong takes the bounded edge's failure gate on that run, and the
// test author does not run again; the gate's retry runs implement.
func TestSecondTestWrongOpensAFailureGate(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, returned := toReturn(t, d)
	d.admit(returned)
	d.finish(returned, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(returned, sha("2"), sha("3")))
	rerun := d.next(returned, "implement")
	d.admit(rerun)
	r := d.finish(rerun, implSchema, "test_wrong", implBody("test_wrong"), output(rerun, sha("3"), sha("4")))
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the second test_wrong created %d runs, want none past the bound", len(created))
	}
	edgeBoundGate(t, d.world, rerun, "implement", "test_wrong", "1")
	retried := d.retryGate("implement")
	wantCheckout(t, d.admit(retried), sha("4"), rerun)
}

// A return's payload is typed: test_wrong carries the disputed test and test_right its reason, and every other
// outcome of those two stages carries neither; a body breaking that is an unfit result. The implementer's cases end
// its first run, the test author's the run answering the return.
func TestTestReturnPayloadsArePresentExactlyOnTheirOutcome(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stage contract.Key
		key   contract.StageOutcome
		edit  func(body map[string]any)
	}{
		{"test_wrong without its test", "implement", "test_wrong", func(b map[string]any) { b["test_wrong"] = nil }},
		{"test_wrong with the member missing", "implement", "test_wrong", func(b map[string]any) { delete(b, "test_wrong") }},
		{"done naming a wrong test", "implement", contract.StageOutcomeDone, func(b map[string]any) { b["test_wrong"] = wrongTest() }},
		{"test_right without its reason", "write_tests", "test_right", func(b map[string]any) { b["test_right"] = nil }},
		{"done with a test_right reason", "write_tests", contract.StageOutcomeDone, func(b map[string]any) { b["test_right"] = rightTest() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevWorldV8(t)
			var run contract.UUID
			var schema contract.OutputContract
			var body map[string]any
			base := sha("1")
			if tc.stage == "implement" {
				tests := d.submit()
				d.admit(tests)
				d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
				run, schema, body = d.next(tests, "implement"), implSchema, implBody(string(tc.key))
			} else {
				_, _, returned := toReturn(t, d)
				run, schema, body, base = returned, testsSchema, testsBody(string(tc.key)), sha("2")
			}
			tc.edit(body)
			d.admit(run)
			var out *contract.StageOutput
			if tc.key != "test_right" {
				out = output(run, base, sha("5"))
			}
			d.finish(run, schema, tc.key, body, out)
			wantInvalidOutput(t, d, run)
		})
	}
}

// Only a declaration with the test_return edge gives the two outcomes meaning: dev.repo-lite whose implement stage
// names either new schema and routes test_right or test_wrong to the check as an ordinary edge follows it from the
// first run, whatever the body's payload member holds, and no job names a return.
func TestOutcomesOfTheSameNameWithoutAReturnEdgeFollowTheirEdge(t *testing.T) {
	for _, tc := range []struct {
		schema  contract.OutputContract
		key     string
		payload any
	}{
		{testsSchema, "test_right", nil},
		{testsSchema, "test_right", rightTest()},
		{implSchema, "test_wrong", nil},
		{implSchema, "test_wrong", wrongTest()},
	} {
		name := tc.key + " with a null payload"
		if tc.payload != nil {
			name = tc.key + " with a payload"
		}
		t.Run(name, func(t *testing.T) {
			var decl map[string]any
			if err := json.Unmarshal(shipped.WorkType(t, "dev.repo-lite"), &decl); err != nil {
				t.Fatal(err)
			}
			for _, s := range decl["stages"].([]any) {
				if st := s.(map[string]any); st["id"] == "implement" {
					st["agent"].(map[string]any)["result_schema"] = string(tc.schema)
				}
			}
			decl["edges"] = append(decl["edges"].([]any), map[string]any{"from": "implement", "on": tc.key,
				"to": map[string]any{"stage": "check", "gate": nil, "end": nil}})
			// Each schema's other new outcome needs its edge too.
			other := "no_tests"
			if tc.schema == implSchema {
				other = "rerun"
			}
			decl["edges"] = append(decl["edges"].([]any), map[string]any{"from": "implement", "on": other,
				"to": map[string]any{"stage": "check", "gate": nil, "end": nil}})
			d := newDevWorldOf(t, "dev.repo-lite", mustJSON(t, decl))
			impl := d.submit()
			wantTestReturn(t, "implement", d.admit(impl), "", "")
			body := devBody(tc.key)
			body[tc.key] = tc.payload
			d.finish(impl, tc.schema, contract.StageOutcome(tc.key), body, output(impl, sha("0"), sha("1")))
			check := d.next(impl, "check")
			wantCheckout(t, d.admit(check), sha("1"), impl)
		})
	}
}

// A task pinned to dev.repo v1 before the return existed keeps today's routing: its implement job names no return,
// a test_wrong it cannot declare is an unfit result, and tests, code and a check walk as before.
func TestDevRepoV1TasksRouteAsBefore(t *testing.T) {
	raw, err := os.ReadFile("testdata/dev.repo.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	walk := func(t *testing.T) (*devWorld, contract.UUID) {
		d := newDevWorldOf(t, "dev.repo", raw)
		tests := d.submit()
		wantTestReturn(t, "v1 write_tests", d.admit(tests), "", "")
		d.finish(tests, devV1Schema, contract.StageOutcomeDone, unfound(devBody("done")), output(tests, sha("b"), sha("1")))
		impl := d.next(tests, "implement")
		wantTestReturn(t, "v1 implement", d.admit(impl), "", "")
		return d, impl
	}
	t.Run("done reaches the check", func(t *testing.T) {
		d, impl := walk(t)
		d.finish(impl, devV1Schema, contract.StageOutcomeDone, unfound(devBody("done")), output(impl, sha("1"), sha("2")))
		wantCheckout(t, d.admit(d.next(impl, "check")), sha("2"), impl)
	})
	t.Run("test_wrong is unfit", func(t *testing.T) {
		d, impl := walk(t)
		d.finish(impl, devV1Schema, "test_wrong", unfound(implBody("test_wrong")), output(impl, sha("1"), sha("2")))
		wantInvalidOutput(t, d, impl)
	})
}
