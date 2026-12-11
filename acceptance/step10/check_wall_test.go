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

// wantCheckWallCovers requires a check-running job, and when set the unit the worker submitted for it, to outlast
// the repo's check timeout.
func wantCheckWallCovers(t *testing.T, what string, job contract.Job, unit *worker.UnitSpec, timeoutS int) {
	t.Helper()
	if job.Timeouts.WallS <= timeoutS {
		t.Errorf("%s job wall budget %d s, want above the repo's check timeout %d s", what, job.Timeouts.WallS, timeoutS)
	}
	if unit != nil && unit.RuntimeMax <= time.Duration(timeoutS)*time.Second {
		t.Errorf("%s unit runtime max %s, want above the repo's check timeout %d s", what, unit.RuntimeMax, timeoutS)
	}
}

func TestAnSTasksCheckRunsForTheRepoCheckTimeoutWhateverTheTierBudget(t *testing.T) {
	t.Parallel()
	example := contract.ConfigLimitsWallBudgetS{S: 3600, M: 7200, L: 14400}
	for _, tc := range []struct {
		name, extra string
		timeoutS    int
		budgets     contract.ConfigLimitsWallBudgetS
	}{
		// Task 4355 on video-studio: timeout_s 3600 in a repo whose S tasks have 3600 s.
		{name: "check timeout equal to the S budget", extra: "timeout_s = 3600\n", timeoutS: 3600, budgets: example},
		{name: "the largest check timeout", extra: "timeout_s = 14400\n", timeoutS: 14400, budgets: example},
		{name: "the default check timeout above every tier's budget", timeoutS: 1800,
			budgets: contract.ConfigLimitsWallBudgetS{S: 600, M: 900, L: 1200}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := checkFixture(t, tc.extra)
				out := runCheckFlow(t, f, checkFlow{repo: repo, tier: contract.TierS,
					config: func(cfg *contract.Config) { cfg.Limits.WallBudgetS = tc.budgets }})
				checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
				if o := out.detail.Task.Outcome; o == nil || o.Code != "checked" {
					t.Fatalf("outcome %+v, want the passed edge's end checked", o)
				}
				if out.check.Spec.Check == nil || out.check.Spec.Check.TimeoutS == nil || *out.check.Spec.Check.TimeoutS != tc.timeoutS {
					t.Fatalf("published check spec %+v, want the contract's timeout %d", out.check.Spec.Check, tc.timeoutS)
				}
				wantCheckWallCovers(t, "check", *out.check, out.checkUnit, tc.timeoutS)
				equal(t, "implement wall budget, the S tier's", out.implement.Timeouts.WallS, tc.budgets.S)
			})
		})
	}
}

func TestACheckGetsTheSameWallBudgetInEveryTier(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		walls := map[contract.Tier]int{}
		for _, tier := range []contract.Tier{contract.TierS, contract.TierL} {
			f, repo := checkFixture(t, "timeout_s = 3600\n")
			out := runCheckFlow(t, f, checkFlow{repo: repo, tier: tier})
			checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
			wantCheckWallCovers(t, "check of a "+string(tier)+" task", *out.check, out.checkUnit, 3600)
			walls[tier] = out.check.Timeouts.WallS
			want := map[contract.Tier]int{contract.TierS: 3600, contract.TierL: 14400}[tier]
			equal(t, "implement wall budget of a "+string(tier)+" task", out.implement.Timeouts.WallS, want)
		}
		if walls[contract.TierS] != walls[contract.TierL] {
			t.Errorf("check wall budget %d s in an S task and %d s in an L task, want one budget from the repo",
				walls[contract.TierS], walls[contract.TierL])
		}
	})
}

// Integrate runs the repo's check on the merged tree, so its wall budget is the repo's too: an S task whose repo
// checks for the S budget's 3600 s checks, delivers and lands.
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
		wantCheckWallCovers(t, "check", out.jobs[runs[1].ID], nil, 3600)
		wantCheckWallCovers(t, "integrate", out.jobs[runs[3].ID], nil, 3600)
	})
}
