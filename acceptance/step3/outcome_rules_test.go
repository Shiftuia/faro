package step3_test

// declared-stage-outcomes through the pure core: core resolves the stage's declared outcome rules into every start
// job (allowed from the runs before it, one tree policy, the members each outcome requires and forbids, the outcome a
// protected test edit returns as) and judges the run's result by the same rules. A question of the stage's own that
// recorded no output is no run for a rule's history; one that recorded an output is (task 5166), and the landing
// message takes the summary of the newest change run that recorded an output (task 5168). Outcome names are data: a
// declaration that renames test_right routes by its rules alone.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// rule is one resolved outcome rule a start job must carry: policy "" means a null tree_policy, returns "" a null
// protected_edit.
type rule struct {
	allowed             bool
	policy              contract.TreePolicy
	required, forbidden []string
	returns             contract.StageOutcome
}

// wantRules requires job's spec.agent.outcomes to hold exactly want, members compared as sets.
func wantRules(t *testing.T, what string, job contract.Job, want map[string]rule) {
	t.Helper()
	got := job.Spec.Agent.Outcomes
	if len(got) != len(want) {
		t.Fatalf("%s job carries rules for %d outcomes (%+v), want %d", what, len(got), got, len(want))
	}
	sorted := func(list []string) []string {
		out := slices.Clone(list)
		slices.Sort(out)
		return out
	}
	for outcome, w := range want {
		g, ok := got[outcome]
		if !ok {
			t.Errorf("%s job carries no rule for %s", what, outcome)
			continue
		}
		var policy contract.TreePolicy
		if g.TreePolicy != nil {
			policy = *g.TreePolicy
		}
		var returns contract.StageOutcome
		if g.ProtectedEdit != nil {
			returns = *g.ProtectedEdit
		}
		if g.Allowed != w.allowed || policy != w.policy || returns != w.returns ||
			!slices.Equal(sorted(g.RequiredMembers), sorted(w.required)) ||
			!slices.Equal(sorted(g.ForbiddenMembers), sorted(w.forbidden)) {
			t.Errorf("%s job rule for %s = allowed %v, policy %q, required %v, forbidden %v, returns %q; want %+v",
				what, outcome, g.Allowed, policy, g.RequiredMembers, g.ForbiddenMembers, returns, w)
		}
	}
}

// testsRules are write_tests' resolved rules; answering is whether a return is outstanding (test_right allowed,
// no_tests not).
func testsRules(answering bool) map[string]rule {
	return map[string]rule{
		"done":       {true, contract.TreePolicyChanged, nil, []string{"test_right", "no_tests"}, ""},
		"blocked":    {true, contract.TreePolicyAny, nil, []string{"test_right", "no_tests"}, ""},
		"test_right": {answering, contract.TreePolicyUnchanged, []string{"test_right"}, []string{"no_tests"}, ""},
		"no_tests":   {!answering, contract.TreePolicyUnchanged, []string{"no_tests"}, []string{"test_right"}, ""},
	}
}

// implRules are implement's resolved rules: done's policy, and whether rerun is allowed. dev.repo v8 returns no
// protected edit (task 20166 retired its protected test return), so every protected_edit is null.
func implRules(done contract.TreePolicy, rerun bool) map[string]rule {
	return map[string]rule{
		"done":       {true, done, nil, []string{"test_wrong", "rerun"}, ""},
		"blocked":    {true, contract.TreePolicyAny, nil, []string{"test_wrong", "rerun"}, ""},
		"test_wrong": {true, contract.TreePolicyAny, []string{"test_wrong"}, []string{"rerun"}, ""},
		"rerun":      {rerun, contract.TreePolicyUnchanged, []string{"rerun"}, []string{"test_wrong"}, ""},
	}
}

// Every start job of the shipped dev.repo carries its stage's rules resolved for that run: the first test author may
// end no_tests but not test_right, the returned one the reverse; implement's done is an empty commit when unchanged
// right after the tests or an answer to its return (a tests-only task, task 5979), and must change the tree after a
// review's changes or a red merged check, after which alone rerun is allowed; the review's rules have no tree policy.
func TestStartJobCarriesTheResolvedOutcomeRules(t *testing.T) {
	t.Run("the tests and the first implement run", func(t *testing.T) {
		d := newDevWorldV8(t)
		tests := d.submit()
		wantRules(t, "first write_tests", d.admit(tests), testsRules(false))
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		wantRules(t, "first implement", d.admit(d.next(tests, "implement")), implRules(contract.TreePolicyEmptyCommit, false))
	})
	t.Run("a return and its answer", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, _, returned := toReturn(t, d)
		wantRules(t, "returned write_tests", d.admit(returned), testsRules(true))
		d.finish(returned, testsSchema, "test_right", testsBody("test_right"), nil)
		wantRules(t, "implement after test_right", d.admit(d.next(returned, "implement")),
			implRules(contract.TreePolicyEmptyCommit, false))
	})
	t.Run("after no_tests", func(t *testing.T) {
		d := newDevWorldV8(t)
		tests := d.submit()
		d.admit(tests)
		d.finish(tests, testsSchema, "no_tests", testsBody("no_tests"), nil)
		wantRules(t, "implement after no_tests", d.admit(d.next(tests, "implement")), implRules(contract.TreePolicyChanged, false))
	})
	t.Run("a review's changes", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, _, _, review := devToReview(t, d)
		reviewJob := d.admit(review)
		wantRules(t, "review", reviewJob, map[string]rule{"approve": {allowed: true}, "changes": {allowed: true},
			"blocked": {allowed: true}})
		d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("core/task/apply.go", 12, "blocking", "Rename it.")), nil)
		wantRules(t, "implement after changes", d.admit(d.next(review, "implement")), implRules(contract.TreePolicyChanged, false))
	})
	t.Run("a red merged check", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, _, _, integ := toIntegrate(t, d)
		_, impl := d.redMergedCheck(integ, sha("e"), sha("c"))
		wantRules(t, "implement after a red merged check", d.admit(impl), implRules(contract.TreePolicyChanged, true))
	})
}

