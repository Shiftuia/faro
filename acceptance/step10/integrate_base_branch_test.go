package step10_test

// A task on a base_branch (task 25427): the task's change is every commit its head holds that main does not, the base
// branch's own commits included, not only those since the base branch, in every three-way merge Faro makes (the
// integrate landing, the start of a run a conflict returns, a rebasing check). A merge that git stops with conflicts is
// never committed by integrate or a rebasing check: integrate ends conflict naming the paths git reports, nothing
// pushed and its out ref at main's head, and a rebasing check ends rebase_conflict with no ref. The returned run's
// start commit keeps its specified markers.

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

const (
	// baseBranch is the branch the tasks here start from, one commit past main before any task.
	baseBranch = "recover"
	// featureFile is the base branch's own work.
	featureFile = "notes/feature.txt"
	featureText = "the base branch's feature\n"
	// basesLine is the base branch's edit of src/main.go, which mainsLine conflicts with.
	basesLine = "package main\n\n// the base branch's line\n"
	// conflictMarker opens every conflict git writes.
	conflictMarker = "<<<<<<<"
)

// baseBranchPush commits files on the remote's main from the laptop clone and pushes that commit as baseBranch, not
// main, returning it; the laptop goes back to its main.
func baseBranchPush(t *testing.T, repo contract.ConfigReposElem, files map[string]string) string {
	t.Helper()
	laptop := laptopClone(t, repo)
	git(t, laptop, "fetch", "-q", "origin")
	git(t, laptop, "switch", "-q", "-C", baseBranch, "origin/main")
	commitFiles(t, laptop, files, "the base branch's work")
	git(t, laptop, "push", "-q", "origin", "HEAD:refs/heads/"+baseBranch)
	head := git(t, laptop, "rev-parse", "HEAD")
	git(t, laptop, "switch", "-q", "main")
	return head
}

// onBase is the base_branch a task here names.
func onBase() *contract.Key {
	b := contract.Key(baseBranch)
	return &b
}

// wantNoConflictMarkers requires no commit reachable from a ref of the repository at dir, start refs aside (a returned
// run's start holds its markers by design), to hold a file with a conflict marker.
func wantNoConflictMarkers(t *testing.T, dir string) {
	t.Helper()
	for commit := range strings.FieldsSeq(git(t, dir, "rev-list", "--exclude=refs/faro/start/*", "--all")) {
		if gitSucceeds(t, dir, "grep", "-q", "-F", "-e", conflictMarker, commit) {
			t.Errorf("commit %s in %s holds a conflict marker: %s", commit, dir,
				git(t, dir, "grep", "-l", "-F", "-e", conflictMarker, commit))
		}
	}
}

// AC-1. The task starts on a base branch holding a feature file and adds its note; main takes an unrelated commit
// before the landing. That merged tree goes through the merged check, and the landing is one commit on that main
// carrying both the base branch's feature and the task's note.
func TestATaskOnABaseBranchLandsTheBaseBranchsWorkWithItsOwn(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live := string(*repo.LivePath)
		baseHead := baseBranchPush(t, repo, map[string]string{featureFile: featureText})
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Finish the feature", base: onBase(), steps: []agentStep{{stage: "implement", edit: addNote}}}},
			beforeIntegrate: mainAppendsBeforeTheFirstIntegrate(t, repo,
				map[string]string{"laptop.txt": "pushed from the laptop\n"}, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "merged_check", "integrate")
		if impl := runs[0]; impl.Output == nil || string(impl.Output.Base) != baseHead {
			t.Fatalf("implement output %+v, want one based on the base branch's head %s", impl.Output, baseHead)
		}
		wantUnchecked(t, repo, runs[3], m1)
		commit := wantLanded(t, integrateOutcome(t, runs[5], contract.IntegrateStatusLanded), 1, runs[4].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt\n"+featureFile)
		equal(t, "the landed feature", git(t, live, "show", commit+":"+featureFile), strings.TrimSpace(featureText))
		equal(t, "the landed note", git(t, live, "show", commit+":notes/change.txt"), "the agent's work")
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		wantOnlyFastForwards(t, repo)
	})
}

