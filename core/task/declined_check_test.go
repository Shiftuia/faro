package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A check run an earlier version stopped as not_placed is no outcome of the check, so it neither counts in a failure
// streak nor breaks one, while a capacity loss stays a failure that does.
func TestAHistoricNotPlacedRunIsNoOutcomeOfTheCheck(t *testing.T) {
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

// A not_placed stop a daemon of an earlier version left in flight still ends as no outcome: the task keeps running
// with a fresh run of the stage instead of being cancelled.
func TestAnInFlightNotPlacedStopRequeuesTheStageAfterAnUpgrade(t *testing.T) {
	r := newHaltRig(t)
	r.apply(contract.EventKindTaskClaimed, nil, haltSys, contract.EventPayloadTaskClaimed{Stage: "execute"})
	first := r.lastRun().ID
	r.apply(contract.EventKindStageRunAdmitted, &first, haltSys, contract.EventPayloadStageRunAdmitted{Route: haltRoute})
	notPlaced := contract.StopCauseNotPlaced
	last := &r.state.Runs[len(r.state.Runs)-1].Record
	last.State, last.StopCause = contract.StageRunStateStopping, &notPlaced

	r.apply(contract.EventKindStageRunEnded, &first, haltSys, stoppedPayload())

	if got := r.state.Task.Record.State; got == contract.TaskStateCancelled || len(r.state.Runs) != 2 {
		t.Fatalf("after the not_placed stop ended: task %s with %d runs, want it still running with a fresh run", got, len(r.state.Runs))
	}
	if rec := r.state.Runs[0].Record; rec.State != contract.StageRunStateStopped {
		t.Errorf("the stopped run is %s, want stopped", rec.State)
	}
	if rec := r.lastRun(); rec.State != contract.StageRunStateWaiting {
		t.Errorf("the fresh run is %s, want waiting", rec.State)
	}
}