// A question of implement's own between the red merged check and its rerun is no run for rerun's only_after when it
// recorded no output, and the rerun lands (TestARerunAfterAQuestionStillAnswersTheRedMergedCheck); when the question
// recorded an output the newest run is that question, so the resumed job says rerun is not allowed and a rerun ends
// failed(invalid_output) behind a failure gate instead of silently dropping the recorded edit (task 5166).
func TestARerunAfterAQuestionThatRecordedAnOutputIsInvalidOutput(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		name := "a question without an output"
		if recorded {
			name = "a question that recorded an output"
		}
		t.Run(name, func(t *testing.T) {
			d := newDevWorldV8(t)
			_, _, _, _, again := toRedMergedCheck(t, d)
			var out *contract.StageOutput
			if recorded {
				out = output(again, sha("c"), sha("6"))
			}
			d.finish(again, implSchema, contract.StageOutcomeBlocked, implBody("blocked"), out)
			asked := d.answerAndResume("implement")
			if got := d.admit(asked).Spec.Agent.Outcomes["rerun"]; got.Allowed == recorded {
				t.Fatalf("the resumed job's rerun allowed = %v, want %v", got.Allowed, !recorded)
			}
			d.finish(asked, implSchema, "rerun", implRerun(), nil)
			if recorded {
				wantInvalidOutput(t, d, asked)
				return
			}
			if g := d.openGate(); g != nil {
				t.Fatalf("the rerun after a question without an output opened gate %+v", *g)
			}
			d.next(asked, "merged_check")
		})
	}
}

// The landing after a rerun takes the change's own summary: not the rerun's, and not that of a question implement
// asked between the red merged check and the rerun, which recorded no output (task 5168).
func TestALandingAfterAQuestionAndARerunKeepsTheChangesSummary(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, _, _, again := toRedMergedCheck(t, d)
	asking := implBody("blocked")
	asking["summary"] = "I need to know whether the flaky step may be re-run."
	d.finish(again, implSchema, contract.StageOutcomeBlocked, asking, nil)
	asked := d.answerAndResume("implement")
	d.admit(asked)
	d.finish(asked, implSchema, "rerun", implRerun(), nil)
	recheck := d.next(asked, "merged_check")
	d.admit(recheck)
	d.finish(recheck, checkSchema, contract.StageOutcomePassed, checkBody("passed", sha("c")), nil)
	second := d.next(recheck, "integrate")
	job := d.admit(second)
	if job.Spec.Integrate == nil || len(job.Spec.Integrate.Members) != 1 {
		t.Fatalf("spec %+v, want the integrate part with 1 member", job.Spec)
	}
	msg := job.Spec.Integrate.Members[0].Message
	if !strings.Contains(msg, "\n\n"+implSummary+"\n\n") {
		t.Fatalf("the landing's message %q, want the change's summary %q", msg, implSummary)
	}
	for _, other := range []string{asking["summary"].(string), rerunSummary} {
		if strings.Contains(msg, other) {
			t.Errorf("the landing's message %q carries %q", msg, other)
		}
	}
}

// renamedTestsSchema is the shipped result.tests.v3 with test_right renamed tests_stand, outcome and member.
const renamedTestsSchema = contract.OutputContract("faro/result.tests-renamed.v1")

