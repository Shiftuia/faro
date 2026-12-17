package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A limit failover counts only the routes the task's data-use ceiling lets it use, as admission does.
func TestRouteRemainsHonoursTheDataUseCeiling(t *testing.T) {
	none := contract.DataUseNone
	cfg := contract.Config{Routing: contract.ConfigRouting{
		Accounts: []contract.Account{
			{ID: "free", CLI: contract.CLIOpencode, Enabled: true},
			{ID: "paid", CLI: contract.CLISubscription, Enabled: true},
		},
		Table: []contract.ConfigRoutingTableElem{{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
			{CLI: contract.CLIOpencode, Model: "free-model", Effort: contract.EffortHigh, DataUse: &none},
			{CLI: contract.CLISubscription, Model: "paid-model", Effort: contract.EffortHigh},
		}}},
	}}
	rec := contract.StageRunRecord{Kind: contract.StageKindExecute, Stage: "implement"}
	for _, tc := range []struct {
		name    string
		ceiling *contract.DataUse
		avoid   []contract.Key
		want    bool
	}{
		{"paid candidate remains", nil, []contract.Key{"free"}, true},
		{"free candidate is above no ceiling", nil, []contract.Key{"paid"}, false},
		{"free candidate is within none", &none, []contract.Key{"paid"}, true},
	} {
		s := State{Task: &Task{Record: contract.TaskRecord{ModelDataUse: tc.ceiling, Spec: contract.TaskSpec{Tier: contract.TierS}}}}
		if got := routeRemains(Env{Config: cfg}, s, rec, tc.avoid); got != tc.want {
			t.Errorf("%s: routeRemains = %v, want %v", tc.name, got, tc.want)
		}
	}
}
