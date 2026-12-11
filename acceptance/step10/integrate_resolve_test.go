package step10_test

// A conflict return that resolves the conflict lands (task 5120; live on #4160, whose second integrate conflicted
// again on the same main commit in its status page). The task and main each add an entry at the same place in a
// guide; the implement run that takes the conflict as its input resolves it the way an agent merges, keeping main's
// entry and its own, and the next integrate lands that resolution instead of conflicting again on the commit the
// return named. A main that moves on after the return still lands when it does not touch the resolved lines, and a
// main that edits them again conflicts naming its own newer commit. The fixture is integrate_test.go's, with a
// contract that leaves the guide unprotected so its edit is ordinary work.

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

// mainAddsAnEntryThen is a beforeIntegrate hook: before the first integrate run main takes its own guide entry
// (*m1), conflicting with the task's; before the second, when next is not nil, main takes next's files (*m2).
func mainAddsAnEntryThen(t *testing.T, repo contract.ConfigReposElem, next map[string]string,
	m1, m2 *string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	return func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
		switch {
		case n == 0:
			*m1 = laptopPush(t, repo, map[string]string{"docs/guide.md": mainsEntry}, "main adds its guide entry")
		case n == 1 && next != nil:
			*m2 = laptopPush(t, repo, next, "main moves on after the return")
		}
	}
}

// wantDocsConflict requires integrate run integ to have conflicted on the guide alone against main's commit main.
func wantDocsConflict(t *testing.T, integ contract.StageRunRecord, main string) {
	t.Helper()
	conflict := integrateOutcome(t, integ, contract.IntegrateStatusConflict)
	equal(t, "conflict main", string(conflict.Main), main)
	if !slices.Equal(conflict.Paths, []contract.RelPath{"docs/guide.md"}) || conflict.Commit != nil || conflict.Check != nil {
		t.Fatalf("conflict %+v, want the path docs/guide.md alone, no commit and no check", conflict)
	}
}

// The task and main each add an entry at the end of the guide: the first integrate conflicts on it naming main's
// commit, the returned implement run resolves it keeping both entries, and the second integrate lands that resolution
// as one commit on the same main commit, on the remote and in the live_path, instead of conflicting on it again.
func TestAConflictReturnThatResolvesADocsLineLandsOnTheNextIntegrate(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, docsUnprotected())
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks:           []landingTask{{title: "Add a status entry", steps: resolvingSteps()}},
			beforeIntegrate: mainAddsAnEntryThen(t, repo, nil, &m1, nil)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		wantDocsConflict(t, runs[3], m1)
		wantReturnedInput(t, out, runs[4], runs[3])

		if k := runs[7].RoutingKey; k != nil && string(*k) == string(contract.IntegrateStatusConflict) {
			t.Fatalf("the second integrate conflicted again (%v): the returned run's resolution against main's commit %s "+
				"must land on it", *runs[7].Result, m1)
		}
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "docs/guide.md\nnotes/change.txt")
		equal(t, "the landing's guide diff", git(t, live, "diff", "--numstat", m1, commit, "--", "docs/guide.md"),
			"1\t0\tdocs/guide.md")
		equal(t, "landed guide", git(t, live, "show", commit+":docs/guide.md")+"\n", resolvedEntry)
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

// After the returned implement run resolved the conflict against main's commit m1, main moves on to m2 with an edit
// elsewhere: the second integrate lands the resolution on m2, the newer head it fetched, holding both main's edit and
// the resolved guide, not on the m1 the return named.
func TestAResolvedConflictReturnLandsOnANewerMainThatLeavesItsLinesAlone(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, docsUnprotected())
		live := string(*repo.LivePath)
		var m1, m2 string
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks:           []landingTask{{title: "Add a status entry", steps: resolvingSteps()}},
			beforeIntegrate: mainAddsAnEntryThen(t, repo, map[string]string{"src/main.go": mainsLine}, &m1, &m2)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		wantDocsConflict(t, runs[3], m1)
		equal(t, "the newer main's parents", parentsOf(t, repo.Remote, m2), m1)

		result := integrateOutcome(t, runs[7], contract.IntegrateStatusLanded)
		commit := wantLanded(t, result, 1)
		equal(t, "the landing's main", string(result.Main), m2)
		equal(t, "landed parents", parentsOf(t, live, commit), m2)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m2, commit), "docs/guide.md\nnotes/change.txt")
		equal(t, "landed guide", git(t, live, "show", commit+":docs/guide.md")+"\n", resolvedEntry)
		equal(t, "landed program", git(t, live, "show", commit+":src/main.go")+"\n", mainsLine)
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
	})
}

// After the returned implement run resolved the conflict against m1, main edits the resolved entry again in m2: the
// second integrate conflicts naming m2, the newer commit, not m1 the return named, and, the return's bound spent,
// opens a failure gate with nothing landed.
func TestAResolvedConflictReturnConflictsOnlyWithANewerMainThatEditsItsLines(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, docsUnprotected())
		m0 := liveMain(t, repo)
		var m1, m2 string
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a status entry", steps: resolvingSteps()}},
			beforeIntegrate: mainAddsAnEntryThen(t, repo, map[string]string{"docs/guide.md": "guide\n- main's entry, revised\n"},
				&m1, &m2)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		wantDocsConflict(t, runs[3], m1)
		wantDocsConflict(t, runs[7], m2)
		g := openFailureGate(out.details[0])
		if g == nil || g.StageRunID == nil || *g.StageRunID != runs[7].ID {
			t.Fatalf("open gate %+v, want a failure gate on the second integrate run", g)
		}
		equal(t, "the remote's main", mainHead(t, repo), m2)
		equal(t, "live main", liveMain(t, repo), m0)
		wantOnlyFastForwards(t, repo)
	})
}
