package step10_test

// Merge attributes (task 21462): every three-way merge Faro makes in its bare clone (the integrate landing, the start of
// a run a conflict returns, a rebasing check) reads the merge attributes of the tree it merges onto, as a checkout of
// that commit would, so a repo's committed .gitattributes built-in drivers apply. Faro's own .gitattributes, committed
// at the module root, declares the status page merge=union: two tasks appending to one section of it never conflict.
// The fixtures copy that file, so they pin both the repo's line and the merge honouring it; without it the same edits
// conflict as before, and a conflict on any other path still conflicts.

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// statusDoc is the fixture's the status page before any task; withEntry adds an entry at the end of its State section,
// where every task appends.
const statusDoc = "# Status\n\n## State\n\n- the first entry\n\n## Not verified\n\n- nothing yet\n"

func withEntry(entries ...string) string {
	doc := "# Status\n\n## State\n\n- the first entry\n"
	for _, e := range entries {
		doc += "- " + e + "\n"
	}
	return doc + "\n## Not verified\n\n- nothing yet\n"
}

// farosAttributes is the .gitattributes Faro's own repo commits.
func farosAttributes(t *testing.T) string {
	t.Helper()
	return string(shipped.Read(t, ".gitattributes"))
}

// unprotectedDocs is the fixture [dev] table protecting secret/ alone, so a task may edit the status page.
func unprotectedDocs() string { return devTable("build", `["secret/"]`, "1024") }

// attributedLanding is landingFixture whose main, pushed and pulled into the live_path before any task, holds
// the status page and, unless attributes is empty, .gitattributes holding attributes.
func attributedLanding(t *testing.T, attributes string) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	f, repo := landingFixture(t, unprotectedDocs())
	files := map[string]string{"docs/status.md": statusDoc}
	if attributes != "" {
		files[".gitattributes"] = attributes
	}
	laptopPush(t, repo, files, "the status page")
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

// With Faro's own .gitattributes on main, the task and main each append an entry to the State section of
// the status page: the landing merges them with git's union driver, main's entry first, and lands on its first fetch
// with no return to implement.
func TestTwoAppendsToOneStatusSectionLandWithFarosUnionAttribute(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := attributedLanding(t, farosAttributes(t))
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Record the task", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"docs/status.md": withEntry("the task's entry")})},
		}}},
			beforeIntegrate: mainAppendsBeforeTheFirstIntegrate(t, repo,
				map[string]string{"docs/status.md": withEntry("main's entry")}, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate")
		commit := wantLanded(t, integrateOutcome(t, runs[3], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "docs/status.md")
		equal(t, "the landed status page", git(t, live, "show", commit+":docs/status.md"),
			strings.TrimSpace(withEntry("main's entry", "the task's entry")))
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		wantOwnersCheckoutFollows(t, repo)
	})
}

// The same two appends on a main with no .gitattributes conflict as before: the landing names the status page and
// returns to implement, whose resolution lands.
func TestTwoAppendsToOneStatusSectionConflictWithoutTheAttribute(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := attributedLanding(t, "")
		var m1 string
		both := withEntry("main's entry", "the task's entry")
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Record the task", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"docs/status.md": withEntry("the task's entry")})},
			{stage: "implement", edit: editFiles(map[string]string{"docs/status.md": both})},
		}}},
			beforeIntegrate: mainAppendsBeforeTheFirstIntegrate(t, repo,
				map[string]string{"docs/status.md": withEntry("main's entry")}, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		equal(t, "conflicted paths", relPaths(conflict.Paths), "docs/status.md")
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1)
		equal(t, "the landed status page", git(t, string(*repo.LivePath), "show", commit+":docs/status.md"), strings.TrimSpace(both))
	})
}

// With Faro's .gitattributes on main, the task and main each append to the status page and each edit the program's
// line: the landing conflicts on the program alone. The implement run the conflict returns to starts on that main
// with the status page union-merged, no marker in it, and the program holding the conflict; its resolution lands.
func TestAConflictElsewhereStillConflictsAndTheReturnStartsWithTheStatusMerged(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := attributedLanding(t, farosAttributes(t))
		live := string(*repo.LivePath)
		var m1, status, program string
		resolve := func(t *testing.T, ws string) {
			status = string(read(t, filepath.Join(ws, "docs", "status.md")))
			program = string(read(t, filepath.Join(ws, "src", "main.go")))
			writeTree(t, ws, map[string]string{"src/main.go": mainsLine})
		}
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{{title: "Edit and record", steps: []agentStep{
			{stage: "implement", edit: editFiles(map[string]string{"docs/status.md": withEntry("the task's entry"), "src/main.go": tasksLine})},
			{stage: "implement", edit: resolve},
		}}},
			beforeIntegrate: mainAppendsBeforeTheFirstIntegrate(t, repo,
				map[string]string{"docs/status.md": withEntry("main's entry"), "src/main.go": mainsLine}, &m1)})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		equal(t, "conflicted paths", relPaths(conflict.Paths), "src/main.go")
		equal(t, "the returned run's status page", status, withEntry("main's entry", "the task's entry"))
		if _, ok := conflictMarkers(program); !ok {
			t.Fatalf("the returned run's program %q, want one conflict", program)
		}
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "docs/status.md")
		equal(t, "the landed status page", git(t, live, "show", commit+":docs/status.md"),
			strings.TrimSpace(withEntry("main's entry", "the task's entry")))
	})
}

// A rebasing check (rebase_retry) of a change appending to the status page, on a main that appended to the same
// section and committed Faro's .gitattributes, checks one commit on main's new head holding both entries instead of
// ending rebase_conflict. The attributes reach only main's new head, not the fixture clone's work tree: the merge reads
// them from the tree it merges onto, as in Faro's bare clones.
func TestARebasingCheckMergesTwoStatusAppendsWithFarosUnionAttribute(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devRepo(t, map[string]string{
			"faro-contract.toml": devContract(unprotectedDocs()),
			"docs/status.md":     statusDoc,
			"src/main.go":        "package main\n",
		}, nil)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		attributes := farosAttributes(t)
		var moved string
		out := runRebaseFlow(t, f, rebaseFlow{repo: repo, exits: []string{"3"}, answers: []contract.Key{"rebase_retry"},
			edit: editFiles(map[string]string{"docs/status.md": withEntry("the task's entry")}),
			before: func(t *testing.T, _ int) {
				commitFiles(t, repo.Remote, map[string]string{".gitattributes": attributes,
					"docs/status.md": withEntry("main's entry")}, "main adds its entry")
				moved = mainHead(t, repo)
			}})
		runs := wantStages(t, out.detail, "implement", "check", "check")
		rebased := runs[2]
		commit := checkVerdict(t, rebased, contract.CheckStatusPassed).Commit
		equal(t, "the rebased commit and its parents", git(t, string(repo.Path), "rev-list", "--parents", "-n", "1", string(commit)),
			string(commit)+" "+moved)
		equal(t, "the rebased status page", out.found[rebased.ID]["docs/status.md"], withEntry("main's entry", "the task's entry"))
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
