package step10_test

// A return from a red merged check and the repo contract's protected paths (task 20162; the regression 7c250027 brought
// in, live on tasks 15760, 15830, 18240 and 18152): main took a protected edit before the landing, the merged tree's
// check failed (since task 48775 the merged_check stage's run on the merged commit integrate recorded), and the
// implement run that takes that verdict as its input starts from the merged commit, so its tree holds main's protected
// guide. One rule decides what a run changed, for every run: a path counts only if the tree differs at it from the
// run's start and from current main. The run is never refused for the guide it took from main, and is still refused
// for a protected path it changes itself. The fixture is integrate_test.go's; the main commit and the hooks are
// integrate_protected_test.go's.
//
// `integrate_failed_test.go` (task 20162) is the same with main's push merging cleanly and the first integrate's check
// exiting 3 (`failed`): the returned implement run's tree is main's program and guide plus the note and its fix, by
// hand or from Prepare's rebase alike; it must succeed (its `exit.json` naming no failure) and land the note and the
// fix alone on that main, and the same return rewriting the guide must end `failed(permission_violation)` naming it,
// its retry too, nothing landed.

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// redAfterAProtectedEdit is the flow's hooks: before the first integrate, main takes a commit editing the program and
// the protected guide (*m1), and the first merged check writes a go test FAIL line and exits 3; every later merged
// check writes "ok".
func redAfterAProtectedEdit(t *testing.T, flow landingFlow, m1 *string) landingFlow {
	t.Helper()
	flow.beforeIntegrate = mainMovesWithAProtectedEdit(t, flow.repo, m1)
	flow.mergedExits = []string{"3"}
	flow.beforeMergedCheck = func(t *testing.T, fake fakePodman, n int, _ contract.Job) {
		if n == 0 {
			fake.put(t, "check-stdout", "--- FAIL: TestMergedTree (0.01s)\nmerged tree broken\n")
			return
		}
		fake.put(t, "check-stdout", "ok\n")
	}
	return flow
}

// returnedFromMergedCheck reports whether job is an implement run whose input is a merged check's verdict.
func returnedFromMergedCheck(job contract.Job) bool {
	return job.Stage == "implement" && job.Spec.Agent != nil && job.Spec.Agent.Inputs.StageResult != nil &&
		job.Spec.Agent.Inputs.StageResult.Stage == "merged_check"
}

// refusedAfterTheFailure is an afterRun hook stopping the test at once, naming the failure, when the implement run a
// red merged check returned to ends failed: otherwise its refusal surfaces only as the ladder's unscripted retry.
func refusedAfterTheFailure(t *testing.T, job contract.Job) {
	if !returnedFromMergedCheck(job) {
		return
	}
	var exit struct {
		Failure *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	}
	must(t, json.Unmarshal(read(t, filepath.Join(string(job.Paths.RunDir), "exit.json")), &exit))
	if exit.Failure != nil {
		t.Fatalf("the implement run after the red merged check ended %s %+v, want success: the guide it took from main is "+
			"not its change", exit.Failure.Class, exit.Failure.ValidatorErrors)
	}
}

// After implement's base was fixed, main took a commit editing the program and the protected guide; the task's note
// merges cleanly on it, so integrate ends unchecked naming that main, and the merged check fails. The implement run
// that takes the red verdict starts on the merged commit, which holds main's program and guide, and adds its fix: it
// succeeds with an output holding main's guide instead of failing permission_violation, and the next integrate lands
// the note and the fix alone as one commit on that main, reusing the fix's check.
func TestAReturnFromARedMergedCheckThatTookMainsProtectedEditLands(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, redAfterAProtectedEdit(t, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{
				{stage: "implement", edit: editFiles(map[string]string{"notes/change.txt": "the agent's work\n"})},
				{stage: "implement", edit: rebasedOntoMain(map[string]string{"notes/fix.txt": "the fix\n"})},
			}}},
			afterRun: refusedAfterTheFailure}, &m1))
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "merged_check", "implement", "check",
			"deliver", "integrate")
		merged := wantUnchecked(t, repo, runs[3], m1)
		equal(t, "the red merged check's commit", string(checkVerdict(t, runs[4], contract.CheckStatusFailed).Commit), merged)
		returned := runs[5]
		if returned.State != contract.StageRunStateSucceeded || returned.Output == nil {
			t.Fatalf("the implement run after the red merged check ended %s(%s) with output %v, want succeeded with an output: "+
				"the guide it took from main is not its change", returned.State, optional(returned.FailureClass), returned.Output)
		}
		equal(t, "the returned output's guide", git(t, string(repo.Path), "show", string(returned.Output.Commit)+":docs/guide.md"),
			strings.TrimSpace(mainsGuide))

		commit := wantLanded(t, integrateOutcome(t, runs[8], contract.IntegrateStatusLanded), 1, runs[6].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt\nnotes/fix.txt")
		equal(t, "landed guide", git(t, live, "show", commit+":docs/guide.md"), strings.TrimSpace(mainsGuide))
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantNoIntegrateContainer(t, f, out.details[0])
		wantOnlyFastForwards(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// The same red merged check, but the returned run rewrites main's protected guide to content of its own: it fails
// permission_violation naming the guide with no output or out ref, its one retry refused the same way opens the
// failure gate, and nothing lands.
func TestARedMergedChecksReturnedImplementsOwnProtectedChangeIsStillRefused(t *testing.T) {
	t.Parallel()
	own := map[string]string{"docs/guide.md": "guide, rewritten by the agent\n", "notes/fix.txt": "the fix\n"}
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		var m1 string
		out := runLandingFlow(t, f, redAfterAProtectedEdit(t, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{
				{stage: "implement", edit: editFiles(map[string]string{"notes/change.txt": "the agent's work\n"})},
				{stage: "implement", edit: rebasedOntoMain(own)},
				{stage: "implement", edit: rebasedOntoMain(own)},
			}}}}, &m1))
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "merged_check", "implement", "implement")
		wantUnchecked(t, repo, runs[3], m1)
		wantRetried(t, out.jobs, out.details[0], repo, runs[5], runs[6], contract.FailureClassPermissionViolation,
			"protected", "docs/guide.md")
		if o := out.details[0].Task.Outcome; o != nil && o.Code == "landed" {
			t.Fatalf("outcome %+v, want the task not landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), m1)
		equal(t, "live main", liveMain(t, repo), m0)
		wantOnlyFastForwards(t, repo)
	})
}
