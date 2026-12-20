package task

import (
	"errors"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

func requestCatalog(t *testing.T) pricing.Catalog {
	t.Helper()
	model := func(id, family string, aliases ...contract.Key) contract.CatalogModel {
		return contract.CatalogModel{ID: contract.Key(id), Provider: "p", Family: contract.Key(family), Label: id, Aliases: aliases}
	}
	c, err := pricing.New(contract.ModelCatalog{Models: []contract.CatalogModel{
		model("opus-id", "claude", "opus"), model("gem-id", "gemini", "gem-high", "gem-low"), model("gpt-id", "gpt", "gpt-cli"),
	}, Prices: []contract.CatalogPrice{}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// requestConfig routes work type "agent.run" to Opus then Gemini; every other work type to Gemini's low spelling on
// the same cli, Opus and a GPT whose account is disabled.
func requestConfig() contract.Config {
	cand := func(cli contract.CLI, model string, effort contract.Effort) contract.Candidate {
		return contract.Candidate{CLI: cli, Model: contract.Key(model), Effort: effort}
	}
	return contract.Config{Routing: contract.ConfigRouting{
		Accounts: []contract.Account{
			{ID: "c", CLI: contract.CLISubscription, Enabled: true}, {ID: "g", CLI: "agy", Enabled: true}, {ID: "x", CLI: "codex"},
		},
		Table: []contract.ConfigRoutingTableElem{
			{WorkType: "agent.run", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				cand(contract.CLISubscription, "opus", contract.EffortHigh), cand("agy", "gem-high", contract.EffortHigh),
			}},
			{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
				cand("agy", "gem-low", contract.EffortLow), cand(contract.CLISubscription, "opus", contract.EffortLow),
				cand("agy", "gem-high", contract.EffortLow), cand("codex", "gpt-cli", contract.EffortHigh),
			}},
		},
	}}
}

func TestModelCandidatesNarrowToTheModelMatchedRowFirst(t *testing.T) {
	cfg, models := requestConfig(), requestCatalog(t)
	max := contract.EffortMax
	for _, tc := range []struct {
		name     string
		req      contract.ModelRequest
		workType contract.Key
		want     []string
	}{
		{"matched row then the others, deduplicated", contract.ModelRequest{ID: "gem-id"}, "agent.run", []string{"agy/gem-high/high", "agy/gem-low/low"}},
		{"another work type finds its own row first", contract.ModelRequest{ID: "gem-id"}, "research", []string{"agy/gem-low/low", "agy/gem-high/low"}},
		{"a requested effort replaces the candidate's", contract.ModelRequest{ID: "opus-id", Effort: &max}, "agent.run", []string{"subscription/opus/max"}},
		{"an account that is disabled serves nothing", contract.ModelRequest{ID: "gpt-id"}, "agent.run", nil},
		{"an unknown model has no candidate", contract.ModelRequest{ID: "nope"}, "agent.run", nil},
	} {
		got, err := ModelCandidates(cfg, models, tc.req, tc.workType, "execute", contract.TierS)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var names []string
		for _, c := range got {
			names = append(names, string(c.CLI)+"/"+string(c.Model)+"/"+string(c.Effort))
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("%s: candidates = %v, want %v", tc.name, names, tc.want)
		}
	}
}

func TestRouteCandidatesWithARequestIgnoresTheRoleDefault(t *testing.T) {
	cfg, models := requestConfig(), requestCatalog(t)
	haiku := contract.Candidate{CLI: contract.CLISubscription, Model: "haiku", Effort: contract.EffortLow}
	roles := map[string]contract.RoleBridge{"r": {DefaultModel: &haiku}}
	got, source, err := RouteCandidates(cfg, roles, models, &contract.ModelRequest{ID: "gem-id"}, "r", "agent.run", "execute", contract.TierS)
	if err != nil || source != contract.RouteSourceRoutingTable || len(got) == 0 || got[0].Model != "gem-high" {
		t.Fatalf("with a request: %v from %s, err %v", got, source, err)
	}
	got, source, err = RouteCandidates(cfg, roles, models, nil, "r", "agent.run", "execute", contract.TierS)
	if err != nil || source != contract.RouteSourceRoleDefault || len(got) != 1 || got[0].Model != "haiku" {
		t.Fatalf("without a request: %v from %s, err %v", got, source, err)
	}
	if _, _, err := RouteCandidates(cfg, roles, models, &contract.ModelRequest{ID: "gem-id"}, "gone", "agent.run", "execute", contract.TierS); err == nil {
		t.Fatal("a request does not excuse a role agent-skills no longer holds")
	}
}

func TestChoosableModelsAreTheCatalogOrderOfThoseAnEnabledAccountServes(t *testing.T) {
	var ids []contract.Key
	for _, m := range ChoosableModels(requestConfig(), requestCatalog(t)) {
		ids = append(ids, m.ID)
	}
	if want := []contract.Key{"opus-id", "gem-id"}; !slices.Equal(ids, want) {
		t.Fatalf("choosable = %v, want %v", ids, want)
	}
}

func TestRequestForAppliesOnlyToAStageThatTakesIt(t *testing.T) {
	spec := contract.TaskSpec{Model: &contract.ModelRequest{ID: "gem-id"}}
	if RequestFor(spec, &contract.StageAgent{ModelOverride: true}) != spec.Model {
		t.Error("a stage with model_override takes the task's request")
	}
	if RequestFor(spec, &contract.StageAgent{}) != nil || RequestFor(spec, nil) != nil || RequestFor(contract.TaskSpec{}, &contract.StageAgent{ModelOverride: true}) != nil {
		t.Error("no request without the flag, an agent stage or a model")
	}
}

func TestValidateSpecRefusesAnUnknownModelEffort(t *testing.T) {
	spec := contract.TaskSpec{Tier: contract.TierS, PriorityClass: contract.PriorityClassP2, Title: "t", BriefMD: "b"}
	turbo := contract.Effort("turbo")
	spec.Model = &contract.ModelRequest{ID: "gem-id", Effort: &turbo}
	if err := ValidateSpec(spec); err == nil || !errors.Is(err, ErrModelEffort) {
		t.Fatalf("ValidateSpec = %v, want ErrModelEffort", err)
	}
	high := contract.EffortHigh
	spec.Model.Effort = &high
	if err := ValidateSpec(spec); err != nil {
		t.Fatalf("a known effort is refused: %v", err)
	}
}