// AC-1. The base branch adds an OpenSpec change and the task adds its note: the check archives the base branch's
// change as it would the task's own (task 48775), so the checked and landed tree holds the archived spec and no change
// folder.
func TestATaskOnABaseBranchArchivesTheBaseBranchsOpenSpecChange(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		live := string(*repo.LivePath)
		baseBranchPush(t, repo, map[string]string{
			"openspec/changes/demo-change/proposal.md":           "## Why\n\nWidgets change.\n",
			"openspec/changes/demo-change/specs/widgets/spec.md": "# widgets\n\nNew.\n",
		})
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Finish widgets", base: onBase(), steps: []agentStep{{stage: "implement", edit: addNote}}}}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate")
		commit := wantLanded(t, integrateOutcome(t, runs[3], contract.IntegrateStatusLanded), 1, runs[1].ID)
		if archives := commandsIn(t, f, runs[1].ID, "openspec"); archives != 1 {
			t.Fatalf("the check ran openspec %d times, want the base branch's change archived once", archives)
		}
		equal(t, "landed parents", parentsOf(t, live, commit), m0)
		files := strings.Fields(git(t, live, "ls-tree", "-r", "--name-only", commit))
		want := []string{"docs/guide.md", "faro-contract.toml", "notes/change.txt", "openspec/specs/widgets/spec.md", "src/main.go"}
		if !slices.Equal(files, want) {
			t.Fatalf("landed tree %q, want %q: the base branch's change archived with the task's note", files, want)
		}
		equal(t, "the archived spec", git(t, live, "show", commit+":openspec/specs/widgets/spec.md"), "# widgets\n\nNew.")
	})
}

// AC-2, AC-3. The base branch edits the program's line and adds a feature; main edits the same line before the
// landing; the task adds its note. Git stops the landing's merge on the program: integrate ends conflict naming that
// path alone, with no commit and no check, its out ref at main's head, the remote's and live main unmoved. The run the
// conflict returns to starts on that main with the feature and the note applied and one conflict holding main's line
// and the base branch's; its resolution lands as one commit carrying all three. No commit of the remote, the live_path
// or Faro's clone (the returned run's start aside) ever holds a conflict marker.
func TestABaseBranchEditThatConflictsWithMainIsNeverCommitted(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0, live, clone := liveMain(t, repo), string(*repo.LivePath), string(repo.Path)
		baseBranchPush(t, repo, map[string]string{"src/main.go": basesLine, featureFile: featureText})
		const resolved = "package main\n\n// main's line\n// the base branch's line\n"
		var m1, program, feature, note string
		var afterConflict []string
		resolve := func(t *testing.T, ws string) {
			program = string(read(t, filepath.Join(ws, "src", "main.go")))
			feature = string(read(t, filepath.Join(ws, filepath.FromSlash(featureFile))))
			note = string(read(t, filepath.Join(ws, "notes", "change.txt")))
			writeTree(t, ws, map[string]string{"src/main.go": resolved})
		}
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Finish the feature", base: onBase(), steps: []agentStep{
				{stage: "implement", edit: addNote},
				{stage: "implement", edit: resolve},
			}}},
			beforeIntegrate: mainMovesBeforeTheFirstIntegrate(t, repo, &m1),
			afterRun: func(t *testing.T, job contract.Job) {
				if job.Kind == contract.StageKindIntegrate && afterConflict == nil {
					afterConflict = []string{mainHead(t, repo), liveMain(t, repo), refIn(t, repo.Path, outRefOf(job.StageRunID))}
				}
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		if !slices.Equal(conflict.Paths, []contract.RelPath{"src/main.go"}) || conflict.Commit != nil || conflict.CheckedBy != nil {
			t.Fatalf("conflict %+v, want the path src/main.go alone, no commit and no check", conflict)
		}
		if create, execs := checkContainer(t, f, runs[3].ID); create != nil || len(execs) != 0 {
			t.Errorf("the conflicting landing created container %q with %d commands, want none", create, len(execs))
		}
		if !slices.Equal(afterConflict, []string{m1, m0, m1}) {
			t.Fatalf("after the conflict the remote's main, live main and the run's out ref were %q, want %q",
				afterConflict, []string{m1, m0, m1})
		}

		if conflict, ok := conflictMarkers(program); !ok || !strings.Contains(conflict, "// main's line") ||
			!strings.Contains(conflict, "// the base branch's line") {
			t.Fatalf("the returned run's program %q, want one conflict holding main's line and the base branch's", program)
		}
		equal(t, "the base branch's feature in the start", feature, featureText)
		equal(t, "the task's note in the start", note, "the agent's work\n")

		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1, runs[5].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit),
			"notes/change.txt\n"+featureFile+"\nsrc/main.go")
		equal(t, "the landed program", git(t, live, "show", commit+":src/main.go"), strings.TrimSpace(resolved))
		equal(t, "the remote's main", mainHead(t, repo), commit)
		wantNoConflictMarkers(t, repo.Remote)
		wantNoConflictMarkers(t, live)
		wantNoConflictMarkers(t, clone)
		wantOnlyFastForwards(t, repo)
	})
}

