package queue

import (
	"errors"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/task"
)

type routeOption struct {
	candidate contract.Candidate
	source    contract.RouteSource
	accounts  []contract.Account
}

// errRoleUnusable marks an execute run whose role agent-skills no longer offers in a form faro may run (task.CheckRole).
var errRoleUnusable = errors.New("queue: role unusable")

// newRoute is the route of cand on the account acctID, recording the model the task requested, if it did.
func newRoute(cand contract.Candidate, acctID contract.Key, source contract.RouteSource, req *contract.ModelRequest) contract.Route {
	route := contract.Route{CLI: cand.CLI, Model: cand.Model, Effort: cand.Effort, AccountID: acctID, Source: source}
	if req != nil {
		route.RequestedModel = &req.ID
	}
	return route
}

func resolveExecuteCandidates(
	cfg contract.Config, roles map[string]contract.RoleBridge, models pricing.Catalog, t Task,
) ([]contract.Candidate, contract.RouteSource, error) {
	candidates, source, err := task.RouteCandidates(cfg, roles, models, t.Model, t.Role, t.WorkType, t.Stage, t.Tier)
	if err != nil {
		return nil, "", err
	}
	if source == contract.RouteSourceRoleDefault {
		if err := validateCandidate(candidates[0]); err != nil {
			return nil, "", errors.Join(errRoleUnusable, err) // agent-skills' own default model, not config's
		}
	}
	// The route records the effort the turn runs at, so it is settled here, before any route is made.
	candidates = slices.Clone(candidates)
	for i, c := range candidates {
		candidates[i].Effort = models.EffortFor(c.CLI, c.Model, c.Effort)
	}
	return candidates, source, nil
}

// ConfiguredRoutes lists the routes routing would try for t in its order, before any switch, sign-in,
// limit or load: each candidate once per enabled account of its cli, in config order. It is empty
// when routing does not resolve t. resolveExecuteRoute walks the same candidates and accounts.
func ConfiguredRoutes(cfg contract.Config, roles map[string]contract.RoleBridge, models pricing.Catalog, t Task) []contract.Route {
	routes := []contract.Route{}
	candidates, source, err := resolveExecuteCandidates(cfg, roles, models, t)
	if err != nil {
		return routes
	}
	for _, cand := range candidates {
		for _, acct := range cfg.Routing.Accounts {
			if acct.Enabled && acct.CLI == cand.CLI {
				routes = append(routes, newRoute(cand, acct.ID, source, t.Model))
			}
		}
	}
	return routes
}

// routeResolution is what routing makes of a waiting execute run: a free route, or why there is none.
type routeResolution struct {
	chosen *contract.Route
	busy   []contract.UUID // holders of the full accounts the run could otherwise use
	off    []contract.Key  // accounts it could use that a switch turned off, in candidate then config order
	// signedOut are the accounts it could use whose login expired, in the same order.
	signedOut []contract.Key
	options   []routeOption // the usable candidates in order, for the virtual capacity pass
	// above are the candidates the task's data-use ceiling excluded, in order, for the admission record.
	above []contract.Candidate
	// unroutable marks a run whose model request no enabled account can serve any more (the configuration or the
	// catalog changed since intake): it waits, since the next reload may serve it again, and is never swapped.
	unroutable bool
}

