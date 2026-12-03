package step9_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/resultschema"
)

// triageResult points job at the acceptance fixture schema result.triage.v1, which no Go code names: the job carries
// its id, digest, bytes and derived wire, as the start job of a declared stage does.
func triageResult(t *testing.T, job *contract.Job) {
	t.Helper()
	const file = "result.triage.v1.json"
	raw := read(t, filepath.Join("..", "results", "testdata", "second", "schemas", file))
	s, err := resultschema.Parse(file, raw)
	must(t, err)
	job.Spec.Agent.Result = contract.AgentSpecResult{ID: s.ID(), SHA256: s.SHA256(), Schema: string(raw), Wire: string(s.Wire())}
}

func withOutput(t *testing.T, raw []byte, body string) []byte {
	t.Helper()
	return changeResult(t, raw, func(event map[string]json.RawMessage) { event["structured_output"] = json.RawMessage(body) })
}

// The worker validates a candidate once, against the schema its job names: the CLI gets that job's wire, a candidate
// breaking the schema's text rule gets one repair naming the path, a fitting repair is the result, and a second miss
// ends invalid_output with the violations.
func TestWorkerValidatesAgainstTheJobSchema(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		const (
			unfit = `{"status":"accepted","label":"two\nlines","reason":"Fine.","tags":[],"question":null}`
			fits  = `{"status":"accepted","label":"ok","reason":"Fine.","tags":["a"],"question":null}`
		)
		for _, tc := range []struct {
			name   string
			repair string
			class  contract.FailureClass
		}{
			{"repaired", fits, ""},
			{"still unfit", unfit, contract.FailureClassInvalidOutput},
		} {
			t.Run(tc.name, func(t *testing.T) {
				first := withOutput(t, forSession(fixture(t, "structured-ok"), "a1"), unfit)
				second := withOutput(t, forSession(fixture(t, "resume-ok"), "a1"), tc.repair)
				f := fakeClaude(t, replay{stdout: first}, replay{stdout: second})
				cmd, job := jobFixture(t, f, 1)
				triageResult(t, &job)
				_, state, _ := runWorker(t, f, cmd, job, &unitFake{})

				f.count(t, 2)
				wire := parseObject(t, []byte(job.Spec.Agent.Result.Wire))
				for n := 1; n <= 2; n++ {
					got := parseObject(t, []byte(flag(t, f.argv(t, n), "--json-schema")))
					eq(t, "native schema is the job's wire", string(encode(t, got)), string(encode(t, wire)))
				}
				eq(t, "repair invocation kind", exitRecord(t, job).Invocations[1].Kind, contract.InvocationKindRepair)
				eq(t, "repair prompt has typed errors", hasValidatorErrors(f.call(t, 2, "stdin")), true)
				if tc.class != "" {
					eq(t, "terminal state", state.end.State, contract.TerminalStageRunStateFailed)
					eq(t, "failure class", state.end.Failure.Class, tc.class)
					label := func(v contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool { return v.Path == "/label" }
					eq(t, "violation at /label", slices.ContainsFunc(state.end.Failure.ValidatorErrors, label), true)
					assertNoResult(t, job)
					return
				}
				eq(t, "terminal state", state.end.State, contract.TerminalStageRunStateSucceeded)
				eq(t, "result schema", state.end.Result.Schema, contract.OutputContract("faro/result.triage.v1"))
				eq(t, "routing key", state.end.Result.RoutingKey, contract.StageOutcome("accepted"))
				eq(t, "result body", string(encode(t, state.end.Result.Body)), string(encode(t, parseObject(t, []byte(fits)))))
			})
		}
	})
}