// renamedDevRepo is the shipped dev.repo whose test author answers a return with tests_stand instead of test_right,
// every rule declared for the renamed outcome, and the schema it names.
func renamedDevRepo(t *testing.T) ([]byte, map[string][]byte) {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal(shipped.AllSchemas(t)["schemas/result.tests.v3.json"], &schema); err != nil {
		t.Fatal(err)
	}
	schema["$id"] = string(renamedTestsSchema)
	props := schema["properties"].(map[string]any)
	props["tests_stand"] = props["test_right"]
	delete(props, "test_right")
	props["status"].(map[string]any)["enum"] = []any{"done", "blocked", "tests_stand", "no_tests"}
	required := schema["required"].([]any)
	for i, r := range required {
		if r == "test_right" {
			required[i] = "tests_stand"
		}
	}

	var d map[string]any
	if err := json.Unmarshal(shipped.Released(t, "dev.repo", 8), &d); err != nil {
		t.Fatal(err)
	}
	prec := func(stage, outcome string) map[string]any { return map[string]any{"stage": stage, "outcome": outcome} }
	rules := map[string]map[string]any{
		"write_tests": {
			"done":    map[string]any{"tree_policy": "changed"},
			"blocked": map[string]any{"tree_policy": "any"},
			"tests_stand": map[string]any{"tree_policy": "unchanged", "required_members": []any{"tests_stand"},
				"only_after": prec("implement", "test_wrong")},
			"no_tests": map[string]any{"tree_policy": "unchanged", "required_members": []any{"no_tests"},
				"not_after": prec("implement", "test_wrong")},
		},
		"implement": {
			"done": map[string]any{"tree_policy": "changed", "tree_policy_after": []any{
				map[string]any{"stage": "write_tests", "outcome": "done", "tree_policy": "empty_commit"},
				map[string]any{"stage": "write_tests", "outcome": "tests_stand", "tree_policy": "empty_commit"}}},
			"blocked":    map[string]any{"tree_policy": "any"},
			"test_wrong": map[string]any{"tree_policy": "any", "required_members": []any{"test_wrong"}},
			"rerun": map[string]any{"tree_policy": "unchanged", "required_members": []any{"rerun"},
				"only_after": prec("merged_check", "failed")},
		},
		"review": {"approve": map[string]any{}, "changes": map[string]any{}, "blocked": map[string]any{}},
	}
	for _, s := range d["stages"].([]any) {
		m := s.(map[string]any)
		a, ok := m["agent"].(map[string]any)
		if !ok {
			continue
		}
		a["outcomes"] = rules[m["id"].(string)]
		if m["id"] == "write_tests" {
			a["result_schema"] = string(renamedTestsSchema)
		}
	}
	for _, e := range d["edges"].([]any) {
		if m := e.(map[string]any); m["from"] == "write_tests" && m["on"] == "test_right" {
			m["on"] = "tests_stand"
		}
	}
	return mustJSON(t, d), map[string][]byte{"schemas/result.tests-renamed.v1.json": mustJSON(t, schema)}
}

// renamedBody is a body of renamedTestsSchema ending status, carrying the reason exactly on tests_stand.
func renamedBody(status string) map[string]any {
	body := devBody(status)
	body["tests_stand"], body["no_tests"] = nil, nil
	if status == "tests_stand" {
		body["tests_stand"] = rightTest()
	}
	return body
}

// A declaration whose test author keeps its tests with tests_stand instead of test_right routes by its rules alone:
// the entry author's tests_stand breaks its only_after and ends failed(invalid_output); after the implementer's
// test_wrong the author's job allows it, it answers the return and implement runs fresh on the rerun side of the
// return, its done an empty commit when unchanged.
func TestRenamedOutcomesFollowTheirDeclaredRules(t *testing.T) {
	raw, schemas := renamedDevRepo(t)
	t.Run("without a return", func(t *testing.T) {
		d := newDevWorldWith(t, "dev.repo", raw, schemas)
		tests := d.submit()
		if d.admit(tests).Spec.Agent.Outcomes["tests_stand"].Allowed {
			t.Fatal("the entry author's job allows tests_stand")
		}
		d.finish(tests, renamedTestsSchema, "tests_stand", renamedBody("tests_stand"), nil)
		wantInvalidOutput(t, d, tests)
	})
	t.Run("answering a return", func(t *testing.T) {
		d := newDevWorldWith(t, "dev.repo", raw, schemas)
		tests := d.submit()
		d.admit(tests)
		d.finish(tests, renamedTestsSchema, contract.StageOutcomeDone, renamedBody("done"), output(tests, sha("b"), sha("1")))
		impl := d.next(tests, "implement")
		d.admit(impl)
		d.finish(impl, implSchema, "test_wrong", implBody("test_wrong"), output(impl, sha("1"), sha("2")))
		returned := d.next(impl, "write_tests")
		job := d.admit(returned)
		wantTestReturn(t, "returned write_tests", job, contract.TestReturnSideAnswer, impl)
		if !job.Spec.Agent.Outcomes["tests_stand"].Allowed {
			t.Fatal("the returned author's job does not allow tests_stand")
		}
		d.finish(returned, renamedTestsSchema, "tests_stand", renamedBody("tests_stand"), nil)
		rerun := d.next(returned, "implement")
		job = d.admit(rerun)
		wantTestReturn(t, "implement after tests_stand", job, contract.TestReturnSideRerun, impl)
		if p := job.Spec.Agent.Outcomes["done"].TreePolicy; p == nil || *p != contract.TreePolicyEmptyCommit {
			t.Fatalf("implement's done policy %v after tests_stand, want empty_commit", p)
		}
	})
}
