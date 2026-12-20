package task

import (
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// A quota probe is an ordinary task of a declared read-only, repo-less work type that the engine submits on an account
// whose limits are unknown (quota.probe_after_h): it runs through the normal path and its CLI's stream reports the
// account's windows like any run's. What makes it a probe is its label; the rules below are the only places a probe
// differs.
const (
	// ProbeLabelPrefix starts the label that names the account a probe runs on. The queries that keep probes out of
	// task lists match it (db/queries/read_api.sql), so it has one spelling there too.
	ProbeLabelPrefix = "faro:probe:"
	// ProbeWallS bounds a probe's wall time, far below any tier's budget: it only has to start and answer.
	ProbeWallS = 300
	// maxLabelRunes is task_label's bound: an account id longer than it leaves after the prefix has no probe.
	maxLabelRunes = 64
)

// ProbeLabel is the label of a probe on account, and false when the account's id does not fit one.
func ProbeLabel(account contract.Key) (contract.TaskLabel, bool) {
	label := ProbeLabelPrefix + string(account)
	return contract.TaskLabel(label), len(label) <= maxLabelRunes
}

// ProbeAccount is the account a probe spec runs on, and false for any other task.
func ProbeAccount(spec contract.TaskSpec) (contract.Key, bool) {
	for _, l := range spec.Labels {
		if account, ok := strings.CutPrefix(string(l), ProbeLabelPrefix); ok {
			return contract.Key(account), true
		}
	}
	return "", false
}

// IsProbe reports whether spec is a quota probe.
func IsProbe(spec contract.TaskSpec) bool {
	_, ok := ProbeAccount(spec)
	return ok
}

// ProbeRoute is the route that pins a probe to its account: the account's own CLI at the lowest effort, with the
// model the routing table names first for that CLI (the matched row's, else the first row's that has one). It is false when the spec is no probe or the account or a
// model for its CLI is missing, in which case the run routes like any other.
//
// shortcut: the model is the routing table's, not the cheapest the CLI offers, and low effort carries the saving;
// upgrade when config names a model per CLI for probes.
func ProbeRoute(cfg contract.Config, spec contract.TaskSpec, workType, stage contract.Key) (*contract.Route, bool) {
	id, ok := ProbeAccount(spec)
	if !ok {
		return nil, false
	}
	var account *contract.Account
	for i := range cfg.Routing.Accounts {
		if cfg.Routing.Accounts[i].ID == id {
			account = &cfg.Routing.Accounts[i]
		}
	}
	// A disabled account is no route: the queue rejects a pin on it.
	if account == nil || !account.Enabled {
		return nil, false
	}
	// The role's own default model is left out: it names one CLI and a probe must use the account's.
	candidates, _, err := RouteCandidates(cfg, nil, pricing.Catalog{}, nil, "", workType, stage, spec.Tier)
	if err != nil {
		return nil, false
	}
	c, ok := candidateOn(candidates, account.CLI)
	for _, row := range cfg.Routing.Table {
		if ok {
			break
		}
		// The matched row may not offer the account's CLI (it routes this work type elsewhere); config validation
		// guarantees some row does, and a probe only needs a model for that CLI.
		c, ok = candidateOn(row.Candidates, account.CLI)
	}
	if !ok {
		return nil, false
	}
	return &contract.Route{
		CLI: c.CLI, Model: c.Model, Effort: contract.EffortLow, AccountID: id, Source: contract.RouteSourceRoutingTable,
	}, true
}

func candidateOn(candidates []contract.Candidate, cli contract.CLI) (contract.Candidate, bool) {
	for _, c := range candidates {
		if c.CLI == cli {
			return c, true
		}
	}
	return contract.Candidate{}, false
}
