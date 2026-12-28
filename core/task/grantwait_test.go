package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// An agent's run waits for capacity under limits.grant_wait_s, a limit apart from its wall budget. A check keeps its
// place in the broker's queue without bound, as does every run without an agent.
func TestOnlyAnAgentRunsWaitForAGrantIsBounded(t *testing.T) {
	for _, limit := range []int{0, 86400} {
		env := Env{Config: contract.Config{Limits: contract.ConfigLimits{
			WallBudgetS: contract.ConfigLimitsWallBudgetS{S: 60, M: 60, L: 60}, GrantWaitS: limit,
			StallS: 30, ExitGraceS: 10, StopGraceS: 10, ResumeMinS: 10,
		}}}
		for _, kind := range []contract.StageKind{contract.StageKindExecute, contract.StageKindCheck,
			contract.StageKindDeliver, contract.StageKindIntegrate} {
			got, err := startJobTimeouts(env, contract.TierS, kind, 0)
			if err != nil {
				t.Fatalf("%s timeouts: %v", kind, err)
			}
			bounded := kind == contract.StageKindExecute && limit > 0
			if (got.GrantWaitS != nil) != bounded || bounded && *got.GrantWaitS != limit {
				t.Errorf("%s run under grant_wait_s %d: grant wait %v, want bounded %t", kind, limit, got.GrantWaitS, bounded)
			}
		}
	}
}