// baseBranchCheckFixture is checkFixture's repo with baseBranch one commit past main holding base, and the run fixture.
func baseBranchCheckFixture(t *testing.T, base map[string]string) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	gitPath := lookGit(t)
	repo := checkRepo(t, "")
	git(t, repo.Remote, "switch", "-q", "-c", baseBranch)
	commitFiles(t, repo.Remote, base, "the base branch's work")
	git(t, repo.Remote, "switch", "-q", "main")
	f := preparedRun(t)
	withGit(t, f, gitPath)
	return f, repo
}

// AC-1. A rebasing check (rebase_retry) of a task on a base branch holding a feature file checks one commit on main's
// new head carrying the base branch's feature, the task's note and main's fix.
func TestARebasingCheckOfABaseBranchTaskCarriesTheBaseBranchsWork(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := baseBranchCheckFixture(t, map[string]string{featureFile: featureText})
		var fixed string
		out := runRebaseFlow(t, f, rebaseFlow{repo: repo, base: onBase(), edit: addNote, exits: []string{"3"},
			answers: []contract.Key{"rebase_retry"},
			before: func(t *testing.T, _ int) {
				commitFiles(t, repo.Remote, map[string]string{mainFix: "fixed on main\n"}, "the fix lands on main")
				fixed = mainHead(t, repo)
			}})
		runs := wantStages(t, out.detail, "implement", "check", "check")
		rebased := runs[2]
		commit := checkVerdict(t, rebased, contract.CheckStatusPassed).Commit
		clone := string(repo.Path)
		equal(t, "the rebased commit's parents", parentsOf(t, clone, string(commit)), fixed)
		for name, want := range map[string]string{mainFix: "fixed on main\n", featureFile: featureText,
			"notes/change.txt": "the agent's work\n"} {
			equal(t, "the rebased tree's "+name, out.found[rebased.ID][name], want)
		}
		equal(t, "the rebased commit's diff from main", git(t, clone, "diff", "--name-only", fixed, string(commit)),
			"notes/change.txt\n"+featureFile)
	})
}

// AC-2, AC-3. A rebasing check of a task whose base branch edits the line main then edits: git stops the merge, the
// check ends rebase_conflict before any container with no result, output or out ref, and no commit of Faro's clone
// holds a conflict marker.
func TestARebasingCheckOfABaseBranchEditThatConflictsWithMainCommitsNothing(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := baseBranchCheckFixture(t, map[string]string{"src/main.go": basesLine})
		out := runRebaseFlow(t, f, rebaseFlow{repo: repo, base: onBase(), edit: addNote, exits: []string{"3"},
			answers: []contract.Key{"rebase_retry"},
			before: func(t *testing.T, _ int) {
				commitFiles(t, repo.Remote, map[string]string{"src/main.go": mainsLine}, "main edits the program")
			}})
		runs := wantStages(t, out.detail, "implement", "check", "check")
		rebased := runs[2]
		if rebased.State != contract.StageRunStateFailed || rebased.FailureClass == nil ||
			*rebased.FailureClass != contract.FailureClassRebaseConflict {
			t.Fatalf("rebased check %s(%s), want failed(rebase_conflict)", rebased.State, optional(rebased.FailureClass))
		}
		if rebased.Result != nil || rebased.Output != nil {
			t.Errorf("a check that never ran stored result %v and output %v", rebased.Result, rebased.Output)
		}
		if create, execs := checkContainer(t, f, rebased.ID); create != nil || len(execs) != 0 {
			t.Errorf("the conflicting check created container %q with %d commands, want none", create, len(execs))
		}
		equal(t, "the conflicting check's out ref", refIn(t, repo.Path, outRefOf(rebased.ID)), "")
		wantNoConflictMarkers(t, string(repo.Path))
	})
}
