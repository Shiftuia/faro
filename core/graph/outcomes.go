package graph

import (
	"errors"
	"maps"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

// checkOutcomeRules applies work-type.v2's outcome-rule loader rules, last: a stage's rules name only outcomes its
// result schema has, members that schema declares (never status), and in only_after, not_after and
// tree_policy_after a stage of the declaration with an outcome it can produce; a tree policy sits only on rw-main
// stages; a protected edit returns only on the test_return edge's source. A stage without rules (a declaration
// stored before they existed) passes: config load needs them, not the loader.
func checkOutcomeRules(stages map[contract.Key]contract.WorkTypeStage, results map[contract.Key]Result, tr *TestReturn) error {
	for _, id := range stageIDsSorted(stages) {
		s := stages[id]
		if s.Agent == nil || len(s.Agent.Outcomes) == 0 {
			continue
		}
		res := results[id]
		for _, name := range slices.Sorted(maps.Keys(s.Agent.Outcomes)) {
			rule := s.Agent.Outcomes[name]
			fail := func(why string) error {
				return errors.New("graph: stage " + string(id) + " outcome " + name + ": " + why)
			}
			if !slices.Contains(res.RoutingKeys, contract.StageOutcome(name)) {
				return fail("its result schema has no such outcome")
			}
			for _, m := range rule.RequiredMembers {
				if m == "status" || !slices.Contains(res.Members, string(m)) {
					return fail("required member " + string(m) + " is not a member of its result schema besides status")
				}
			}
			if !isRwMainExecute(s) && (rule.TreePolicy != nil || len(rule.TreePolicyAfter) > 0) {
				field := "tree_policy"
				if rule.TreePolicy == nil {
					field = "tree_policy_after"
				}
				return fail(field + " needs workspace rw-main")
			}
			if rule.ProtectedEdit == contract.OutcomeRuleProtectedEditReturn && (tr == nil || tr.Implementer != id) {
				return fail("protected_edit return needs the test_return edge's source stage")
			}
			refs := make([]contract.OutcomePrecondition, 0, 2+len(rule.TreePolicyAfter))
			for _, p := range []*contract.OutcomePrecondition{rule.OnlyAfter, rule.NotAfter} {
				if p != nil {
					refs = append(refs, *p)
				}
			}
			for _, p := range rule.TreePolicyAfter {
				refs = append(refs, contract.OutcomePrecondition{Stage: p.Stage, Outcome: p.Outcome})
			}
			for _, ref := range refs {
				other, ok := stages[ref.Stage]
				if !ok {
					return fail("names stage " + string(ref.Stage) + ", which the declaration lacks")
				}
				producible, err := producibleOutcomes(other, results)
				if err != nil {
					return err
				}
				if !slices.Contains(producible, ref.Outcome) {
					return fail("names outcome " + string(ref.Outcome) + ", which stage " + string(ref.Stage) + " cannot produce")
				}
			}
		}
	}
	return nil
}
