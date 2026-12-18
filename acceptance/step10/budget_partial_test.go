package step10_test

// A writable run stopped by its time budget keeps its tree (task 68561), through the writer, the dispatcher, the
// container worker and its harvest on local Git, like a quota-limit end: an implement attempt that edits its checkout
// and stays silent past a one-second wall budget is stopped by the wall watchdog (budget_exhausted), its tree is kept
// as a partial commit on its own out ref and never as its output, and the failure gate opens on the run. The
// extend_budget answer's attempt continues from the partial with the extension added to its wall budget and ends done
// with one commit from the stage's original base. The secret scan still refuses keeping a tree, and an unchanged tree
// keeps nothing: both retry fresh.
//
// `budget_partial_test.go` (task 68561) runs `limitFlow` with the `endBudget` turn end: `putTurn` rewrites the run's
// `job.json` to `wall_s` 1 and holds an empty turn for 30 s. A changed tree must leave `partial_output` (base main's
// head, no start, commit one child of base holding the edit, `ref` the run's out ref) and no output, open a failure
// gate on `budget_exhausted` answered `extend_budget` with 600 s, and the next job must continue from the partial
// (`wantContinuedFromPartial`) with `timeouts.wall_s` the first job's plus 600. A tree holding `leakSource`, or no
// change, keeps no partial or ref, and the retry checks out the base.

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// wantBudgetGateOn requires the task's gates to hold one failure gate on run's budget_exhausted.
func wantBudgetGateOn(t *testing.T, detail contract.TaskDetail, run contract.UUID) {
	t.Helper()
	for _, g := range detail.Gates {
		if g.Kind == contract.GateKindFailure && g.StageRunID != nil && *g.StageRunID == run &&
			g.Context.FailureClass != nil && *g.Context.FailureClass == contract.FailureClassBudgetExhausted {
			return
		}
	}
	t.Fatalf("gates %+v, want a failure gate on run %s's budget_exhausted", detail.Gates, run)
}

// AC-1, AC-2: a budget-stopped run's changed tree is kept as a partial; extend_budget continues from it with a larger
// wall budget and lands one commit from the original base holding both attempts' work.
func TestABudgetStoppedRunsPartialIsContinuedAfterExtendBudget(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		extend := 600
		out := runLimitFlow(t, f, limitFlow{repo: repo, answer: "extend_budget", extendS: &extend,
			attempts: []limitAttempt{{edit: writeStoppedWork, end: endBudget}, {edit: addNote, end: endDone}}})

		runs := wantStages(t, out.detail, "implement", "implement")
		stopped, next := runs[0], runs[1]
		base := git(t, repo.Remote, "rev-parse", "refs/heads/main")
		if stopped.State != contract.StageRunStateFailed ||
			optional(stopped.FailureClass) != string(contract.FailureClassBudgetExhausted) {
			t.Fatalf("the first run ended %s(%s), want failed(budget_exhausted)", stopped.State, optional(stopped.FailureClass))
		}
		if stopped.Output != nil {
			t.Fatalf("the stopped run recorded output %+v, want none: a partial is never the stage's output", *stopped.Output)
		}
		p := stopped.PartialOutput
		if p == nil {
			t.Fatal("the budget-stopped run recorded no partial_output")
		}
		equal(t, "the partial's base", string(p.Base), base)
		equal(t, "the partial's ref", p.Ref, outRefOf(stopped.ID))
		equal(t, "the partial's repo", p.RepoID, repo.ID)
		if p.Start != nil {
			t.Fatalf("the partial names start %s, want none: the stopped run did not rebase", *p.Start)
		}
		commit := string(p.Commit)
		equal(t, "the partial's out ref after its run ended", refIn(t, repo.Path, p.Ref), commit)
		equal(t, "the partial's parent", git(t, string(repo.Path), "rev-parse", commit+"^"), base)
		equal(t, "the partial's paths", changedPaths(t, repo.Path, base, commit), stoppedWork)
		wantBudgetGateOn(t, out.detail, stopped.ID)

		wantContinuedFromPartial(t, out, stopped, next, base, commit, stoppedWork)
		equal(t, "the extended attempt's wall budget", out.jobs[next.ID].Timeouts.WallS,
			out.jobs[stopped.ID].Timeouts.WallS+extend)

		if next.State != contract.StageRunStateSucceeded || next.Output == nil {
			t.Fatalf("the next attempt %s(%s) with output %v, want succeeded with an output", next.State,
				optional(next.FailureClass), next.Output)
		}
		final := string(next.Output.Commit)
		equal(t, "the final output's base", string(next.Output.Base), base)
		equal(t, "the final commit's parent", git(t, string(repo.Path), "rev-parse", final+"^"), base)
		equal(t, "the final output's paths", changedPaths(t, repo.Path, base, final), "notes/change.txt\n"+stoppedWork)
		wantEndedDone(t, out.detail)
	})
}

// AC-2: keeping a budget-stopped tree is scanned like any harvest, so a tree holding a secret keeps no partial and no
// ref and its end stays budget_exhausted; an unchanged tree keeps nothing either. Both open the failure gate, and its
// retry starts fresh.
func TestABudgetStopWithASecretOrNoChangeRetriesFresh(t *testing.T) {
	t.Parallel()
	source, _ := leakSource()
	cases := []struct {
		name    string
		edit    func(t *testing.T, ws string)
		notKept []string
	}{
		{name: "secret", edit: func(t *testing.T, ws string) {
			writeTree(t, ws, map[string]string{leakFile: source, stoppedWork: "half of the agent's work\n"})
		}, notKept: []string{leakFile, stoppedWork}},
		{name: "unchanged"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				repo := devFixtureRepo(t)
				f := preparedRun(t)
				withGit(t, f, lookGit(t))
				out := runLimitFlow(t, f, limitFlow{repo: repo,
					attempts: []limitAttempt{{edit: tc.edit, end: endBudget}, {edit: addNote, end: endDone}}})
				runs := wantStages(t, out.detail, "implement", "implement")
				wantFailedWithoutPartial(t, repo, runs[0], contract.FailureClassBudgetExhausted)
				wantBudgetGateOn(t, out.detail, runs[0].ID)
				wantFreshJob(t, out, runs[1].ID, tc.notKept...)
				wantEndedDone(t, out.detail)
			})
		})
	}
}
