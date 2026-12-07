package engine

import (
	"errors"
	"testing"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// The worker reads that a never-started run has no request out, and the capacity
// pass sends one before the end commits: the end is refused, and the worker looks
// again, so the run is not over while its request can still be granted.
func TestEndOfAStartingRunIsRefusedWhileItsRequestIsUnanswered(t *testing.T) {
	r := runReport{
		record: contract.StageRunRecord{State: contract.StageRunStateStarting},
		run:    capacityRun{Run: broker.Run{State: contract.StageRunStateStarting, Pending: true}},
	}
	// The refusal precedes every use of the writer.
	_, err := (*writer)(nil).applyEnd(t.Context(), r, contract.EventPayloadStageRunEnded{})
	if !errors.Is(err, errCharged) {
		t.Fatalf("applyEnd = %v, want %v", err, errCharged)
	}
}

// Core takes no first observation of an ended run, so only a run that is over
// and never carried a reservation has its request settled instead.
func TestOnlyAnEndedRunThatNeverCarriedAReservationSettlesItsRequest(t *testing.T) {
	held := &broker.Observation{Status: contract.BrokerStatusHeld}
	for _, c := range []struct {
		name string
		run  capacityRun
		want bool
	}{
		{"failed, nothing recorded", capacityRun{Run: broker.Run{State: contract.StageRunStateFailed}}, true},
		{"failed, started", capacityRun{Run: broker.Run{State: contract.StageRunStateFailed}, started: true}, false},
		{"failed, observed", capacityRun{Run: broker.Run{State: contract.StageRunStateFailed, Capacity: held}}, false},
		{"starting", capacityRun{Run: broker.Run{State: contract.StageRunStateStarting}}, false},
		{"stopping", capacityRun{Run: broker.Run{State: contract.StageRunStateStopping}}, false},
	} {
		if got := c.run.neverCarried(); got != c.want {
			t.Errorf("%s: neverCarried = %v, want %v", c.name, got, c.want)
		}
	}
}
