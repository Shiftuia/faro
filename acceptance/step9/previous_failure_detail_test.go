package step9_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Task 8796: a ladder retry's previous_failure_detail reaches the prompt as text the agent reads, as written: its
// quotes and line breaks are not escaped as inside the stage inputs' JSON, and it follows the stage inputs naming
// previous_failure. A job without a detail keeps today's prompt.
func TestPromptShowsThePreviousFailureDetailAsWritten(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		const detail = "/status: \"maybe\" is not one of \"done\", \"blocked\"\n" +
			"contracts/job.v1.json: protected"
		raw := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		f := fakeClaude(t, replay{stdout: raw})
		cmd, job := jobFixture(t, f, 1)
		prev := contract.FailureClassInvalidOutput
		job.Spec.Agent.Inputs.PreviousFailure = &prev
		job.Spec.Agent.Inputs.PreviousFailureDetail = ptrTo(detail)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, "")
		prompt := string(read(t, runFile(job, "prompt.md")))
		eq(t, "prompt stdin", string(f.call(t, 1, "stdin")), prompt)
		inputs := strings.Index(prompt, "previous_failure")
		shown := strings.LastIndex(prompt, detail)
		if inputs < 0 || shown < 0 || shown < inputs {
			t.Fatalf("the prompt does not show the failure detail as written after the stage inputs:\n%s", prompt)
		}
	})
}

func ptrTo[T any](v T) *T { return &v }
