package step10_test

// A check's wall budget is the repo's, not the task's (task 7548): what a check costs is the repo contract's
// [dev.check] timeout_s, so a check run (the merged check too, a run of a check stage) gets a wall budget above that
// timeout whatever the task's tier, while the tier keeps bounding the agent's turns. Live: an S task in a repo whose
// check timeout equals the S budget failed every check protocol_error after its agent work was spent.
//
// `check_wall_test.go` (task 7548) runs one flow, through `landingFlow`, which records every submitted unit in
// `landingOutcome.units`: an S task in a repo checking for 3600 s lands, the check and integrate jobs publish that
// timeout and their `timeouts.wall_s` and units' `RuntimeMax` exceed it while the implement job keeps the tier's
// budget. The budget in every tier and under every tier budget is `core/task`'s
// `TestACheckRunsWallBudgetOutlastsAnyRepoCheckTimeoutInEveryTier`, the published timeout at the largest a contract
// may declare `worker/prepare`'s `TestTheLargestCheckTimeoutIsPublishedAndOnePastItIsRefused`. The harness builds the
// writer and the worker as before with no new port, so the timeout reaches core through what they already wire, or the
// check's budget is tier-independent. A `timeout_s` not below the tier's budget no longer ends a check
// `protocol_error`, so `TestCheckThatCannotStartIsAFailureNotAVerdict` lost that case. Since task 48775 the check
// archives the task's OpenSpec changes first (`openspec archive <id> -y`, each its own exec) and records the archived
// tree as one commit on implement's output, its result's commit and the run's output; integrate runs no container
// (`wantNoIntegrateContainer`), lands only a tree a check passed (`wantLanded` takes the reused check run,
// `checked_by`) and otherwise ends `unchecked` (`wantUnchecked`), after which `landingFlow` scripts each
// `merged_check` run (`mergedExits`, `beforeMergedCheck`); the landing declaration and v8/v12 fixtures carry
// `merged_check`. A main that moves before integrate now lands after a merged check, and a red merged check returns
// implement to the merged commit.

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// wantCheckWallCovers requires a check-running job to outlast the repo's check timeout and the unit the worker
// submitted for it to outlast the job's own wall budget: a unit capped below the budget would end a check the budget
// allows, whatever the repo's timeout.
func wantCheckWallCovers(t *testing.T, what string, job contract.Job, unit worker.UnitSpec, timeoutS int) {
	t.Helper()
	if job.Timeouts.WallS <= timeoutS {
		t.Errorf("%s job wall budget %d s, want above the repo's check timeout %d s", what, job.Timeouts.WallS, timeoutS)
	}
	if unit.RuntimeMax < time.Duration(job.Timeouts.WallS)*time.Second {
		t.Errorf("%s unit runtime max %s, want at least the job's wall budget %d s", what, unit.RuntimeMax, job.Timeouts.WallS)
	}
}

// Task 4355 on video-studio: an S task whose repo checks for the S budget's 3600 s checks, delivers and lands. The check
// publishes the repo's timeout and gets a job wall budget and a unit runtime above it, the implement run keeping the
// tier's; integrate runs no check (task 48775), so its job carries no check part. core/task pins the budget in every tier and
// for every tier budget, worker/prepare the published timeout at the largest a contract may declare.
func TestAnSTaskLandsThroughARepoCheckAsLongAsTheSBudget(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating()+"timeout_s = 3600\n")
		out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{
			{title: "Add note A", steps: []agentStep{note("notes/a.txt", "Adds note A.")}},
		}})
		d := out.details[0]
		equal(t, "tier", d.Task.Spec.Tier, contract.TierS)
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate")
		if o := d.Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		integrateOutcome(t, runs[3], contract.IntegrateStatusLanded)
		equal(t, "implement wall budget, the S tier's", out.jobs[runs[0].ID].Timeouts.WallS, 3600)
		check, integrate := out.jobs[runs[1].ID], out.jobs[runs[3].ID]
		if check.Spec.Check == nil || check.Spec.Check.TimeoutS == nil || *check.Spec.Check.TimeoutS != 3600 {
			t.Fatalf("published check spec %+v, want the contract's timeout 3600", check.Spec.Check)
		}
		if integrate.Spec.Integrate == nil || integrate.Spec.Check != nil {
			t.Fatalf("published integrate spec %+v, want the integrate part alone: integrate runs no check", integrate.Spec)
		}
		wantCheckWallCovers(t, "check", check, out.units[runs[1].ID], 3600)
	})
}
