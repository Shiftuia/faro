package step10_test

// An implementer that edits a protected test is not stopped (task 6162, live video-studio 5832): when every protected
// path its tree changes is one of the test author's tests, the harvest leaves those edits out of the implementer's
// commit and the run becomes a test_wrong return to the test author, whose job carries the protected diff and the
// implementer's reason as evidence. The implementer never lands a test change. A protected path that is no test (a
// contract) is still refused permission_violation, with or without a test edit beside it.

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// implementerReason is the scripted implementer's own account of its test edit, in its summary and changes_md.
const implementerReason = "The fixture test wants 2 but AC-1 says 1, so I corrected the test to want 1."

// protectedContract is the fixture's contract file, under the repo contract's protected entry "contracts".
const protectedContract = "contracts/api.json"

// contractFixture is a fixture repo whose contract protects "contracts" and an anchored docs entry and whose main holds
// protectedContract, with the run fixture whose fake Podman PATH reaches the host's git.
func contractFixture(t *testing.T) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	gitPath := lookGit(t)
	repo := devRepo(t, map[string]string{
		"faro-contract.toml": devContract(devTable("build", `["contracts", "docs/"]`, "1024")),
		protectedContract:    "{\"version\": 1}\n",
		"docs/guide.md":      "guide\n",
		"src/main.go":        "package main\n",
	}, nil)
	f := preparedRun(t)
	withGit(t, f, gitPath)
	return f, repo
}

// doneWithReason is a done result whose summary and changes_md give implementerReason.
func doneWithReason() map[string]any {
	return map[string]any{"status": "done", "summary": implementerReason, "changes_md": implementerReason}
}

// returnedDispute requires the author run's published job to answer the return from run from, its input being that
// run's test_wrong, and returns the disputed tests and the evidence the author sees.
func returnedDispute(t *testing.T, out returnOutcome, author contract.StageRunRecord, from contract.UUID) ([]any, string) {
	t.Helper()
	wantReturn(t, out, author.ID, contract.TestReturnSideAnswer, from)
	in := out.jobs[author.ID].Spec.Agent.Inputs.StageResult
	if in == nil || in.StageRunID != from || in.RoutingKey != "test_wrong" {
		t.Fatalf("returned author's input %+v, want implement run %s's test_wrong", in, from)
	}
	if status := in.Body["status"]; status != "test_wrong" {
		t.Errorf("the author's input has status %v, want test_wrong, as its routing key", status)
	}
	body, ok := in.Body["test_wrong"].(map[string]any)
	if !ok {
		t.Fatalf("the author's input carries test_wrong %v, want an object", in.Body["test_wrong"])
	}
	tests, _ := body["tests"].([]any)
	evidence, _ := body["evidence"].(string)
	if len(tests) == 0 || evidence == "" {
		t.Fatalf("the author's input test_wrong %v, want its tests and evidence", body)
	}
	return tests, evidence
}

// namesTest reports whether one of tests names path in its test.
func namesTest(tests []any, path string) bool {
	return slices.ContainsFunc(tests, func(e any) bool {
		test, _ := e.(map[string]any)["test"].(string)
		return strings.Contains(test, path)
	})
}

// givesReason reports whether the evidence or one of the tests' reasons holds reason.
func givesReason(tests []any, evidence, reason string) bool {
	return strings.Contains(evidence, reason) || slices.ContainsFunc(tests, func(e any) bool {
		text, _ := e.(map[string]any)["reason"].(string)
		return strings.Contains(text, reason)
	})
}

// wantConvertedReturn requires run to have succeeded on test_wrong with no gate open.
func wantConvertedReturn(t *testing.T, out returnOutcome, run contract.StageRunRecord) {
	t.Helper()
	if run.State != contract.StageRunStateSucceeded || run.RoutingKey == nil || *run.RoutingKey != "test_wrong" {
		t.Fatalf("implement %s(%s) on %v, want succeeded on test_wrong", run.State, optional(run.FailureClass), run.RoutingKey)
	}
	for _, g := range out.detail.Gates {
		t.Errorf("gate %s (%s) opened, want none: the return is the edge's first", g.ID, g.Kind)
	}
}

