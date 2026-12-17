package task

import (
	"errors"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// ErrUnknownRole is a role agent-skills does not hold at the commit the caller read: a role removed from main
// while work still names it. The scheduler leaves that work waiting; it never stops over it.
var ErrUnknownRole = errors.New("task: unknown role")

// unknownRole is ErrUnknownRole naming the role.
type unknownRole struct{ id string }

func (e unknownRole) Error() string        { return ErrUnknownRole.Error() + " " + e.id }
func (e unknownRole) Is(target error) bool { return target == ErrUnknownRole }

// RouteCandidates are the candidates routing tries, in order, for a stage of a work type at a
// tier: the role's own default model when the role has one, else the best matching routing row.
// Both the scheduler's admission and the retry ladder's failover read it, so they cannot disagree
// about what remains. The role default is returned as the config states it; admission validates it.
func RouteCandidates(
	cfg contract.Config,
	roles map[string]contract.RoleBridge,
	role, workType, stage contract.Key,
	tier contract.Tier,
) ([]contract.Candidate, contract.RouteSource, error) {
	if role != "" {
		rb, ok := roles[string(role)]
		if !ok {
			return nil, "", unknownRole{string(role)}
		}
		if rb.DefaultModel != nil {
			return []contract.Candidate{*rb.DefaultModel}, contract.RouteSourceRoleDefault, nil
		}
	}
	row, err := matchRoutingRow(cfg.Routing.Table, workType, stage, tier)
	if err != nil {
		return nil, "", err
	}
	return row.Candidates, contract.RouteSourceRoutingTable, nil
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
		return contract.ConfigRoutingTableElem{}, errors.New("task: no matching routing row")
	}
	if tied {
		return contract.ConfigRoutingTableElem{}, errors.New("task: ambiguous routing table match")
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
// route remains. The streak ends at the first run of the stage that ended any other way.
func limitedAccounts(runs []Run, stage contract.Key) []contract.Key {
	var out []contract.Key
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.Stage != stage {
			break
		}
		if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil ||
			*rec.FailureClass != contract.FailureClassLimit || rec.Route == nil {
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

// routeRemains reports whether a route other than the avoided accounts' is still configured for
// the task's stage: a candidate with an enabled account of its cli that is not avoided, switched off or signed out.
// Capacity is not asked: a busy account is a wait, not an absence.
func routeRemains(env Env, s State, rec contract.StageRunRecord, avoid []contract.Key) bool {
	cfg := env.Config
	if s.Task == nil || rec.Kind != contract.StageKindExecute {
		return false
	}
	var role contract.Key
	if rec.Role != nil {
		role = *rec.Role
	}
	owner := s.Task.Record
	candidates, _, err := RouteCandidates(cfg, env.Roles, role, owner.WorkType.Name, rec.Stage, owner.Spec.Tier)
	if err != nil {
		return false
	}
	candidates, _ = CandidatesWithin(candidates, owner.ModelDataUse)
	for _, cand := range candidates {
		for _, acct := range cfg.Routing.Accounts {
			if acct.Enabled && acct.CLI == cand.CLI && !slices.Contains(avoid, acct.ID) &&
				!env.OffAccounts[string(acct.ID)] && !env.SignedOut[string(acct.ID)] && !env.OffCLIs[string(acct.CLI)] {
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
