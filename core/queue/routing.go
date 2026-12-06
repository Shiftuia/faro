package queue

import (
	"errors"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

type routeOption struct {
	candidate contract.Candidate
	source    contract.RouteSource
	accounts  []contract.Account
}

func resolveExecuteCandidates(cfg contract.Config, t Task) ([]contract.Candidate, contract.RouteSource, error) {
	if t.Role != "" {
		rb, ok := cfg.Roles[string(t.Role)]
		if !ok {
			return nil, "", errors.New("queue: unknown role " + string(t.Role))
		}
		if rb.DefaultModel != nil {
			if err := validateCandidate(*rb.DefaultModel); err != nil {
				return nil, "", err
			}
			return []contract.Candidate{*rb.DefaultModel}, contract.RouteSourceRoleDefault, nil
		}
	}
	row, err := matchRoutingRow(cfg.Routing.Table, t.WorkType, t.Stage, t.Tier)
	if err != nil {
		return nil, "", err
	}
	return row.Candidates, contract.RouteSourceRoutingTable, nil
}

// FirstCandidate is the candidate routing would try first for t, the one resolveExecuteCandidates
// lists first; it reports false when routing does not resolve t.
func FirstCandidate(cfg contract.Config, t Task) (contract.Candidate, bool) {
	candidates, _, err := resolveExecuteCandidates(cfg, t)
	if err != nil || len(candidates) == 0 {
		return contract.Candidate{}, false
	}
	return candidates[0], true
}

func matchRoutingRow(
	table []contract.ConfigRoutingTableElem,
	workType, stage contract.Key,
	tier contract.Tier,
) (contract.ConfigRoutingTableElem, error) {
	var best contract.ConfigRoutingTableElem
	bestCount := -1
	tied := false
	for _, row := range table {
		wExact, wMatch := matchKeyField(row.WorkType, string(workType))
		sExact, sMatch := matchKeyField(row.Stage, string(stage))
		tExact, tMatch := matchKeyField(row.Tier, string(tier))
		if !wMatch || !sMatch || !tMatch {
			continue
		}
		count := wExact + sExact + tExact
		if count > bestCount {
			best = row
			bestCount = count
			tied = false
		} else if count == bestCount {
			tied = true
		}
	}
	if bestCount < 0 {
		return contract.ConfigRoutingTableElem{}, errors.New("queue: no matching routing row")
	}
	if tied {
		return contract.ConfigRoutingTableElem{}, errors.New("queue: ambiguous routing table match")
	}
	return best, nil
}

func matchKeyField(pattern, value string) (exact int, matched bool) {
	if pattern == "*" {
		return 0, true
	}
	if pattern == value {
		return 1, true
	}
	return 0, false
}

// resolveExecuteRoute determines either a currently free route or the busy account holders for a waiting execute run.
// It also returns the ordered route options so the virtual capacity pass can check remaining account slots.
func resolveExecuteRoute(
	cfg contract.Config,
	accountsByID map[contract.Key]contract.Account,
	accountHolders map[contract.Key][]contract.UUID,
	runOrder map[contract.UUID]int,
	r Run,
) (*contract.Route, []contract.UUID, []routeOption, error) {
	if r.Route != nil {
		acct, ok := accountsByID[r.Route.AccountID]
		if !ok || !acct.Enabled {
			return nil, nil, nil, errors.New("queue: pinned account " + string(r.Route.AccountID) + " is missing or disabled")
		}
		if acct.CLI != r.Route.CLI {
			return nil, nil, nil, errors.New("queue: pinned route cli does not match account cli")
		}
		opt := routeOption{
			candidate: contract.Candidate{CLI: r.Route.CLI, Model: r.Route.Model, Effort: r.Route.Effort},
			source:    r.Route.Source,
			accounts:  []contract.Account{acct},
		}
		holders := accountHolders[acct.ID]
		if len(holders) >= acct.MaxConcurrent {
			return nil, slices.Clone(holders), []routeOption{opt}, nil
		}
		routeCopy := *r.Route
		return &routeCopy, nil, []routeOption{opt}, nil
	}
	if r.RetryAfter != nil {
		return nil, nil, nil, errors.New("queue: waiting execute backoff retry missing pinned route")
	}

	candidates, source, err := resolveExecuteCandidates(cfg, r.Task)
	if err != nil {
		return nil, nil, nil, err
	}
	options := make([]routeOption, 0, len(candidates))
	foundEnabled := false
	var chosen *contract.Route
	busySet := make(map[contract.UUID]bool)

	for _, cand := range candidates {
		var accts []contract.Account
		for _, acct := range cfg.Routing.Accounts {
			if !acct.Enabled || acct.CLI != cand.CLI {
				continue
			}
			foundEnabled = true
			accts = append(accts, acct)
			holders := accountHolders[acct.ID]
			if len(holders) < acct.MaxConcurrent {
				if chosen == nil {
					chosen = &contract.Route{
						CLI:       cand.CLI,
						Model:     cand.Model,
						Effort:    cand.Effort,
						AccountID: acct.ID,
						Source:    source,
					}
				}
			} else {
				for _, h := range holders {
					busySet[h] = true
				}
			}
		}
		if len(accts) > 0 {
			options = append(options, routeOption{candidate: cand, source: source, accounts: accts})
		}
	}
	if !foundEnabled {
		return nil, nil, nil, errors.New("queue: no enabled account for any routing candidate")
	}
	if chosen != nil {
		return chosen, nil, options, nil
	}
	return nil, sortedRunIDs(busySet, runOrder), options, nil
}

func pickVirtualRoute(options []routeOption, remAcctSlots map[contract.Key]int) *contract.Route {
	for _, opt := range options {
		for _, acct := range opt.accounts {
			if remAcctSlots[acct.ID] > 0 {
				return &contract.Route{
					CLI:       opt.candidate.CLI,
					Model:     opt.candidate.Model,
					Effort:    opt.candidate.Effort,
					AccountID: acct.ID,
					Source:    opt.source,
				}
			}
		}
	}
	return nil
}

func sortedRunIDs(set map[contract.UUID]bool, runOrder map[contract.UUID]int) []contract.UUID {
	out := make([]contract.UUID, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b contract.UUID) int {
		if runOrder[a] != runOrder[b] {
			if runOrder[a] < runOrder[b] {
				return -1
			}
			return 1
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	})
	return out
}
