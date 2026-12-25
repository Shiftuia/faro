package queue

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// A route pinned before the catalog said its pair takes no effort is admitted without one, never sent as stored.
func TestAPinnedRouteTakesTheCatalogInForce(t *testing.T) {
	models, err := pricing.New(contract.ModelCatalog{Models: []contract.CatalogModel{
		{ID: "sonnet", Efforts: contract.CatalogModelEfforts{"agy": {}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	account := contract.Account{ID: "a", CLI: contract.CLIAgy, Enabled: true, MaxConcurrent: 1}
	pinned := contract.Route{CLI: contract.CLIAgy, Model: "sonnet", Effort: contract.EffortHigh, AccountID: "a"}
	roles := map[string]contract.RoleBridge{"r": {WorkTypes: []contract.Key{"t"}}}
	res, err := resolveExecuteRoute(contract.Config{}, roles, models, map[contract.Key]contract.Account{"a": account},
		switchState{}, nil, nil, Run{Task: Task{Role: "r", WorkType: "t"}, Route: &pinned})
	if err != nil {
		t.Fatal(err)
	}
	if res.chosen == nil || res.chosen.Effort != contract.EffortNone {
		t.Errorf("chosen %+v, want the pinned route at effort none", res.chosen)
	}
}
