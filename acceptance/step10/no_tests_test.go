package step10_test

// The test author's no_tests through the writer, the dispatcher, the container worker and its harvest on local Git:
// an author that changes nothing and ends no_tests records no output and no out ref, and implement runs as after
// done, from the main pin, its prompt carrying the reasons; no_tests on a changed tree is refused before anything is
// recorded.
//
// `no_tests_test.go` (task 2439, no-tests) runs `returnFlow` with the author's `no_tests` (scripted results carry
// `no_tests: null` unless set). On an unchanged tree it succeeds with no output or out ref; the implement job has no
// checkout or protected output, `inputs.no_tests` names the run and its reasons, and its prompt file holds each
// reason; the task ends `checked` on implement's commit over main. On a changed tree it fails `invalid_output` with no
// output or out ref behind a failure gate, and implement never runs.

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// noTestsReasons are the scripted author's reasons that the task needs no test.
var noTestsReasons = []string{"The findings change documentation alone.", "AGENTS.md: tests never assert documentation text."}

func noTests() map[string]any {
	reasons := make([]any, 0, len(noTestsReasons))
	for _, r := range noTestsReasons {
		reasons = append(reasons, r)
	}
	return map[string]any{"status": "no_tests", "no_tests": map[string]any{"reasons": reasons}}
}

// no_tests on an unchanged tree is a success with no output: implement starts from the main pin with nothing
// protected and the reasons in its typed inputs and prompt, its change reaches the check, and the task ends checked.
func TestNoTestsOnAnUnchangedTreeRunsImplement(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{
			{"write_tests", unchanged, noTests()},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // docs\n"}), nil},
		}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "check")
		tests, impl := runs[0], runs[1]
		if tests.State != contract.StageRunStateSucceeded || tests.RoutingKey == nil || *tests.RoutingKey != "no_tests" ||
			tests.Output != nil {
			t.Fatalf("no_tests run %s(%s) key %v with output %v, want succeeded on no_tests with none", tests.State,
				optional(tests.FailureClass), tests.RoutingKey, tests.Output)
		}
		if got := refIn(t, repo.Path, outRefOf(tests.ID)); got != "" {
			t.Errorf("the no_tests run left an out ref at %s", got)
		}
		if len(out.detail.Gates) != 0 {
			t.Fatalf("gates %+v, want none", out.detail.Gates)
		}

		job := out.jobs[impl.ID]
		if co := job.Repos[0].Checkout; co != nil {
			t.Fatalf("implement checkout %+v, want none: it starts at the main pin", co)
		}
		if job.Dev == nil || len(job.Dev.ProtectedOutputs) != 0 || len(job.Dev.ProtectedExact) != 0 {
			t.Fatalf("implement dev %+v, want no protected output", job.Dev)
		}
		wantReturn(t, out, impl.ID, "", "")
		got := job.Spec.Agent.Inputs.NoTests
		if got == nil || got.StageRunID != tests.ID || !slices.Equal(got.Reasons, noTestsReasons) {
			t.Fatalf("implement inputs no_tests %+v, want run %s's reasons %q", got, tests.ID, noTestsReasons)
		}
		prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))
		for _, r := range noTestsReasons {
			if !strings.Contains(prompt, r) {
				t.Errorf("implement prompt lacks the reason %q", r)
			}
		}

		main := git(t, repo.Remote, "rev-parse", "refs/heads/main")
		if impl.Output == nil || string(impl.Output.Base) != main {
			t.Fatalf("implement output %+v, want a commit on main %s", impl.Output, main)
		}
		equal(t, "implement changed paths", changedPaths(t, repo.Path, main, string(impl.Output.Commit)), "src/code.go")
		wantChecked(t, out, runs[2], impl.ID, impl.Output.Commit)
	})
}

// no_tests on a changed tree is refused before anything is recorded: the run fails invalid_output with no output and
// no out ref, the ladder retries it once naming the refusal (task 8796), the retry refused the same way opens a
// failure gate, and implement never runs.
func TestNoTestsWithAChangedTreeIsRefused(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		refusedStep := agentStep{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), noTests()}
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{refusedStep, refusedStep}})
		runs := wantStages(t, out.detail, "write_tests", "write_tests")
		refused := runs[0]
		if refused.State != contract.StageRunStateFailed || optional(refused.FailureClass) != string(contract.FailureClassInvalidOutput) ||
			refused.Output != nil {
			t.Fatalf("no_tests on a changed tree %s(%s) with output %v, want failed(invalid_output) with none",
				refused.State, optional(refused.FailureClass), refused.Output)
		}
		if got := refIn(t, repo.Path, outRefOf(refused.ID)); got != "" {
			t.Errorf("the refused harvest left its out ref at %s", got)
		}
		wantRetriedRefusal(t, out, repo, runs[0], runs[1], contract.FailureClassInvalidOutput, "changed")
	})
}
