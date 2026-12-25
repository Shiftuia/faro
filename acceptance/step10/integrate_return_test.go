package step10_test

// Two follow-ups of the integrate stage (task 2388), through the same writer, dispatcher and container worker as
// integrate_test.go: a retry of an integrate run that died after its push but before its result finishes on the landing
// main already holds instead of landing the change a second time, and the main commit a conflict names stays under a
// ref of Faro's clone while the implement run that takes that conflict as its input runs.
//
// `integrate_return_test.go` (task 2388) adds `landingFlow.beforeRun` and `afterRun`, which see every job just before
// and after `worker.Exec`. A crash after the push is the first integrate run's `result.json` and `exit.json` removed
// and the task's branch put back at the checked commit in the `live_path`: that run ends `lost` and its one retry must
// end `landed` on the pushed commit, with main one commit past the task's base, the archived tree, no `openspec` exec
// in the retry's container and no branch left. A conflict on a main commit made only in the owner's clone must leave a
// ref of Faro's clone containing that commit (`for-each-ref --contains`) at the start and the end of the implement run
// whose input is the conflict, and its workspace must read the commit.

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
// commit reusing the same check, with no container: no second commit on main, the landed tree as the first run left it, the task's
// branch deleted and the task landed.
func TestARetryAfterALandedPushFinishesOnTheLandedCommit(t *testing.T) {
	t.Parallel()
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
				pushed = mainHead(t, repo)
				if pushed == m0 {
					t.Fatalf("the first integrate run left the remote's main at %s: it pushed nothing to crash after", m0)
				}
				if len(job.Spec.Integrate.Members) == 0 || job.Spec.Integrate.Members[0].TaskBranch == nil {
					t.Fatal("the integrate job names no task branch")
				}
				branch := job.Spec.Integrate.Members[0].TaskBranch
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
		if retry.CheckedBy == nil || *retry.CheckedBy != runs[1].ID {
			t.Fatalf("the retry's checked_by %v, want the check run %s whose tree the crashed run pushed", retry.CheckedBy, runs[1].ID)
		}
		wantNoIntegrateContainer(t, f, d)
		equal(t, "the remote's main", mainHead(t, repo), pushed)
		equal(t, "live main", liveMain(t, repo), pushed)
		equal(t, "commits on main since the task's base", git(t, repo.Remote, "rev-list", "--count", m0+"..refs/heads/main"), "1")
		files := strings.Fields(git(t, live, "ls-tree", "-r", "--name-only", "refs/heads/main"))
		want := []string{"docs/guide.md", "faro-contract.toml", "notes/change.txt", "openspec/specs/widgets/spec.md", "src/main.go"}
		if !slices.Equal(files, want) {
			t.Fatalf("main's tree %q, want %q: the change archived once, no change or archive folder", files, want)
		}
		equal(t, "the archived spec", git(t, live, "show", "refs/heads/main:openspec/specs/widgets/spec.md"), "# widgets\n\nNew.")
		if archives := commandsIn(t, f, runs[1].ID, "openspec"); archives != 1 {
			t.Errorf("the check ran openspec %d times, want once: the check archives, integrate never does", archives)
		}
		if o := d.Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// After implement's base was fixed, the remote's main took a commit editing the line the task edits, pushed from
// another machine and in no clone Faro prepares from: the conflict names that commit, and while the implement run that
// takes the conflict as its input runs, from its start to its end, a ref of Faro's clone still holds it and the run's
// workspace reads it, though the integrate run that fetched it has ended. The rebased change then lands on it.
func TestAConflictKeepsMainsCommitReadableWhileTheReturnedImplementRuns(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live, clone := string(*repo.LivePath), string(repo.Path)
		var m1 string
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
			beforeIntegrate: mainMovesBeforeTheFirstIntegrate(t, repo, &m1),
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
		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1, runs[5].ID)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
	})
}

// An integrate run pushes its landing to the remote and dies before the live_path's main follows it: the owner's
// checkout is still at the task's base. Its retry finds the remote's main already holding that landing, lands nothing
// new and moves the live_path's main fast-forward to the pushed commit, the owner's checkout following clean, and the
// task ends landed.
func TestARetryAfterTheRemotePushMovesTheLiveCheckoutToTheLanding(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		live := string(*repo.LivePath)
		var pushed string
		crashed := false
		out := runLandingFlow(t, f, landingFlow{repo: repo,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{{stage: "implement", edit: addNote}}}},
			afterRun: func(t *testing.T, job contract.Job) {
				if job.Kind != contract.StageKindIntegrate || crashed {
					return
				}
				crashed = true
				pushed = mainHead(t, repo)
				if pushed == m0 {
					t.Fatalf("the first integrate run left the remote's main at %s: it pushed nothing to crash after", m0)
				}
				if len(job.Spec.Integrate.Members) == 0 || job.Spec.Integrate.Members[0].TaskBranch == nil {
					t.Fatal("the integrate job names no task branch")
				}
				branch := job.Spec.Integrate.Members[0].TaskBranch
				// The crash: the payload vanished after its push to the remote, before the live_path's main moved, so
				// neither its result nor its exit record exists and the delivered branch is still there.
				for _, name := range []string{"result.json", "exit.json"} {
					must(t, os.Remove(filepath.Join(string(job.Paths.RunDir), name)))
				}
				git(t, live, "reset", "-q", "--hard", m0)
				git(t, live, "update-ref", "refs/heads/"+*branch, string(job.Repos[0].Checkout.Commit))
			}})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate", "integrate")
		retry := integrateOutcome(t, runs[4], contract.IntegrateStatusLanded)
		if retry.Commit == nil || string(*retry.Commit) != pushed {
			t.Fatalf("the retry landed %v, want the commit the crashed run pushed, %s", optional(retry.Commit), pushed)
		}
		if retry.CheckedBy == nil || *retry.CheckedBy != runs[1].ID {
			t.Fatalf("the retry's checked_by %v, want the check run %s whose tree the crashed run pushed", retry.CheckedBy, runs[1].ID)
		}
		wantNoIntegrateContainer(t, f, d)
		equal(t, "the remote's main", mainHead(t, repo), pushed)
		equal(t, "commits on the remote's main since the task's base",
			git(t, repo.Remote, "rev-list", "--count", m0+"..refs/heads/main"), "1")
		equal(t, "live main", liveMain(t, repo), pushed)
		equal(t, "the owner's notes/change.txt", string(read(t, filepath.Join(live, "notes", "change.txt"))), "the agent's work\n")
		if o := d.Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		wantFastForwardsIn(t, repo.Remote)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}
