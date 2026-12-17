package step10_test

// A conflict return over a protected file both main and the task's test author changed (task 5236; live #1685, stage
// run 01a25442-c184-79b5-9256-0da6269b5e6c: main and write_tests had each changed a protected contract, the rebased
// implement kept both changes and its harvest refused it as the implementer's own edit). After the return the
// implement run rebases the task's commits, write_tests' included, onto the main commit the conflict names: a protected
// file both sides changed in different hunks then holds main's version with the test author's change merged in, which
// differs from main's and from the task's pre-return tree. That merge is what the rebase must yield, so it lands; any
// further hunk of the implementer's in that file is still refused. The fixture is integrate_test.go's.
//
// `integrate_authored_test.go` (task 5236) runs `landingFlow` (its `testAuthor` configures the test-author role as
// dev) over `authoredDeclaration`, the shipped `dev.repo` without review, on a guide of three sections pushed to main
// first: write_tests changes the guide's contracts section and adds a test, main's pushed commit changes the program's
// line and the guide's status section, and the returned implement run's tree is the task rebased onto that commit
// (main's program, both guide hunks, the test and the note). It must succeed and land as one commit on the conflict's
// main changing the guide, the note and the test; the same return with a third hunk of the implementer's own in the
// guide, v8's rules returning no protected edit, must end `failed(permission_violation)` with no output or out ref,
// the remote's and live main unmoved.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// guideLines is the protected guide every flow here starts from: three sections far enough apart that a change to one
// merges cleanly with a change to another.
var guideLines = []string{
	"# Guide", "", "## Contracts", "", "Contracts as the base has them.", "",
	"filler one", "filler two", "filler three", "filler four", "", "## Usage", "", "Usage as the base has it.", "",
	"filler five", "filler six", "filler seven", "filler eight", "", "## Status", "", "Status as the base has it.",
}

// guideWith is the guide with each line keyed by its index replaced.
func guideWith(edits map[int]string) string {
	lines := slices.Clone(guideLines)
	for i, line := range edits {
		lines[i] = line
	}
	return strings.Join(lines, "\n") + "\n"
}

// The hunks: the test author's in the contracts section, main's in the status section, the implementer's own in the
// usage section.
const (
	authorsLine      = "Contracts as the test author changed them."
	mainsStatusLine  = "Status as main changed it."
	implementersLine = "Usage as the implementer changed it."
	contractsAt      = 4
	usageAt          = 13
	statusAt         = 22
	authoredTest     = "tests/guide_test.go"
)

// authoredDeclaration is dev.repo v8 as released without its review stage, active and named devProbe: write_tests,
// implement (its protect_outputs_of write_tests as shipped), check, deliver, integrate and merged_check, a passed check
// delivering.
func authoredDeclaration(t *testing.T) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.Released(t, "dev.repo", 8), &d))
	d["name"], d["status"] = devProbe, "active"
	delete(d, "gaps")
	var stages []any
	for _, s := range d["stages"].([]any) {
		m := s.(map[string]any)
		if m["id"] == "review" {
			continue
		}
		if m["id"] == "implement" {
			m["input_from"] = []any{"write_tests", "check", "implement", "integrate", "merged_check"}
		}
		stages = append(stages, m)
	}
	if len(stages) != 6 {
		t.Fatalf("the shipped dev.repo has %d stages besides review, want 6", len(stages))
	}
	var edges []any
	for _, e := range d["edges"].([]any) {
		m := e.(map[string]any)
		if m["from"] == "review" {
			continue
		}
		if m["from"] == "check" && m["on"] == "passed" {
			m["to"] = map[string]any{"stage": "deliver", "gate": nil, "end": nil}
		}
		edges = append(edges, m)
	}
	d["stages"], d["edges"] = stages, edges
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// authoredFixture is landingFixture whose main, pushed to the remote and pulled into the live_path before any task,
// holds the multi-section guide under the contract's protected path.
func authoredFixture(t *testing.T) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	return authoredFixtureOf(t, integrating())
}

// authoredFixtureOf is authoredFixture over the [dev] table dev.
func authoredFixtureOf(t *testing.T, dev string) (runFixture, contract.ConfigReposElem) {
	t.Helper()
	f, repo := landingFixture(t, dev)
	laptopPush(t, repo, map[string]string{"docs/guide.md": guideWith(nil)}, "the guide in sections")
	git(t, string(*repo.LivePath), "pull", "-q", "--ff-only", "origin", "main")
	return f, repo
}

// authoredSteps are the task's agent runs: write_tests adds a test and changes the guide's contracts section; the
// first implement edits the program's line and writes the note; the returned implement's tree is the task's commits
// rebased onto main's (main's program, the guide holding both the author's and main's hunks, the test and the note
// kept) and extra, the implementer's own further edits.
func authoredSteps(extra map[string]string) []agentStep {
	rebased := map[string]string{
		"src/main.go":      mainsLine,
		"docs/guide.md":    guideWith(map[int]string{contractsAt: authorsLine, statusAt: mainsStatusLine}),
		authoredTest:       "package tests\n",
		"notes/change.txt": "the agent's work\n",
	}
	for name, content := range extra {
		rebased[name] = content
	}
	implemented := map[string]any{"test_wrong": nil, "rerun": nil}
	return []agentStep{
		{stage: "write_tests", edit: editFiles(map[string]string{
			authoredTest: "package tests\n", "docs/guide.md": guideWith(map[int]string{contractsAt: authorsLine}),
		}), result: map[string]any{"test_right": nil, "no_tests": nil}},
		{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"}),
			result: implemented},
		{stage: "implement", edit: editFiles(rebased), result: implemented},
	}
}

