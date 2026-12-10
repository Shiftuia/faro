package worker

import (
	"fmt"
	"math/big"
	"strings"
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
	return schemaViolations(job, *got.Result)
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
	agent := *rejected.Job.Spec.Agent
	list, err := encode(withBounds(&agent, broken))
	if err != nil {
		return Invocation{}, err
	}
	agent.Session = contract.AgentSpecSession{
		Mode:                 contract.AgentSpecSessionModeResume,
		SessionID:            session,
		PreviousTotalCostUSD: baselineAfter(agent.Session, total),
	}
	next := rejected
	next.Job.Spec.Agent = &agent
	next.Wall = left
	next.Stdin = fmt.Appendf(nil, repairPrompt, agent.Result.ID, list)
	return next, nil
}

// violationRecord is one validator error as the repair prompt shows it: the bound
// that the schema sets at the path is there, so an agent that overflowed it can fit
// it instead of repeating the same output.
type violationRecord struct {
	Keyword string `json:"keyword"`
	Path    string `json:"path"`
	Bound   *int   `json:"bound,omitempty"`
}

// withBounds pairs each violation of a length or size keyword with the value that the
// schema sets for it at that path, read from the schema the result was checked against
// (the client's output schema and the envelope question included). A violation whose
// schema node cannot be found (a rule the schema does not enforce, or a schema that
// does not parse) keeps no bound.
func withBounds(
	agent *contract.AgentSpec,
	broken []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem,
) []violationRecord {
	sch, _ := agentSchema(agent)
	out := make([]violationRecord, 0, len(broken))
	for _, v := range broken {
		rec := violationRecord{Keyword: v.Keyword, Path: v.Path}
		keyword := v.Keyword[strings.LastIndexByte(v.Keyword, '/')+1:]
		switch keyword {
		case "maxLength", "minLength", "maxItems", "minItems":
			if sch != nil {
				if bound, ok := sch.Bound(v.Path, keyword); ok {
					rec.Bound = &bound
				}
			}
		}
		out = append(out, rec)
	}
	return out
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
as a whole, and the schema keyword or rule it breaks there. A "bound" is the
limit the schema sets there (a length or an item count): fit it. "required" on the
empty path can mean that there was no structured result at all. The rules the
schema does not enforce are in its field descriptions.

%s
`
