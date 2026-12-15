package step10_test

// Merge attributes (task 21462): every three-way merge Faro makes in its bare clone (the integrate landing, the start of
// a run a conflict returns, a rebasing check) reads the merge attributes of the tree it merges onto, as a checkout of
// that commit would, so a repo's committed .gitattributes built-in drivers apply. The fixtures commit one declaring a
// shared notes page merge=union: two tasks appending to one section of it never conflict. Without it the same edits
// conflict as before, and a conflict on any other path still conflicts.

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// notesPath is the fixture's shared notes page; notesDoc is it before any task, and withEntry adds an entry at the end
// of its Entries section, where every task appends.
const (
	notesPath = "docs/notes.md"
	notesDoc  = "# Notes\n\n## Entries\n\n- the first entry\n\n## Other\n\n- nothing yet\n"
)

func withEntry(entries ...string) string {
	doc := "# Notes\n\n## Entries\n\n- the first entry\n"
	for _, e := range entries {
		doc += "- " + e + "\n"
	}
	return doc + "\n## Other\n\n- nothing yet\n"
}

// unionAttributes is the .gitattributes the fixtures commit: the notes page merges with git's built-in union driver.
const unionAttributes = notesPath + " merge=union\n"

// unprotectedDocs is the fixture [dev] table protecting secret/ alone, so a task may edit the notes page.
func unprotectedDocs() string { return devTable("build", `["secret/"]`, "1024") }

// attributedLanding is landingFixture whose main, pushed and pulled into the live_path before any task, holds
// the notes page and, unless attributes is empty, .gitattributes holding attributes.
func attributedLanding(t *testing.T, attributes string) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	f, repo := landingFixture(t, unprotectedDocs())
	files := map[string]string{notesPath: notesDoc}
	if attributes != "" {
		files[".gitattributes"] = attributes
	}
	laptopPush(t, repo, files, "the notes page")
	git(t, string(*repo.LivePath), "pull", "-q", "--ff-only", "origin", "main")
	return f, repo
}

// mainAppendsBeforeTheFirstIntegrate is a beforeIntegrate hook: just before the first integrate run the owner pushes
// files to the remote's main from another machine; *m1 is that commit.
func mainAppendsBeforeTheFirstIntegrate(t *testing.T, repo contract.ConfigReposElem, files map[string]string,
	m1 *string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	return func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
		if n == 0 {
			*m1 = laptopPush(t, repo, files, "main adds its entry")
		}
	}
}

// With the union attribute on main, the task and main each append an entry to the Entries section of
// the notes page: the landing merges them with git's union driver, main's entry first, with no return to implement;
// that merged tree was never checked, so it lands after its merged check passes, as one commit on main.
func TestTwoAppendsToOneSectionLandWithAUnionAttribute(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := attributedLanding(t, unionAttributes)
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Record the task", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{notesPath: withEntry("the task's entry")})},
		}}},
			beforeIntegrate: mainAppendsBeforeTheFirstIntegrate(t, repo,
				map[string]string{notesPath: withEntry("main's entry")}, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "merged_check", "integrate")
		merged := wantUnchecked(t, repo, runs[3], m1)
		commit := wantLanded(t, integrateOutcome(t, runs[5], contract.IntegrateStatusLanded), 1, runs[4].ID)
		equal(t, "the landed tree, the merged check's", treeOf(t, live, commit), treeOf(t, string(repo.Path), merged))
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), notesPath)
		equal(t, "the landed notes page", git(t, live, "show", commit+":"+notesPath),
			strings.TrimSpace(withEntry("main's entry", "the task's entry")))
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantOwnersCheckoutFollows(t, repo)
	})
}