// resolveExecuteRoute determines either a currently free route or why there is none: the busy account
// holders, or the switched-off and signed-out accounts when no usable account is full. Either is unavailable
// like a disabled account, except that it is named: both are temporary, so the run waits rather than fails.
func resolveExecuteRoute(
	cfg contract.Config,
	roles map[string]contract.RoleBridge,
	models pricing.Catalog,
	accountsByID map[contract.Key]contract.Account,
	st switchState,
	accountHolders map[contract.Key][]contract.UUID,
	runOrder map[contract.UUID]int,
	r Run,
) (routeResolution, error) {
	if refusal := task.CheckRole(cfg, roles, string(r.Task.Role), r.Task.WorkType); refusal != nil {
		return routeResolution{}, errRoleUnusable
	}
	if r.Route != nil {
		acct, ok := accountsByID[r.Route.AccountID]
		if !ok || !acct.Enabled {
			return routeResolution{}, errors.New("queue: pinned account " + string(r.Route.AccountID) + " is missing or disabled")
		}
		if acct.CLI != r.Route.CLI {
			return routeResolution{}, errors.New("queue: pinned route cli does not match account cli")
		}
		// A reload may have changed what the pinned pair takes since the route was stored.
		pin := *r.Route
		pin.Effort = models.EffortFor(pin.CLI, pin.Model, pin.Effort)
		opt := routeOption{
			candidate: contract.Candidate{CLI: pin.CLI, Model: pin.Model, Effort: pin.Effort},
			source:    pin.Source,
			accounts:  []contract.Account{acct},
		}
		if st.off(acct) {
			return routeResolution{off: []contract.Key{acct.ID}, options: []routeOption{opt}}, nil
		}
		if st.signedOut[acct.ID] {
			return routeResolution{signedOut: []contract.Key{acct.ID}, options: []routeOption{opt}}, nil
		}
		holders := accountHolders[acct.ID]
		if len(holders) >= acct.MaxConcurrent {
			return routeResolution{busy: slices.Clone(holders), options: []routeOption{opt}}, nil
		}
		return routeResolution{chosen: &pin, options: []routeOption{opt}}, nil
	}
	if r.RetryAfter != nil {
		return routeResolution{}, errors.New("queue: waiting execute backoff retry missing pinned route")
	}

	candidates, source, err := resolveExecuteCandidates(cfg, roles, models, r.Task)
	if err != nil {
		return routeResolution{}, err
	}
	candidates, above := task.CandidatesWithin(candidates, r.Task.ModelDataUse)
	res := routeResolution{options: make([]routeOption, 0, len(candidates))}
	if len(above) > 0 {
		res.above = above
	}
	foundEnabled := false
	busySet := make(map[contract.UUID]bool)

	for _, cand := range candidates {
		if task.Refused(r.Refused, cand) {
			continue
		}
		var accts []contract.Account
		for _, acct := range cfg.Routing.Accounts {
			if !acct.Enabled || acct.CLI != cand.CLI {
				continue
			}
			if slices.Contains(r.Avoid, acct.ID) {
				continue
			}
			foundEnabled = true
			if st.off(acct) {
				if !slices.Contains(res.off, acct.ID) {
					res.off = append(res.off, acct.ID)
				}
				continue
			}
			if st.signedOut[acct.ID] {
				if !slices.Contains(res.signedOut, acct.ID) {
					res.signedOut = append(res.signedOut, acct.ID)
				}
				continue
			}
			accts = append(accts, acct)
			holders := accountHolders[acct.ID]
			if len(holders) < acct.MaxConcurrent {
				if res.chosen == nil {
					route := newRoute(cand, acct.ID, source, r.Task.Model)
					res.chosen = &route
				}
			} else {
				for _, h := range holders {
					busySet[h] = true
				}
			}
		}
		if len(accts) > 0 {
			res.options = append(res.options, routeOption{candidate: cand, source: source, accounts: accts})
		}
	}
	if !foundEnabled && len(r.Avoid) > 0 {
		// Nothing but avoided accounts is configured any more (config changed since the limit):
		// asking one again is better than leaving the run waiting for a route that cannot come.
		r.Avoid = nil
		return resolveExecuteRoute(cfg, roles, models, accountsByID, st, accountHolders, runOrder, r)
	}
	if !foundEnabled && len(r.Refused) > 0 {
		// Likewise for refused candidates: one asked again fails as it did, and the ladder then opens a gate.
		r.Refused = nil
		return resolveExecuteRoute(cfg, roles, models, accountsByID, st, accountHolders, runOrder, r)
	}
	if !foundEnabled && r.Task.Model != nil {
		res.unroutable = true
		return res, nil
	}
	if !foundEnabled && source == contract.RouteSourceRoleDefault {
		return routeResolution{}, errors.Join(errRoleUnusable, errors.New("no enabled account for the role's default model"))
	}
	if !foundEnabled {
		return routeResolution{}, errors.New("queue: no enabled account for any routing candidate")
	}
	if res.chosen == nil {
		res.busy = sortedRunIDs(busySet, runOrder)
	}
	return res, nil
}

func pickVirtualRoute(options []routeOption, req *contract.ModelRequest, remAcctSlots map[contract.Key]int) *contract.Route {
	for _, opt := range options {
		for _, acct := range opt.accounts {
			if remAcctSlots[acct.ID] > 0 {
				route := newRoute(opt.candidate, acct.ID, opt.source, req)
				return &route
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
