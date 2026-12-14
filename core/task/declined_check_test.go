package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A check whose grant-now request for host capacity was declined ends stopped(not_placed): no outcome of the check, so
// it neither counts in a failure streak nor breaks one, while a capacity loss after a grant stays a failure that does.
func TestADeclinedHostRequestIsNoOutcomeOfTheCheck(t *testing.T) {
	capacityLost, notPlaced := contract.FailureClassCapacityLost, contract.StopCauseNotPlaced
	lost := Run{Record: contract.StageRunRecord{Stage: "check", Kind: contract.StageKindCheck,
		State: contract.StageRunStateFailed, FailureClass: &capacityLost}}
	declined := Run{Record: contract.StageRunRecord{Stage: "check", Kind: contract.StageKindCheck,
		State: contract.StageRunStateStopped, StopCause: &notPlaced}}

	if streak := consecutiveFailures([]Run{declined, declined, lost, declined}, nil, "check"); len(streak) != 1 {
		t.Fatalf("streak of %d, want the one loss with the declines around it skipped", len(streak))
	}
	if streak := consecutiveFailures([]Run{lost, declined, lost}, nil, "check"); len(streak) != 2 {
		t.Fatalf("streak of %d, want both losses: a decline between them breaks nothing", len(streak))
	}
	if streak := consecutiveFailures([]Run{lost, declined}, nil, "check"); len(streak) != 1 {
		t.Fatalf("streak of %d after a decline, want the earlier loss still counted", len(streak))
	}
}