// The same two appends on a main with no .gitattributes conflict as before: the landing names the notes page and
// returns to implement, whose resolution lands.
func TestTwoAppendsToOneSectionConflictWithoutTheAttribute(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := attributedLanding(t, "")
		var m1 string
		both := withEntry("main's entry", "the task's entry")
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Record the task", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{notesPath: withEntry("the task's entry")})},
			{stage: "implement", edit: editFiles(map[string]string{notesPath: both})},
		}}},
			beforeIntegrate: mainAppendsBeforeTheFirstIntegrate(t, repo,
				map[string]string{notesPath: withEntry("main's entry")}, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		equal(t, "conflicted paths", relPaths(conflict.Paths), notesPath)
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1, runs[5].ID)
		equal(t, "the landed notes page", git(t, string(*repo.LivePath), "show", commit+":"+notesPath), strings.TrimSpace(both))
	})
}

// With the union attribute on main, the task and main each append to the notes page and each edit the program's
// line: the landing conflicts on the program alone. The implement run the conflict returns to starts on that main
// with the notes page union-merged, no marker in it, and the program holding the conflict; its resolution lands.
func TestAConflictElsewhereStillConflictsAndTheReturnStartsWithTheNotesMerged(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := attributedLanding(t, unionAttributes)
		live := string(*repo.LivePath)
		var m1, notes, program string
		resolve := func(t *testing.T, ws string) {
			notes = string(read(t, filepath.Join(ws, filepath.FromSlash(notesPath))))
			program = string(read(t, filepath.Join(ws, "src", "main.go")))
			writeTree(t, ws, map[string]string{"src/main.go": mainsLine})
		}
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit and record", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{notesPath: withEntry("the task's entry"), "src/main.go": tasksLine})},
			{stage: "implement", edit: resolve},
		}}},
			beforeIntegrate: mainAppendsBeforeTheFirstIntegrate(t, repo,
				map[string]string{notesPath: withEntry("main's entry"), "src/main.go": mainsLine}, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		equal(t, "conflicted paths", relPaths(conflict.Paths), "src/main.go")
		equal(t, "the returned run's notes page", notes, withEntry("main's entry", "the task's entry"))
		if _, ok := conflictMarkers(program); !ok {
			t.Fatalf("the returned run's program %q, want one conflict", program)
		}
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1, runs[5].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), notesPath)
		equal(t, "the landed notes page", git(t, live, "show", commit+":"+notesPath),
			strings.TrimSpace(withEntry("main's entry", "the task's entry")))
	})
}

// A rebasing check (rebase_retry) of a change appending to the notes page, on a main that appended to the same
// section and committed the union attribute, checks one commit on main's new head holding both entries instead of
// ending rebase_conflict. The attributes reach only main's new head, not the fixture clone's work tree: the merge reads
// them from the tree it merges onto, as in Faro's bare clones.
func TestARebasingCheckMergesTwoAppendsWithAUnionAttribute(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devRepo(t, map[string]string{
			"faro-contract.toml": devContract(unprotectedDocs()),
			notesPath:            notesDoc,
			"src/main.go":        "package main\n",
		}, nil)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		attributes := unionAttributes
		var moved string
		out := runRebaseFlow(t, f, rebaseFlow{repo: repo, exits: []string{"3"}, answers: []contract.Key{"rebase_retry"},
			edit: editFiles(map[string]string{notesPath: withEntry("the task's entry")}),
			before: func(t *testing.T, _ int) {
				commitFiles(t, repo.Remote, map[string]string{".gitattributes": attributes,
					notesPath: withEntry("main's entry")}, "main adds its entry")
				moved = mainHead(t, repo)
			}})
		runs := wantStages(t, out.detail, "implement", "check", "check")
		rebased := runs[2]
		commit := checkVerdict(t, rebased, contract.CheckStatusPassed).Commit
		equal(t, "the rebased commit and its parents", git(t, string(repo.Path), "rev-list", "--parents", "-n", "1", string(commit)),
			string(commit)+" "+moved)
		equal(t, "the rebased notes page", out.found[rebased.ID][notesPath], withEntry("main's entry", "the task's entry"))
	})
}

// relPaths is paths joined by spaces.
func relPaths(paths []contract.RelPath) string {
	s := make([]string, len(paths))
	for i, p := range paths {
		s[i] = string(p)
	}
	return strings.Join(s, " ")
}