// mainMovesWithAStatusHunk pushes, before the first integrate, main's commit editing the program's line the task edits
// and the guide's status section, the test author's section left alone.
func mainMovesWithAStatusHunk(t *testing.T, repo contract.ConfigReposElem, m1 *string) func(*testing.T, fakePodman, int, contract.Job) {
	t.Helper()
	return func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
		if n == 0 {
			*m1 = laptopPush(t, repo, map[string]string{
				"src/main.go": mainsLine, "docs/guide.md": guideWith(map[int]string{statusAt: mainsStatusLine}),
			}, "main edits the program and the guide's status")
		}
	}
}

// Main and the test author changed the protected guide in different hunks. The conflict on the program returns the
// task to implement, which rebases onto the main commit the conflict names: its guide is main's with the test author's
// hunk merged in, so its harvest records the change instead of refusing it, and the task lands on that main as one
// commit adding the test author's hunk, the test and the note, main's hunk kept.
func TestAReturnedRebaseOverMainsAndTheTestAuthorsProtectedEditsLands(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := authoredFixture(t)
		live := string(*repo.LivePath)
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: authoredDeclaration(t), testAuthor: true,
			tasks:           []landingTask{{title: "Edit the program", steps: authoredSteps(nil)}},
			beforeIntegrate: mainMovesWithAStatusHunk(t, repo, &m1)})
		runs, stages := runsOf(out.details[0])
		want := []contract.Key{"write_tests", "implement", "check", "deliver", "integrate",
			"implement", "check", "deliver", "integrate"}
		if !slices.Equal(stages, want) {
			t.Fatalf("runs at %v (%q), want %v: the rebased implement run must not be refused for the guide main and "+
				"the test author both changed", stages, ended(runs), want)
		}
		conflict := integrateOutcome(t, runs[4], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		wantReturnedInput(t, out, runs[5], runs[4])
		rebased := runs[5]
		if rebased.State != contract.StageRunStateSucceeded || rebased.Output == nil {
			t.Fatalf("the returned implement run ended %s(%s) with output %v, want succeeded with an output",
				rebased.State, optional(rebased.FailureClass), rebased.Output)
		}
		merged := guideWith(map[int]string{contractsAt: authorsLine, statusAt: mainsStatusLine})
		equal(t, "the rebased output's guide", git(t, string(repo.Path), "show", string(rebased.Output.Commit)+":docs/guide.md"),
			strings.TrimSpace(merged))

		commit := wantLanded(t, integrateOutcome(t, runs[8], contract.IntegrateStatusLanded), 1, runs[6].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit),
			"docs/guide.md\nnotes/change.txt\n"+authoredTest)
		equal(t, "landed guide", git(t, live, "show", commit+":docs/guide.md"), strings.TrimSpace(merged))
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

// The same return, but the rebased guide also carries a hunk of the implementer's own, in a section neither main nor
// the test author changed: the declaration's implement rules return no protected edit, so the harvest refuses the run as permission_violation with no output or out ref, its one retry (task 8796) refused the
// same way opens the gate, nothing is delivered or landed again, and the remote's and the live_path's main stay where
// they were.
func TestAReturnedImplementsOwnHunkInAFileMainAndTheTestAuthorChangedIsRefused(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := authoredFixture(t)
		m0 := liveMain(t, repo)
		var m1 string
		own := map[string]string{"docs/guide.md": guideWith(map[int]string{
			contractsAt: authorsLine, usageAt: implementersLine, statusAt: mainsStatusLine,
		})}
		steps := authoredSteps(own)
		steps = append(steps, steps[len(steps)-1])
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: authoredDeclaration(t), testAuthor: true,
			tasks:           []landingTask{{title: "Edit the program", steps: steps}},
			beforeIntegrate: mainMovesWithAStatusHunk(t, repo, &m1)})
		runs := wantStages(t, out.details[0], "write_tests", "implement", "check", "deliver", "integrate", "implement",
			"implement")
		integrateOutcome(t, runs[4], contract.IntegrateStatusConflict)
		wantReturnedInput(t, out, runs[5], runs[4])
		refused := runs[5]
		if refused.State != contract.StageRunStateFailed ||
			optional(refused.FailureClass) != string(contract.FailureClassPermissionViolation) || refused.Output != nil {
			t.Fatalf("the returned implement run ended %s(%s) with output %v, want failed(permission_violation) and none",
				refused.State, optional(refused.FailureClass), refused.Output)
		}
		equal(t, "the refused run's out ref", refIn(t, repo.Path, outRefOf(refused.ID)), "")
		wantRetried(t, out.jobs, out.details[0], repo, runs[5], runs[6], contract.FailureClassPermissionViolation,
			"docs/guide.md", "protected")
		if o := out.details[0].Task.Outcome; o != nil && o.Code == "landed" {
			t.Fatalf("outcome %+v, want the task not landed", o)
		}
		equal(t, "the remote's main", mainHead(t, repo), m1)
		equal(t, "live main", liveMain(t, repo), m0)
		wantOnlyFastForwards(t, repo)
	})
}
