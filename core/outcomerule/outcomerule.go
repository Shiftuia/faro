// Package outcomerule judges a stage result by the outcome rules core resolved into its job (job.v1
// spec.agent.outcomes): the one validator core's writer and the worker share, so neither names an outcome. It
// depends on contract alone.
package outcomerule

import "github.com/Shiftuia/faro/contract"

// Violations lists where a result that ends outcome with body breaks the rule of its outcome: an outcome the job
// does not allow (path /status), a required member that is null or missing, and a member another outcome of the
// stage requires, set here. Outcomes the job carries no rule for, or no rules at all (a stage whose declaration
// holds none), are not judged.
func Violations(rules contract.AgentSpecOutcomes, outcome contract.StageOutcome, body map[string]any) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	rule, ok := rules[string(outcome)]
	if !ok {
		return nil
	}
	var out []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem
	add := func(path, keyword string) {
		out = append(out, contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Path: path, Keyword: keyword})
	}
	if !rule.Allowed {
		// The status enum holds the outcome, but not at this point of the task's history.
		add("/status", "enum")
	}
	for _, m := range rule.RequiredMembers {
		if body[m] == nil {
			add("/"+m, "required")
		}
	}
	for _, m := range rule.ForbiddenMembers {
		if body[m] != nil {
			add("/"+m, "forbidden")
		}
	}
	return out
}
