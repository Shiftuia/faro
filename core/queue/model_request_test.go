package queue

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// requestedRun is a waiting execute run that asks for the model "gem-id", whose only candidate is on the "agy" cli.
func requestedRun(t *testing.T, agy contract.Account) (Snapshot, contract.UUID) {
	t.Helper()
	models, err := pricing.New(contract.ModelCatalog{Models: []contract.CatalogModel{
		{ID: "gem-id", Provider: "p", Family: "gemini", Label: "Gemini", Aliases: []contract.Key{"gem-cli"}},
		{ID: "opus-id", Provider: "p", Family: "claude", Label: "Opus", Aliases: []contract.Key{"primary-model"}},
	}, Prices: []contract.CatalogPrice{}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseConfig()
	cfg.Routing.Accounts = append(cfg.Routing.Accounts, agy)
	cfg.Routing.Table[0].Candidates = append(cfg.Routing.Table[0].Candidates,
		contract.Candidate{CLI: "agy", Model: "gem-cli", Effort: contract.EffortLow})
	id := contract.UUID("0193a1b2-0000-7000-8000-000000000060")
	task := Task{
		ID: "0193a1b2-0000-7000-8000-000000000061", EnqueueSeq: 1, EnqueuedAt: "2026-11-26T00:00:00Z",
		PriorityClass: contract.PriorityClassP2, WorkType: "research", Stage: "execute", Role: "dev", Tier: contract.TierM,
		Model: &contract.ModelRequest{ID: "gem-id"},
	}
	roles := baseRoles()
	return Snapshot{
		Now: "2026-11-26T00:01:00Z", Config: cfg, Roles: roles, Models: models,
		Runs: map[contract.UUID]Run{id: {
			Task: task, Kind: contract.StageKindExecute, State: contract.ActiveStageRunStateWaiting,
			CreatedSeq: 1, CreatedAt: "2026-11-26T00:00:00Z",
		}},
	}, id
}

func TestARequestedModelIsAdmittedOnItsOwnAccountAndRecordsTheRequest(t *testing.T) {
	s, _ := requestedRun(t, contract.Account{ID: "gem-account", CLI: "agy", TokenFile: "/a", MaxConcurrent: 1, Enabled: true})
	d, _, err := Evaluate(s)
	if err != nil {
		t.Fatal(err)
	}
	admitted, ok := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if !ok {
		t.Fatalf("decision %+v, want an admission", d)
	}
	r := admitted.Route
	if r.AccountID != "gem-account" || r.Model != "gem-cli" || r.Effort != contract.EffortLow || r.RequestedModel == nil || *r.RequestedModel != "gem-id" {
		t.Fatalf("route %+v, want gem-cli on gem-account recording gem-id", r)
	}
}

func TestARequestedModelWithNoEnabledAccountWaitsNamingItAndStopsNothing(t *testing.T) {
	s, id := requestedRun(t, contract.Account{ID: "gem-account", CLI: "agy", TokenFile: "/a", MaxConcurrent: 1})
	d, waits, err := Evaluate(s)
	if err != nil {
		t.Fatalf("Evaluate stopped: %v", err)
	}
	if d != nil {
		t.Fatalf("decision %+v, want none: the model is not served and no other is tried", d)
	}
	w := waits[id]
	if len(w) != 1 || w[0].Kind != contract.WaitKindModelUnroutable || w[0].Model == nil || *w[0].Model != "gem-id" {
		t.Fatalf("waits %+v, want model_unroutable naming gem-id", w)
	}
}

func TestABusyAccountOfTheRequestedModelIsAWaitNamingItNotASwap(t *testing.T) {
	s, id := requestedRun(t, contract.Account{ID: "gem-account", CLI: "agy", TokenFile: "/a", MaxConcurrent: 1, Enabled: true})
	holder := contract.UUID("0193a1b2-0000-7000-8000-000000000062")
	s.Runs[holder] = Run{
		Task: Task{ID: "0193a1b2-0000-7000-8000-000000000063", EnqueueSeq: 2, EnqueuedAt: "2026-11-26T00:00:00Z",
			PriorityClass: contract.PriorityClassP2, WorkType: "research", Stage: "execute", Role: "dev", Tier: contract.TierM},
		Kind: contract.StageKindExecute, State: contract.ActiveStageRunStateRunning, CreatedSeq: 2, CreatedAt: "2026-11-26T00:00:00Z",
		Route: &contract.Route{CLI: "agy", Model: "gem-cli", Effort: contract.EffortLow, AccountID: "gem-account", Source: contract.RouteSourceRoutingTable},
	}
	d, waits, err := Evaluate(s)
	if err != nil || d != nil {
		t.Fatalf("decision %+v, err %v: the free primary account must not take the run", d, err)
	}
	if w := waits[id]; len(w) != 1 || w[0].Kind != contract.WaitKindAccountBusy || w[0].Model == nil || *w[0].Model != "gem-id" {
		t.Fatalf("waits %+v, want account_busy naming gem-id", w)
	}
}
