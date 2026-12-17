package step10_test

// A conflict return's rebase and the repo contract's protected paths (task 3081; live on tasks 1596 and 2806): the
// implement run that takes an integrate conflict as its input rebases its change onto the main commit the conflict
// names, so its tree also holds main's own changes since the task's base. The harvest's protected-path check leaves
// those out, comparing against that main commit, and still refuses a protected path the agent itself changed. The
// fixture is integrate_test.go's: a bare remote with the owner's live clone, main pushed from another clone.
//
// `integrate_protected_test.go` (task 3081) runs `landingFlow` with main's pushed commit also editing the fixture's
// guide, under its protected docs directory: the returned implement run's tree is main's program and guide plus the
// task's note (its rebase onto the conflict's main), which must succeed and land as one commit on that main changing
// `notes/change.txt` alone; the same return plus the agent's own edit of a protected path (the guide main edited, to
// its own content, or a new file in that directory) must still end `failed(permission_violation)` with no output or
// out ref, the remote's and live main unmoved.

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// mainsGuide is main's edit of the guide, a file under a directory the fixture's contract protects.
const mainsGuide = "guide, as main has it\n"

// mainMovesWithAProtectedEdit is mainMovesBeforeTheFirstIntegrate whose pushed commit also edits the protected
// guide.
func mainMovesWithAProtectedEdit(t *testing.T, repo contract.ConfigReposElem,
	m1 *string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	return func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
		if n == 0 {
			*m1 = laptopPush(t, repo, map[string]string{"src/main.go": mainsLine, "docs/guide.md": mainsGuide},
				"main edits the program and the guide")
		}
	}
}

// rebasedOntoMain is the returned implement run's work tree after rebasing its change onto main's commit: main's
// program and guide, the task's note kept, and extra, the agent's own further edits.
func rebasedOntoMain(extra map[string]string) func(t *testing.T, ws string) {
	files := map[string]string{"src/main.go": mainsLine, "docs/guide.md": mainsGuide}
	for name, content := range extra {
		files[name] = content
	}
	return editFiles(files)
}

// After implement's base was fixed, main took a commit editing both the line the task edits and the protected
// guide. The conflict returns the task to implement, which rebases onto that commit: its tree differs from its
// base in the guide only by main's edit, so its harvest records the change instead of refusing it, and the
// rebased change lands on main as one commit holding only the task's own work, main's guide kept.
func TestAReturnedRebaseOverMainsProtectedEditLands(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"})},
			{stage: "implement", edit: rebasedOntoMain(nil)},
		}}},
			beforeIntegrate: mainMovesWithAProtectedEdit(t, repo, &m1)})
		runs, stages := runsOf(out.details[0])
		want := []contract.Key{"implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate"}
		if !slices.Equal(stages, want) {
			t.Fatalf("runs at %v (%q), want %v: the rebased implement run must not be refused for main's protected edit",
				stages, ended(runs), want)
		}
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		wantReturnedInput(t, out, runs[4], runs[3])
		rebased := runs[4]
		if rebased.State != contract.StageRunStateSucceeded || rebased.Output == nil {
			t.Fatalf("the returned implement run ended %s(%s) with output %v, want succeeded with an output",
				rebased.State, optional(rebased.FailureClass), rebased.Output)
		}
		equal(t, "the rebased output's guide", git(t, string(repo.Path), "show", string(rebased.Output.Commit)+":docs/guide.md"),
			strings.TrimSpace(mainsGuide))

		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1, runs[5].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt")
		equal(t, "landed guide", git(t, live, "show", commit+":docs/guide.md"), strings.TrimSpace(mainsGuide))
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		equal(t, "the owner's guide", string(read(t, filepath.Join(live, "docs", "guide.md"))), mainsGuide)
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// The same return, but the agent, after rebasing onto main's commit, changes a protected path itself: the guide main
// edited, to content of its own (acceptance/harvest pins a new protected file past the start). Its harvest refuses the
// run as permission_violation with no output or out ref, its one retry (task 8796) refused the same way opens the
// gate, nothing is delivered or landed again, and the remote's and the live_path's main stay where they were.
func TestAReturnedImplementsOwnProtectedChangeIsStillRefused(t *testing.T) {
	t.Parallel()
	own := map[string]string{"docs/guide.md": "guide, rewritten by the agent\n"}
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"})},
			{stage: "implement", edit: rebasedOntoMain(own)},
			{stage: "implement", edit: rebasedOntoMain(own)},
		}}},
			beforeIntegrate: mainMovesWithAProtectedEdit(t, repo, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "implement")
		integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		wantReturnedInput(t, out, runs[4], runs[3])
		refused := runs[4]
		if refused.State != contract.StageRunStateFailed ||
			optional(refused.FailureClass) != string(contract.FailureClassPermissionViolation) || refused.Output != nil {
			t.Fatalf("the returned implement run ended %s(%s) with output %v, want failed(permission_violation) and none",
				refused.State, optional(refused.FailureClass), refused.Output)
		}
		equal(t, "the refused run's out ref", refIn(t, repo.Path, outRefOf(refused.ID)), "")
		wantRetried(t, out.jobs, out.details[0], repo, runs[4], runs[5], contract.FailureClassPermissionViolation,
			"protected")
		if o := out.details[0].Task.Outcome; o != nil && o.Code == "landed" {
			t.Fatalf("outcome %+v, want the task not landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), m1)
		equal(t, "live main", liveMain(t, repo), m0)
		wantOnlyFastForwards(t, repo)
	})
}
