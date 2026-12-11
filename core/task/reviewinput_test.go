package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestAReviewAfterARecheckReadsTheResultOfTheRunWhoseTreeItChecksOut(t *testing.T) {
	done := returnRun("1", "implement", contract.StageOutcomeDone, "a")
	recheck := returnRun("2", "implement", "recheck", "")
	review := Run{Record: contract.StageRunRecord{ID: "0193a1b2-0001-7000-8000-333333333333", Stage: "review"}}
	s := State{Runs: []Run{done, recheck, review}}
	from := []contract.Key{"implement"}

	if in := buildAgentInputs(s, 2, from, nil, nil); in.StageResult == nil || in.StageResult.StageRunID != recheck.Record.ID {
		t.Fatalf("without a checked-out run the newest result is the input, got %+v", in.StageResult)
	}
	src := latestOutputAmong(s.Runs, from)
	in := buildAgentInputs(s, 2, from, src, nil)
	if in.StageResult == nil || in.StageResult.StageRunID != done.Record.ID || in.StageResult.RoutingKey != contract.StageOutcomeDone {
		t.Fatalf("stage result = %+v, want the done run's that holds the checked-out tree", in.StageResult)
	}
}
