package task

import (
	"maps"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/outcomerule"
)

// previousRun is the newest succeeded run before a run of stage that a declared rule reads its history from: stage's
// own blocked runs that recorded no output are no run for it (a decision gate between two runs changes nothing), one
// that recorded an output is, since its edit is now the task's newest work.
func previousRun(runs []Run, stage contract.Key) *contract.StageRunRecord {
	for i := len(runs) - 1; i >= 0; i-- {
		rec := &runs[i].Record
		if rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil {
			continue
		}
		if rec.Stage == stage && *rec.RoutingKey == contract.StageOutcomeBlocked && rec.Output == nil {
			continue
		}
		return rec
	}
	return nil
}

// endedAs is whether run is a run of p's stage that ended p's outcome.
func endedAs(run *contract.StageRunRecord, p contract.OutcomePrecondition) bool {
	return run != nil && run.Stage == p.Stage && *run.RoutingKey == p.Outcome
}

// resolveOutcomes is the stage's declared outcome rules as they hold for its next run, read on the task's runs
// before it: whether each outcome is allowed, the one tree policy, the members it requires and, as forbidden, every
// member another outcome of the stage requires, and the outcome a protected test edit returns as. Nil for a stage
// whose declaration holds no rules.
func resolveOutcomes(g *graph.Graph, stageDef contract.WorkTypeStage, runs []Run) contract.AgentSpecOutcomes {
	rules := stageDef.Agent.Outcomes
	if len(rules) == 0 {
		return nil
	}
	prev := previousRun(runs, stageDef.ID)
	asked := map[string]bool{}
	for _, r := range rules {
		for _, m := range r.RequiredMembers {
			asked[string(m)] = true
		}
	}
	out := make(contract.AgentSpecOutcomes, len(rules))
	for name, r := range rules {
		o := contract.AgentOutcome{
			Allowed:          (r.OnlyAfter == nil || endedAs(prev, *r.OnlyAfter)) && (r.NotAfter == nil || !endedAs(prev, *r.NotAfter)),
			RequiredMembers:  []string{},
			ForbiddenMembers: []string{},
		}
		own := map[string]bool{}
		for _, m := range r.RequiredMembers {
			own[string(m)] = true
			o.RequiredMembers = append(o.RequiredMembers, string(m))
		}
		for _, m := range slices.Sorted(maps.Keys(asked)) {
			if !own[m] {
				o.ForbiddenMembers = append(o.ForbiddenMembers, m)
			}
		}
		if r.TreePolicy != nil {
			policy := *r.TreePolicy
			for _, p := range r.TreePolicyAfter {
				if endedAs(prev, contract.OutcomePrecondition{Stage: p.Stage, Outcome: p.Outcome}) {
					policy = p.TreePolicy
					break
				}
			}
			o.TreePolicy = &policy
		}
		if tr := g.TestReturn(); r.ProtectedEdit == contract.OutcomeRuleProtectedEditReturn && tr != nil {
			returns := tr.On
			o.ProtectedEdit = &returns
		}
		out[name] = o
	}
	return out
}

// outcomeFits is whether res, a stage's result, keeps the rules of its outcome as they hold on runs: the outcome is
// allowed, its required members are set and the forbidden ones are not, and a result on an unchanged-tree policy
// recorded no output. True for a stage without rules.
func outcomeFits(g *graph.Graph, stageDef contract.WorkTypeStage, runs []Run, res contract.EventPayloadStageRunEndedResult) bool {
	rules := resolveOutcomes(g, stageDef, runs)
	if len(outcomerule.Violations(rules, res.RoutingKey, res.Body)) > 0 {
		return false
	}
	p := rules[string(res.RoutingKey)].TreePolicy
	return p == nil || *p != contract.TreePolicyUnchanged || res.Output == nil
}
