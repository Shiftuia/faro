package task

import (
	"errors"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
)

// ErrUnknownRole is a role agent-skills does not hold at the commit the caller read: a role removed from main
// while work still names it. The scheduler leaves that work waiting; it never stops over it.
var ErrUnknownRole = errors.New("task: unknown role")

// unknownRole is ErrUnknownRole naming the role.
type unknownRole struct{ id string }

func (e unknownRole) Error() string        { return ErrUnknownRole.Error() + " " + e.id }
func (e unknownRole) Is(target error) bool { return target == ErrUnknownRole }

// RouteCandidates are the candidates routing tries, in order, for a stage of a work type at a
// tier: the task's model request when the stage takes one (ModelCandidates), else the role's own default
// model when the role has one, else the best matching routing row.
// Both the scheduler's admission and the retry ladder's failover read it, so they cannot disagree
// about what remains. The role default is returned as the config states it; admission validates it.
func RouteCandidates(
	cfg contract.Config,
	roles map[string]contract.RoleBridge,
	models pricing.Catalog,
	req *contract.ModelRequest,
	role, workType, stage contract.Key,
	tier contract.Tier,
) ([]contract.Candidate, contract.RouteSource, error) {
	var rb contract.RoleBridge
	if role != "" {
		var ok bool
		if rb, ok = roles[string(role)]; !ok {
			return nil, "", unknownRole{string(role)}
		}
	}
	if req != nil {
		candidates, err := ModelCandidates(cfg, models, *req, workType, stage, tier)
		return candidates, contract.RouteSourceRoutingTable, err
	}
	if rb.DefaultModel != nil {
		return []contract.Candidate{*rb.DefaultModel}, contract.RouteSourceRoleDefault, nil
	}
	i, err := matchRoutingRow(cfg.Routing.Table, workType, stage, tier)
	if err != nil {
		return nil, "", err
	}
	return cfg.Routing.Table[i].Candidates, contract.RouteSourceRoutingTable, nil
}

// matchRoutingRow is the index of the routing row that matches best: the one with the most exact fields.
func matchRoutingRow(
	table []contract.ConfigRoutingTableElem,
	workType, stage contract.Key,
	tier contract.Tier,
) (int, error) {
	best := -1
	bestCount := -1
	tied := false
	for i, row := range table {
		wExact, wMatch := matchKeyField(row.WorkType, string(workType))
		sExact, sMatch := matchKeyField(row.Stage, string(stage))
		tExact, tMatch := matchKeyField(row.Tier, string(tier))
		if !wMatch || !sMatch || !tMatch {
			continue
		}
		count := wExact + sExact + tExact
		if count > bestCount {
			best = i
			bestCount = count
			tied = false
		} else if count == bestCount {
			tied = true
		}
	}
	if bestCount < 0 {
		return 0, errors.New("task: no matching routing row")
	}
	if tied {
		return 0, errors.New("task: ambiguous routing table match")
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

// limitedAccounts are the accounts the stage's newest runs in runs ended on as a `limit` failure,
// newest first: an account a limit has just stopped is not tried again for as long as another
// route remains. The streak ends at the first run of the stage that ended any other way; a refused
// candidate says nothing about its account, so it does not end it.
func limitedAccounts(runs []Run, stage contract.Key) []contract.Key {
	var out []contract.Key
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.Stage != stage || rec.State != contract.StageRunStateFailed || rec.FailureClass == nil || rec.Route == nil {
			break
		}
		if *rec.FailureClass == contract.FailureClassRouteIncompatible {
			continue
		}
		if *rec.FailureClass != contract.FailureClassLimit {
			break
		}
		if !slices.Contains(out, rec.Route.AccountID) {
			out = append(out, rec.Route.AccountID)
		}
	}
	return out
}

// LimitedAccounts is limitedAccounts of the runs that precede run, for the scheduler's choice of a
// fresh route after a limit.
func LimitedAccounts(s State, run contract.UUID) []contract.Key {
	idx := findRunIndex(s.Runs, run)
	if idx < 0 {
		return nil
	}
	return limitedAccounts(s.Runs[:idx], s.Runs[idx].Record.Stage)
}

// refusedCandidates are the (cli, model) pairs a CLI refused as route_incompatible among the stage's failed runs
// since it last succeeded or opened a gate. A refusal holds until the configuration changes, so failures of other
// classes in between do not forget it; an owner who answers the gate starts over.
func refusedCandidates(runs []Run, gates []contract.GateRecord, stage contract.Key) []contract.Candidate {
	var out []contract.Candidate
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.Stage == stage && noOutcome(rec) {
			continue
		}
		if rec.Stage != stage || rec.State != contract.StageRunStateFailed || hasGateForRun(gates, rec.ID) {
			break
		}
		if rec.FailureClass != nil && *rec.FailureClass == contract.FailureClassRouteIncompatible && rec.Route != nil {
			out = append(out, contract.Candidate{CLI: rec.Route.CLI, Model: rec.Route.Model, Effort: rec.Route.Effort})
		}
	}
	return out
}

