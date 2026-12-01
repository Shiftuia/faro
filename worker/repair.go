package worker

import (
	"fmt"
	"math/big"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// rejections lists why the output of a CLI turn that succeeded cannot be the
// stage's result, and nothing when it can. A turn with a typed failure or without
// a terminal event is not faro's to judge, and neither is a stage without an
// agent.
func (w *Worker) rejections(
	job contract.Job,
	got InvocationResult,
) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	if job.Spec.Agent == nil || got.Failure != nil || !got.TerminalEvent {
		return nil
	}
	if got.Result == nil {
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: "required"}}
	}
	output := job.Spec.Agent.OutputContract
	if broken := schemaViolations(output, *got.Result); len(broken) > 0 || w.deps.Rules == nil {
		return broken
	}
	policy := job.Spec.Agent.DecisionAutoDefault
	return w.deps.Rules(output, got.Result.Body, policy != nil && *policy)
}

// repairOf is the invocation that asks the session of a rejected turn, resumed,
// for a result that fits, within the wall budget left. total is what that turn
// reported the session to have cost, nil when it did not say.
func repairOf(
	rejected Invocation,
	session string,
	total *contract.Decimal,
	broken []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem,
	left time.Duration,
) (Invocation, error) {
	list, err := encode(broken)
	if err != nil {
		return Invocation{}, err
	}
	agent := *rejected.Job.Spec.Agent
	agent.Session = contract.AgentSpecSession{
		Mode:                 contract.AgentSpecSessionModeResume,
		SessionID:            session,
		PreviousTotalCostUSD: baselineAfter(agent.Session, total),
	}
	next := rejected
	next.Job.Spec.Agent = &agent
	next.Wall = left
	next.Stdin = fmt.Appendf(nil, repairPrompt, agent.OutputContract, list)
	return next, nil
}

// baselineAfter is the cumulative cost that the turn after one of session starts
// from: the greater of the total that turn reported and where that turn itself
// started, so that a lower report never becomes the baseline and its spend is
// part of the next change.
func baselineAfter(session contract.AgentSpecSession, total *contract.Decimal) *contract.Decimal {
	start := session.PreviousTotalCostUSD
	if session.Mode == contract.AgentSpecSessionModeNew {
		zero := contract.Decimal("0")
		start = &zero
	}
	if total == nil {
		return start
	}
	if start == nil {
		return total
	}
	a, ok := new(big.Rat).SetString(string(*total))
	b, okStart := new(big.Rat).SetString(string(*start))
	if ok && okStart && a.Cmp(b) < 0 {
		return start
	}
	return total
}

// repairPrompt takes the output contract and the validator errors as JSON.
const repairPrompt = `# Repair

Your last turn did not end with a result that satisfies the output contract %s.
Finish with exactly one corrected result that does. Do not repeat work you have
finished.

Each validator error names a JSON Pointer into your result, empty for the result
as a whole, and the schema keyword or rule it breaks there. "required" on the
empty path can mean that there was no structured result at all. The rules the
schema does not enforce are in its field descriptions.

%s
`
