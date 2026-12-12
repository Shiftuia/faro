package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A check's wall budget is the repo's, not the task's (task 7548): a run that executes the repo's check (check,
// integrate) outlasts the largest [dev.check] timeout_s a contract may declare in every tier, whatever the tier
// budgets, while an agent's run keeps its tier's budget. The step10 suite keeps one end-to-end check and landing.
func TestACheckRunsWallBudgetOutlastsAnyRepoCheckTimeoutInEveryTier(t *testing.T) {
	for _, tc := range []struct {
		name    string
		budgets contract.ConfigLimitsWallBudgetS
	}{
		// Task 4355 on video-studio: the S budget equal to the repo's check timeout of 3600 s.
		{"the shipped example budgets", contract.ConfigLimitsWallBudgetS{S: 3600, M: 7200, L: 14400}},
		{"every tier's budget below the default check timeout", contract.ConfigLimitsWallBudgetS{S: 600, M: 900, L: 1200}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := Env{Config: contract.Config{Limits: contract.ConfigLimits{
				WallBudgetS: tc.budgets, StallS: 300, ExitGraceS: 10, StopGraceS: 10, ResumeMinS: 60,
			}}}
			tiers := map[contract.Tier]int{contract.TierS: tc.budgets.S, contract.TierM: tc.budgets.M, contract.TierL: tc.budgets.L}
			for _, kind := range []contract.StageKind{contract.StageKindCheck, contract.StageKindIntegrate} {
				walls := map[int]bool{}
				for tier := range tiers {
					got, err := startJobTimeouts(env, tier, kind)
					if err != nil {
						t.Fatalf("%s timeouts of a %s task: %v", kind, tier, err)
					}
					if got.WallS <= contract.MaxCheckTimeoutS {
						t.Errorf("%s wall budget of a %s task %d s, want above the largest check timeout %d s",
							kind, tier, got.WallS, contract.MaxCheckTimeoutS)
					}
					walls[got.WallS] = true
				}
				if len(walls) != 1 {
					t.Errorf("%s wall budgets %v across the tiers, want one budget", kind, walls)
				}
			}
			for tier, want := range tiers {
				got, err := startJobTimeouts(env, tier, contract.StageKindExecute)
				if err != nil || got.WallS != want {
					t.Errorf("an agent run of a %s task: wall %d s, %v; want the tier's %d s", tier, got.WallS, err, want)
				}
			}
		})
	}
}