// RefusedCandidates is refusedCandidates of the runs that precede run, for the scheduler's choice of a fresh route.
func RefusedCandidates(s State, run contract.UUID) []contract.Candidate {
	idx := findRunIndex(s.Runs, run)
	if idx < 0 {
		return nil
	}
	return refusedCandidates(s.Runs[:idx], s.Gates, s.Runs[idx].Record.Stage)
}

// Refused reports whether c is one of the refused pairs: the effort is not part of the pair.
func Refused(refused []contract.Candidate, c contract.Candidate) bool {
	return slices.ContainsFunc(refused, func(r contract.Candidate) bool { return r.CLI == c.CLI && r.Model == c.Model })
}

// routeRemains reports whether a limit of rec has a route to fail over to: one configured for the stage, not on
// an account in avoid, switched off or signed out.
func routeRemains(env Env, s State, rec contract.StageRunRecord, avoid []contract.Key) bool {
	return candidateRemains(env, s, rec, RefusedCandidates(s, rec.ID), func(a contract.Account) bool {
		return !slices.Contains(avoid, a.ID) &&
			!env.OffAccounts[string(a.ID)] && !env.SignedOut[string(a.ID)] && !env.OffCLIs[string(a.CLI)]
	})
}

// candidateRemains reports whether a route is still configured for the task's stage: a candidate not refused, with
// an enabled account of its cli that usable takes. Capacity is not asked: a busy account is a wait, not an absence.
func candidateRemains(
	env Env, s State, rec contract.StageRunRecord, refused []contract.Candidate, usable func(contract.Account) bool,
) bool {
	cfg := env.Config
	if s.Task == nil || rec.Kind != contract.StageKindExecute {
		return false
	}
	var role contract.Key
	if rec.Role != nil {
		role = *rec.Role
	}
	owner := s.Task.Record
	var req *contract.ModelRequest
	if env.Graph != nil {
		if stage, ok := env.Graph.Stage(rec.Stage); ok {
			req = RequestFor(owner.Spec, stage.Agent)
		}
	}
	candidates, _, err := RouteCandidates(cfg, env.Roles, env.Models, req, role, owner.WorkType.Name, rec.Stage, owner.Spec.Tier)
	if err != nil {
		return false
	}
	candidates, _ = CandidatesWithin(candidates, owner.ModelDataUse)
	for _, cand := range candidates {
		if Refused(refused, cand) {
			continue
		}
		for _, acct := range cfg.Routing.Accounts {
			if acct.Enabled && acct.CLI == cand.CLI && usable(acct) {
				return true
			}
		}
	}
	return false
}

// avoidAfter is the accounts a limit of rec stops the stage on: the limits before it, and its own.
func avoidAfter(before []Run, rec contract.StageRunRecord) []contract.Key {
	avoid := limitedAccounts(before, rec.Stage)
	if rec.Route != nil && !slices.Contains(avoid, rec.Route.AccountID) {
		avoid = append(avoid, rec.Route.AccountID)
	}
	return avoid
}

// LimitResetsAt is the instant a limit failure's account is free again: the reset the failure states,
// else endedAt plus the account's limit_reset_after_min, else nil. A CLI that publishes no quota
// (ADR 0036) states no reset, so the window is account data, not a guess in the adapter.
func LimitResetsAt(
	cfg contract.Config,
	route *contract.Route,
	failure *contract.EventPayloadStageRunEndedFailure,
	endedAt time.Time,
) *contract.Timestamp {
	if failure == nil {
		return nil
	}
	if failure.ResetsAt != nil {
		return copyPtr(failure.ResetsAt)
	}
	if route == nil {
		return nil
	}
	for _, acct := range cfg.Routing.Accounts {
		if acct.ID == route.AccountID && acct.LimitResetAfterMin != nil {
			return ptr(formatUTC(endedAt.Add(time.Duration(*acct.LimitResetAfterMin) * time.Minute)))
		}
	}
	return nil
}
