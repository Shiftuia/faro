package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func probeRouteConfig(codexEnabled bool) contract.Config {
	var cfg contract.Config
	cfg.Routing.Accounts = []contract.Account{
		{ID: "codex-1", CLI: "codex", Enabled: codexEnabled},
		{ID: "sub-1", CLI: "subscription", Enabled: true},
	}
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{
		{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{{CLI: "subscription", Model: "sonnet", Effort: contract.EffortHigh}}},
		{WorkType: "dev.repo", Stage: "review", Tier: "*", Candidates: []contract.Candidate{{CLI: "codex", Model: "gpt-mini", Effort: contract.EffortHigh}}},
	}
	return cfg
}

func probeSpec(account contract.Key) contract.TaskSpec {
	label, _ := ProbeLabel(account)
	return contract.TaskSpec{Tier: contract.TierS, Labels: []contract.TaskLabel{label}}
}

func TestProbeRouteFindsAModelForACLIRoutedElsewhereForTheProbesWorkType(t *testing.T) {
	route, ok := ProbeRoute(probeRouteConfig(true), probeSpec("codex-1"), "research", "execute")
	if !ok {
		t.Fatal("no route for an account whose CLI the research row does not list")
	}
	if route.CLI != "codex" || route.Model != "gpt-mini" || route.AccountID != "codex-1" || route.Effort != contract.EffortLow {
		t.Fatalf("route = %+v", route)
	}
}

func TestProbeRoutePrefersTheMatchedRowsModel(t *testing.T) {
	route, ok := ProbeRoute(probeRouteConfig(true), probeSpec("sub-1"), "research", "execute")
	if !ok || route.Model != "sonnet" {
		t.Fatalf("route = %+v, %v", route, ok)
	}
}

func TestProbeRouteSkipsADisabledAccount(t *testing.T) {
	if route, ok := ProbeRoute(probeRouteConfig(false), probeSpec("codex-1"), "research", "execute"); ok {
		t.Fatalf("route = %+v", route)
	}
}
