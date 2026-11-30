package worker

import (
	"fmt"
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
	return w.deps.Rules(output, got.Result.Body)
}

// repairOf is the invocation that asks the session of a rejected turn, resumed,
// for a result that fits, within the wall budget left.
func repairOf(
	rejected Invocation,
	session string,
	broken []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem,
	left time.Duration,
) (Invocation, error) {
	list, err := encode(broken)
	if err != nil {
		return Invocation{}, err
	}
	agent := *rejected.Job.Spec.Agent
	agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: session}
	next := rejected
	next.Job.Spec.Agent = &agent
	next.Wall = left
	next.Stdin = fmt.Appendf(nil, repairPrompt, agent.OutputContract, list)
	return next, nil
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
