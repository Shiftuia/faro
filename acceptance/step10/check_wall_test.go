package step10_test

// A check's wall budget is the repo's, not the task's (task 7548): what a check costs is the repo contract's
// [dev.check] timeout_s, so the check run, and integrate's check of the merged tree, get a wall budget above that
// timeout whatever the task's tier, while the tier keeps bounding the agent's turns. Live: an S task in a repo whose
// check timeout equals the S budget failed every check protocol_error after its agent work was spent.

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
// and the integrate (which runs the repo's check on the merged tree) both publish the repo's timeout and get a job wall
// budget and a unit runtime above it, the implement run keeping the tier's. core/task pins the budget in every tier and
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
		if integrate.Spec.Integrate == nil || integrate.Spec.Integrate.Check.TimeoutS == nil || *integrate.Spec.Integrate.Check.TimeoutS != 3600 {
			t.Fatalf("published integrate spec %+v, want the contract's check timeout 3600", integrate.Spec.Integrate)
		}
		wantCheckWallCovers(t, "check", check, out.units[runs[1].ID], 3600)
		wantCheckWallCovers(t, "integrate", integrate, out.units[runs[3].ID], 3600)
	})
}
