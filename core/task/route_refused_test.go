package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A refused candidate stays refused across failures of other classes, or a stalled neighbour would hand the stage
// back to it forever; an answered gate starts over.
func TestARefusalHoldsUntilTheStageOpensAGate(t *testing.T) {
	run := func(id contract.UUID, model contract.Key, class contract.FailureClass) Run {
		return Run{Record: contract.StageRunRecord{
			ID: id, Stage: "implement", State: contract.StageRunStateFailed, FailureClass: &class,
			Route: &contract.Route{CLI: contract.CLIAgy, Model: model, AccountID: "a"},
		}}
	}
	runs := []Run{
		run("1", "refused", contract.FailureClassRouteIncompatible),
		run("2", "other", contract.FailureClassStalled),
		run("3", "other", contract.FailureClassLimit),
	}
	pair := contract.Candidate{CLI: contract.CLIAgy, Model: "refused", Effort: contract.EffortHigh}
	if !Refused(refusedCandidates(runs, nil, "implement"), pair) {
		t.Error("a later stall and limit forgot the refusal")
	}
	gated := contract.UUID("2")
	if Refused(refusedCandidates(runs, []contract.GateRecord{{StageRunID: &gated}}, "implement"), pair) {
		t.Error("the refusal outlived the gate")
	}
}
