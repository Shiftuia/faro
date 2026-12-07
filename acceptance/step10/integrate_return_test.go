package step10_test

// Two follow-ups of the integrate stage (task 2388), through the same writer, dispatcher and container worker as
// integrate_test.go: a retry of an integrate run that died after its push but before its result finishes on the landing
// main already holds instead of landing the change a second time, and the main commit a conflict names stays under a
// ref of Faro's clone while the implement run that takes that conflict as its input runs.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// An integrate run lands a task that adds an OpenSpec change, then dies after its push, before it wrote its result and
// before it deleted the task's branch. Its retry finds main already holding that landing and ends landed on the pushed
// commit: no second commit on main, no second `openspec archive`, the landed tree as the first run left it, the task's
// branch deleted and the task landed.
func TestARetryAfterALandedPushFinishesOnTheLandedCommit(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		live := string(*repo.LivePath)
		change := map[string]string{
			"notes/change.txt":                                   "the agent's work\n",
			"openspec/changes/demo-change/proposal.md":           "## Why\n\nWidgets change.\n",
			"openspec/changes/demo-change/specs/widgets/spec.md": "# widgets\n\nNew.\n",
		}
		var pushed string
		crashed := false
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Change widgets", steps: []agentStep{{stage: "implement", edit: editFiles(change)}}}},
			afterRun: func(t *testing.T, job contract.Job) {
				if job.Kind != contract.StageKindIntegrate || crashed {
					return
				}
				crashed = true
				pushed = liveMain(t, repo)
				if pushed == m0 {
					t.Fatalf("the first integrate run left main at %s: it pushed nothing to crash after", m0)
				}
				branch := job.Spec.Integrate.TaskBranch
				if branch == nil {
					t.Fatal("the integrate job names no task branch")
				}
				// The crash: the payload vanished after the push, so neither its result nor its exit record exists and
				// the delivered branch is still there.
				for _, name := range []string{"result.json", "exit.json"} {
					must(t, os.Remove(filepath.Join(string(job.Paths.RunDir), name)))
				}
				git(t, live, "update-ref", "refs/heads/"+*branch, string(job.Repos[0].Checkout.Commit))
			}})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate", "integrate")
		if runs[3].State != contract.StageRunStateFailed || optional(runs[3].FailureClass) != string(contract.FailureClassLost) {
			t.Fatalf("the crashed integrate run ended %s(%s), want failed(lost)", runs[3].State, optional(runs[3].FailureClass))
		}
		retry := integrateOutcome(t, runs[4], contract.IntegrateStatusLanded)
		if retry.Commit == nil || string(*retry.Commit) != pushed {
			t.Fatalf("the retry landed %v, want the commit the crashed run pushed, %s", optional(retry.Commit), pushed)
		}
		equal(t, "live main", liveMain(t, repo), pushed)
		equal(t, "commits on main since the task's base", git(t, live, "rev-list", "--count", m0+"..refs/heads/main"), "1")
		files := strings.Fields(git(t, live, "ls-tree", "-r", "--name-only", "refs/heads/main"))
		want := []string{"docs/guide.md", "faro-contract.toml", "notes/change.txt", "openspec/specs/widgets/spec.md", "src/main.go"}
		if !slices.Equal(files, want) {
			t.Fatalf("main's tree %q, want %q: the change archived once, no change or archive folder", files, want)
		}
		equal(t, "the archived spec", git(t, live, "show", "refs/heads/main:openspec/specs/widgets/spec.md"), "# widgets\n\nNew.")
		if archives := commandsIn(t, f, runs[4].ID, "openspec"); archives != 0 {
			t.Errorf("the retry ran openspec %d times, want none: the change was already archived on main", archives)
		}
		if o := d.Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// main took a commit editing the line the task edits, in the owner's clone only: the conflict names that commit, and
// while the implement run that takes the conflict as its input runs, from its start to its end, a ref of Faro's clone
// still holds it and the run's workspace reads it, though the integrate run that fetched it has ended. The rebased
// change then lands on it.
func TestAConflictKeepsMainsCommitReadableWhileTheReturnedImplementRuns(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live, clone := string(*repo.LivePath), string(repo.Path)
		commitFiles(t, live, map[string]string{"src/main.go": mainsLine}, "main edits the program")
		m1 := liveMain(t, repo)
		returned := func(job contract.Job) bool {
			return job.Stage == "implement" && job.Spec.Agent != nil && job.Spec.Agent.Inputs.StageResult != nil &&
				job.Spec.Agent.Inputs.StageResult.Stage == "integrate"
		}
		held := func(t *testing.T, when string) {
			t.Helper()
			if refs := git(t, clone, "for-each-ref", "--format=%(refname)", "--contains", m1); refs == "" {
				t.Errorf("%s the returned implement run, no ref of Faro's clone holds main's commit %s", when, m1)
			}
		}
		seen := 0
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Edit the program", steps: []agentStep{
				{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine, "notes/change.txt": "the agent's work\n"})},
				{stage: "implement", edit: editFiles(map[string]string{"src/main.go": mainsLine})},
			}}},
			beforeRun: func(t *testing.T, job contract.Job) {
				if !returned(job) {
					return
				}
				seen++
				held(t, "at the start of")
				if !gitSucceeds(t, string(job.Paths.Workspace), "cat-file", "-e", m1+"^{commit}") {
					t.Errorf("the returned implement run's workspace cannot read main's commit %s", m1)
				}
			},
			afterRun: func(t *testing.T, job contract.Job) {
				if returned(job) {
					seen++
					held(t, "at the end of")
				}
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "implement", "check", "deliver", "integrate")
		conflict := integrateOutcome(t, runs[3], contract.IntegrateStatusConflict)
		equal(t, "conflict main", string(conflict.Main), m1)
		wantReturnedInput(t, out, runs[4], runs[3])
		equal(t, "returned implement run hooks", seen, 2)
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
	})
}