// The live case: the implementer writes its code, corrects the protected test it holds wrong and ends done. The run
// succeeds as a test_wrong return: its output records the code alone on the tests' commit, the returned author's job
// carries the test, the diff and the implementer's reason, and its checkout holds the implementer's code beside the
// test as the author wrote it. The author's fix then reaches the check through the fresh implement run.
func TestImplementersProtectedTestEditReturnsToTheTestAuthorWithItsDiff(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 6\n", fixtureTest: "want 1\n"}),
				doneWithReason()},
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		tests, impl, returned, rerun := runs[0], runs[1], runs[2], runs[3]
		wantConvertedReturn(t, out, impl)
		if impl.Output == nil || tests.Output == nil {
			t.Fatalf("implement output %v and tests output %v, want both recorded", impl.Output, tests.Output)
		}
		equal(t, "the implementer's commit's paths", changedPaths(t, repo.Path, string(tests.Output.Commit),
			string(impl.Output.Commit)), "src/code.go")
		disputed, evidence := returnedDispute(t, out, returned, impl.ID)
		if !namesTest(disputed, fixtureTest) {
			t.Errorf("disputed tests %v, want one naming %s", disputed, fixtureTest)
		}
		for _, line := range []string{fixtureTest, "-want 2", "+want 1"} {
			if !strings.Contains(evidence, line) {
				t.Errorf("evidence %q lacks %q of the protected diff", evidence, line)
			}
		}
		if !givesReason(disputed, evidence, implementerReason) {
			t.Errorf("neither the evidence %q nor the tests %v give the implementer's reason", evidence, disputed)
		}
		equal(t, "the returned author's checkout", out.jobs[returned.ID].Repos[0].Checkout.Commit, impl.Output.Commit)
		equal(t, "the implementer's code in the author's checkout", out.found[returned.ID]["src/code.go"], "package main // 6\n")
		equal(t, "the author's own test in its checkout", out.found[returned.ID][fixtureTest], "want 2\n")
		wantReturn(t, out, rerun.ID, contract.TestReturnSideRerun, impl.ID)
		wantChecked(t, out, runs[4], rerun.ID, wantEmptyCommit(t, repo, rerun, returned.Output.Commit))
	})
}

// A protected path that is no test stays the implementer's violation: a contract edit beside an edit of the protected
// test fails permission_violation naming the contract, records nothing and never reaches the test author; the
// ladder's one retry (task 8796) reads the contract's path in its job, and the same edit again opens the gate.
// acceptance/harvest pins the contract edited alone.
func TestAnImplementersProtectedContractEditIsStillRefused(t *testing.T) {
	t.Parallel()
	files := map[string]string{"src/code.go": "package main // 11\n", protectedContract: "{\"version\": 2}\n", fixtureTest: "want 1\n"}
	withAdapter(t, func(t *testing.T) {
		f, repo := contractFixture(t)
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(files), doneWithReason()},
			{"implement", editFiles(files), doneWithReason()},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "implement")
		impl := runs[1]
		if impl.State != contract.StageRunStateFailed ||
			optional(impl.FailureClass) != string(contract.FailureClassPermissionViolation) || impl.Output != nil {
			t.Fatalf("implement %s(%s) with output %v, want failed(permission_violation) with none", impl.State,
				optional(impl.FailureClass), impl.Output)
		}
		failure := runFailure(t, out, impl)
		if len(failure.ValidatorErrors) != 1 || failure.ValidatorErrors[0].Path != protectedContract ||
			failure.ValidatorErrors[0].Keyword != "protected" {
			t.Errorf("the run's end failure %+v, want one protected error naming %s", failure, protectedContract)
		}
		if got := refIn(t, repo.Path, outRefOf(impl.ID)); got != "" {
			t.Errorf("the refused harvest left its out ref at %s", got)
		}
		wantRetriedRefusal(t, out, repo, runs[1], runs[2], contract.FailureClassPermissionViolation,
			protectedContract, "protected")
	})
}
