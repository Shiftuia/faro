package step10_test

// An implementer that edits a protected test is not stopped (task 6162, live video-studio 5832): when every protected
// path its tree changes is one of the test author's tests, the harvest leaves those edits out of the implementer's
// commit and the run becomes a test_wrong return to the test author, whose job carries the protected diff and the
// implementer's reason as evidence. The implementer never lands a test change. A protected path that is no test (a
// contract) is still refused permission_violation, with or without a test edit beside it.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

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

// A run whose only change is the protected test is a return too, never harvest_refused(no_change) for the tree left
// once the test edit is dropped: the author sees the diff and the test as it wrote it.
func TestAnImplementerThatOnlyEditsAProtectedTestReturnsIt(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{fixtureTest: "want 1\n"}), doneWithReason()},
			{"write_tests", unchanged, testRight()},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 7\n"}), nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, returned := runs[1], runs[2]
		wantConvertedReturn(t, out, impl)
		_, evidence := returnedDispute(t, out, returned, impl.ID)
		if !strings.Contains(evidence, "+want 1") {
			t.Errorf("evidence %q lacks the implementer's edit", evidence)
		}
		equal(t, "the author's own test in its checkout", out.found[returned.ID][fixtureTest], "want 2\n")
		equal(t, "the author's test in the rerun's checkout", out.found[runs[3].ID][fixtureTest], "want 2\n")
	})
}

// An implementer that ends test_wrong itself but leaves its fix of the test in the tree keeps its own return: its
// listed tests and evidence reach the author with the protected diff added, and the fix is not recorded.
func TestATestWrongWithItsOwnFixOfTheTestKeepsItsReturn(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		own := testWrong()
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 8\n", fixtureTest: "want 1\n"}), own},
			{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, returned := runs[1], runs[2]
		wantConvertedReturn(t, out, impl)
		disputed, evidence := returnedDispute(t, out, returned, impl.ID)
		ownTest := own["test_wrong"].(map[string]any)["tests"].([]any)[0].(map[string]any)["test"].(string)
		if !namesTest(disputed, ownTest) {
			t.Errorf("disputed tests %v, want the implementer's own %q kept", disputed, ownTest)
		}
		for _, part := range []string{"fixture_test.go:1: want 2", "+want 1"} {
			if !strings.Contains(evidence, part) {
				t.Errorf("evidence %q lacks %q", evidence, part)
			}
		}
		equal(t, "the author's own test in its checkout", out.found[returned.ID][fixtureTest], "want 2\n")
		wantChecked(t, out, runs[4], runs[3].ID, wantEmptyCommit(t, repo, runs[3], returned.Output.Commit))
	})
}

// A protected diff longer than test_wrong's evidence may be still returns: the evidence the author's job carries
// fits the implement result's 32000 characters and names the test.
func TestALongProtectedDiffStillFitsTheReturnsEvidence(t *testing.T) {
	t.Parallel()
	var before, after strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&before, "case %04d want 2\n", i)
		fmt.Fprintf(&after, "case %04d want 1\n", i)
	}
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: before.String()}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 9\n", fixtureTest: after.String()}),
				doneWithReason()},
			{"write_tests", unchanged, testRight()},
			{"implement", unchanged, nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "write_tests", "implement", "check")
		impl, returned := runs[1], runs[2]
		wantConvertedReturn(t, out, impl)
		disputed, evidence := returnedDispute(t, out, returned, impl.ID)
		if n := utf8.RuneCountInString(evidence); n > 32000 {
			t.Errorf("evidence of %d characters, want at most 32000", n)
		}
		if !strings.Contains(evidence, fixtureTest) && !namesTest(disputed, fixtureTest) {
			t.Errorf("neither the evidence nor the tests %v name %s", disputed, fixtureTest)
		}
		equal(t, "the author's own test in its checkout", out.found[returned.ID][fixtureTest], before.String())
	})
}

// A protected path that is no test stays the implementer's violation: a contract edit, alone or beside an edit of the
// protected test, fails permission_violation naming the contract, records nothing and never reaches the test author;
// the ladder's one retry (task 8796) reads the contract's path in its job, and the same edit again opens the gate.
func TestAnImplementersProtectedContractEditIsStillRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"the contract alone", map[string]string{"src/code.go": "package main // 10\n", protectedContract: "{\"version\": 2}\n"}},
		{"the contract and the test", map[string]string{"src/code.go": "package main // 11\n",
			protectedContract: "{\"version\": 2}\n", fixtureTest: "want 1\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := contractFixture(t)
				out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
					{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
					{"implement", editFiles(tc.files), doneWithReason()},
					{"implement", editFiles(tc.files), doneWithReason()},
				}})
				runs := wantStages(t, out.detail, "write_tests", "implement", "implement")
				impl := runs[1]
				if impl.State != contract.StageRunStateFailed ||
					optional(impl.FailureClass) != string(contract.FailureClassPermissionViolation) || impl.Output != nil {
					t.Fatalf("implement %s(%s) with output %v, want failed(permission_violation) with none", impl.State,
						optional(impl.FailureClass), impl.Output)
				}
				var exit struct {
					Failure *contract.EventPayloadStageRunEndedFailure `json:"failure"`
				}
				must(t, json.Unmarshal(read(t, filepath.Join(string(out.jobs[impl.ID].Paths.RunDir), "exit.json")), &exit))
				if exit.Failure == nil || len(exit.Failure.ValidatorErrors) != 1 ||
					exit.Failure.ValidatorErrors[0].Path != protectedContract || exit.Failure.ValidatorErrors[0].Keyword != "protected" {
					t.Errorf("the run's end failure %+v, want one protected error naming %s", exit.Failure, protectedContract)
				}
				if got := refIn(t, repo.Path, outRefOf(impl.ID)); got != "" {
					t.Errorf("the refused harvest left its out ref at %s", got)
				}
				wantRetriedRefusal(t, out, repo, runs[1], runs[2], contract.FailureClassPermissionViolation,
					protectedContract, "protected")
			})
		})
	}
}
