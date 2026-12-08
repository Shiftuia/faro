package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// An integrate result keeps the outcome's delivery_ref: skipped names the branch the owner still merges by hand,
// landed the main branch at the landed commit, conflict and failed nothing.
func TestDeliveryRefOfAnIntegrateResult(t *testing.T) {
	sha := repeat40
	delivered := contract.StageRunStateSucceeded
	schema, key := contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered
	result := contract.StageRunRecordResult{"ref": "faro/7-x", "commit": sha("a")}
	s := State{
		Task: &Task{Record: contract.TaskRecord{Spec: contract.TaskSpec{Repos: []contract.TaskRepo{{RepoID: "r"}}}}},
		Runs: []Run{{Record: contract.StageRunRecord{State: delivered, ResultSchema: &schema, RoutingKey: &key, Result: &result}}},
	}
	env := Env{Config: contract.Config{Repos: []contract.ConfigReposElem{{ID: "r", MainBranch: "trunk"}}}}
	for _, tc := range []struct{ status, want string }{
		{"skipped", "faro/7-x@" + sha("a")},
		{"landed", "trunk@" + sha("b")},
		{"conflict", ""},
		{"failed", ""},
	} {
		res := contract.EventPayloadStageRunEndedResult{
			Schema: contract.OutputContractFaroResultIntegrateV2,
			Body:   contract.EventPayloadStageRunEndedResultBody{"status": tc.status, "commit": sha("b")},
		}
		got, err := deliveryRefFromResult(s, res, env)
		if err != nil {
			t.Fatalf("%s: %v", tc.status, err)
		}
		switch {
		case tc.want == "" && got != nil:
			t.Errorf("%s: delivery ref %q, want none", tc.status, *got)
		case tc.want != "" && (got == nil || *got != tc.want):
			t.Errorf("%s: delivery ref %v, want %q", tc.status, got, tc.want)
		}
	}
}

func repeat40(c string) string {
	out := ""
	for range 40 {
		out += c
	}
	return out
}
