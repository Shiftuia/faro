package step10_test

// A return from a failed integrate and the repo contract's protected paths (task 20162; the regression 7c250027 brought
// in, live on tasks 15760, 15830, 18240 and 18152): main took a protected edit before the landing, the merged tree's
// check failed, and the implement run that takes that result as its input brings its change onto main itself, so its
// tree holds main's protected guide. One rule decides what a run changed, for every run: a path counts only if the
// tree differs at it from the run's start and from current main. The run is never refused for the guide it took from
// main, whether or not Prepare started it on main, and is still refused for a protected path it changes itself. The
// fixture is integrate_test.go's; the main commit and the hooks are integrate_protected_test.go's.

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// redMergedCheck is a beforeIntegrate hook: before the first integrate, main takes a commit editing the program and the
// protected guide (*m1), and that integrate's check writes a go test FAIL line; every later check writes "ok".
func redMergedCheck(t *testing.T, repo contract.ConfigReposElem, m1 *string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	moves := mainMovesWithAProtectedEdit(t, repo, m1)
	return func(t *testing.T, fake fakePodman, n int, job contract.Job) {
		moves(t, fake, n, job)
		if n == 0 {
			fake.put(t, "check-stdout", "--- FAIL: TestMergedTree (0.01s)\nmerged tree broken\n")
			return
		}
		fake.put(t, "check-stdout", "ok\n")
	}
}

// refusedAfterTheFailure is an afterRun hook stopping the test at once, naming the failure, when the implement run an
// integrate result returned to ends failed: otherwise its refusal surfaces only as the ladder's unscripted retry.
func refusedAfterTheFailure(t *testing.T, job contract.Job) {
	if !returnedFrom(job) {
		return
	}
	var exit struct {
		Failure *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	}
	must(t, json.Unmarshal(read(t, filepath.Join(string(job.Paths.RunDir), "exit.json")), &exit))
	if exit.Failure != nil {
		t.Fatalf("the implement run after the failed integrate ended %s %+v, want success: the guide it took from main is "+
			"not its change", exit.Failure.Class, exit.Failure.ValidatorErrors)
	}
}

// After implement's base was fixed, main took a commit editing the program and the protected guide; the task's note
// merges cleanly on it but the merged tree's check fails, so integrate ends failed naming that main. The implement run
// that takes the failed result brings main's program and guide into its tree and adds its fix: it succeeds with an
// output holding main's guide instead of failing permission_violation, and the next integrate lands the note and the
// fix alone as one commit on that main.
func TestAReturnFromAFailedIntegrateThatTookMainsProtectedEditLands(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, integrateExits: []string{"3"},
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{
				{stage: "implement", edit: editFiles(map[string]string{"notes/change.txt": "the agent's work\n"})},
				{stage: "implement", edit: rebasedOntoMain(map[string]string{"notes/fix.txt": "the fix\n"})},
			}}},
			beforeIntegrate: redMergedCheck(t, repo, &m1), afterRun: refusedAfterTheFailure})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		equal(t, "failed main", string(integrateOutcome(t, runs[3], contract.IntegrateStatusFailed).Main), m1)
		wantReturnedInput(t, out, runs[4], runs[3])
		returned := runs[4]
		if returned.State != contract.StageRunStateSucceeded || returned.Output == nil {
			t.Fatalf("the implement run after the failed integrate ended %s(%s) with output %v, want succeeded with an output: "+
				"the guide it took from main is not its change", returned.State, optional(returned.FailureClass), returned.Output)
		}
		equal(t, "the returned output's guide", git(t, string(repo.Path), "show", string(returned.Output.Commit)+":docs/guide.md"),
			strings.TrimSpace(mainsGuide))

		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt\nnotes/fix.txt")
		equal(t, "landed guide", git(t, live, "show", commit+":docs/guide.md"), strings.TrimSpace(mainsGuide))
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantOnlyFastForwards(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// The same failed integrate, but the returned run, after bringing main into its tree, rewrites main's protected guide
// to content of its own: it fails permission_violation naming the guide with no output or out ref, its one retry
// refused the same way opens the failure gate, and nothing lands.
func TestAFailedIntegratesReturnedImplementsOwnProtectedChangeIsStillRefused(t *testing.T) {
	t.Parallel()
	own := map[string]string{"docs/guide.md": "guide, rewritten by the agent\n", "notes/fix.txt": "the fix\n"}
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, integrateExits: []string{"3"},
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{
				{stage: "implement", edit: editFiles(map[string]string{"notes/change.txt": "the agent's work\n"})},
				{stage: "implement", edit: rebasedOntoMain(own)},
				{stage: "implement", edit: rebasedOntoMain(own)},
			}}},
			beforeIntegrate: redMergedCheck(t, repo, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "implement")
		integrateOutcome(t, runs[3], contract.IntegrateStatusFailed)
		wantReturnedInput(t, out, runs[4], runs[3])
		wantRetried(t, out.jobs, out.details[0], repo, runs[4], runs[5], contract.FailureClassPermissionViolation,
			"protected", "docs/guide.md")
		if o := out.details[0].Task.Outcome; o != nil && o.Code == "landed" {
			t.Fatalf("outcome %+v, want the task not landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), m1)
		equal(t, "live main", liveMain(t, repo), m0)
		wantOnlyFastForwards(t, repo)
	})
}
