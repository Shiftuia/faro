package worker

import (
	"os"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestRepairPromptNamesBoundsOfClientOutputAndEnvelopeQuestion(t *testing.T) {
	envelope, err := os.ReadFile("../config/work-types/schemas/result.agent-run.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	output := `{"type":"object","additionalProperties":false,"required":["name"],"properties":{"name":{"type":"string","maxLength":12}}}`
	agent := contract.AgentSpec{Result: contract.AgentSpecResult{
		ID: "faro/result.agent-run.v1", Schema: string(envelope), OutputSchema: &output}}
	broken := []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: "/output/name", Keyword: "maxLength"}}

	got := withBounds(&agent, broken)
	if len(got) != 1 || got[0].Bound == nil || *got[0].Bound != 12 {
		t.Fatalf("withBounds = %+v, want the client schema's bound 12", got)
	}
}
