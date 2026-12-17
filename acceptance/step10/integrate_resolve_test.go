package step10_test

// A conflict return that resolves the conflict lands (task 5120; live on #4160, whose second integrate conflicted
// again on the same main commit in its status page). The task and main each add an entry at the same place in a
// guide; the implement run that takes the conflict as its input resolves it the way an agent merges, keeping main's
// entry and its own, and the next integrate lands that resolution instead of conflicting again on the commit the
// return named; a main that moves on after the return, away from the resolved lines, is the one it lands on. The fixture
// is integrate_test.go's, with a contract that leaves the guide unprotected so its edit is ordinary work.
//
// `integrate_resolve_test.go` (task 5120) runs `landingFlow` with a contract protecting `acceptance/` only: the task
// and main's pushed commit each append an entry to the guide, and the returned implement run writes both entries
// (main's first) with its note kept. Before the second integrate the owner pushes an edit of the program, away from
// the resolved lines: the second integrate must land that tree as one commit on that newer main, its guide one line
// past it and its program the owner's.

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// The guide's entries: the task's and main's each appended to the base's "guide\n", and the resolution holding both.
const (
	tasksEntry    = "guide\n- the task's entry\n"
	mainsEntry    = "guide\n- main's entry\n"
	resolvedEntry = "guide\n- main's entry\n- the task's entry\n"
)

// docsUnprotected is the fixture [dev] table protecting a path no test here touches, so the guide is the agent's to edit.
func docsUnprotected() string { return devTable("build", `["acceptance/"]`, "1024") }

// resolvingSteps are the task's two implement runs: the first appends its entry to the guide and adds a note; the
// returned one writes the merge resolution of main's entry and its own, its note kept.
func resolvingSteps() []agentStep {
	note := "the agent's work\n"
	return []agentStep{
		{stage: "implement", edit: editFiles(map[string]string{"docs/guide.md": tasksEntry, "notes/change.txt": note})},
		{stage: "implement", edit: editFiles(map[string]string{"docs/guide.md": resolvedEntry, "notes/change.txt": note})},
	}
}

// mainAddsAnEntryThenMovesOn is a beforeIntegrate hook: before the first integrate run main takes its own guide entry
// (*m1), conflicting with the task's; before the second, the owner pushes an edit of the program (*m2), away from the
// resolved lines.
func mainAddsAnEntryThenMovesOn(t *testing.T, repo contract.ConfigReposElem, m1, m2 *string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	return func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
		switch n {
		case 0:
			*m1 = laptopPush(t, repo, map[string]string{"docs/guide.md": mainsEntry}, "main adds its guide entry")
		case 1:
			*m2 = laptopPush(t, repo, map[string]string{"src/main.go": mainsLine}, "main moves on after the return")
		}
	}
}

// wantDocsConflict requires integrate run integ to have conflicted on the guide alone against main's commit main.
func wantDocsConflict(t *testing.T, integ contract.StageRunRecord, main string) {
	t.Helper()
	conflict := integrateOutcome(t, integ, contract.IntegrateStatusConflict)
	equal(t, "conflict main", string(conflict.Main), main)
	if !slices.Equal(conflict.Paths, []contract.RelPath{"docs/guide.md"}) || conflict.Commit != nil || conflict.CheckedBy != nil {
		t.Fatalf("conflict %+v, want the path docs/guide.md alone, no commit and no check", conflict)
	}
}

// The task and main each add an entry at the end of the guide: the first integrate conflicts on it naming main's
// commit, the returned implement run resolves it keeping both entries, and the second integrate merges that resolution
// onto the newer main the owner pushed meanwhile instead of conflicting on the commit the return named; that merged
// tree was never checked, so it ends unchecked, the merged check passes it and the third integrate lands it as one
// commit on that main, on the remote and in the live_path, holding both the resolution and the owner's later edit.
func TestAConflictReturnThatResolvesADocsLineLandsOnTheNextIntegrate(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, docsUnprotected())
		live := string(*repo.LivePath)
		var m1, m2 string
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks:           []landingTask{{title: "Add a status entry", steps: resolvingSteps()}},
			beforeIntegrate: mainAddsAnEntryThenMovesOn(t, repo, &m1, &m2)})
		if runs, _ := runsOf(out.details[0]); len(runs) == 8 && runs[7].RoutingKey != nil &&
			string(*runs[7].RoutingKey) == string(contract.IntegrateStatusConflict) {
			t.Fatalf("the second integrate conflicted again (%v): the returned run's resolution against main's commit %s "+
				"must land on it", *runs[7].Result, m2)
		}
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver",
			"integrate", "merged_check", "integrate")
		wantDocsConflict(t, runs[3], m1)
		wantReturnedInput(t, out, runs[4], runs[3])

		merged := wantUnchecked(t, repo, runs[7], m2)
		landed := integrateOutcome(t, runs[9], contract.IntegrateStatusLanded)
		equal(t, "landed main, the one the owner pushed after the return", string(landed.Main), m2)
		commit := wantLanded(t, landed, 1, runs[8].ID)
		equal(t, "the landed tree, the merged check's", treeOf(t, live, commit), treeOf(t, string(repo.Path), merged))
		equal(t, "the newer main's parents", parentsOf(t, repo.Remote, m2), m1)
		equal(t, "landed parents", parentsOf(t, live, commit), m2)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m2, commit), "docs/guide.md\nnotes/change.txt")
		equal(t, "the landing's guide diff", git(t, live, "diff", "--numstat", m2, commit, "--", "docs/guide.md"),
			"1\t0\tdocs/guide.md")
		equal(t, "landed guide", git(t, live, "show", commit+":docs/guide.md")+"\n", resolvedEntry)
		equal(t, "landed program", git(t, live, "show", commit+":src/main.go")+"\n", mainsLine)
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}
