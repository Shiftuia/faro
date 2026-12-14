package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A check whose try-now request for host capacity was declined before anything ran is no outcome of the check: it
// is asked again at once and counts in no streak, while any other capacity loss of a check stays a failure.
func TestADeclinedHostRequestIsNoOutcomeOfTheCheck(t *testing.T) {
	lost := func(reason contract.BrokerReason) *contract.BrokerObservation {
		return &contract.BrokerObservation{Status: contract.BrokerStatusLost, Reason: &reason}
	}
	capacityLost, spawnError := contract.FailureClassCapacityLost, contract.FailureClassSpawnError
	started := contract.Timestamp("2026-12-13T09:00:00.000000000Z")
	failed := func(kind contract.StageKind, class *contract.FailureClass, capacity *contract.BrokerObservation, startedAt *contract.Timestamp) contract.StageRunRecord {
		return contract.StageRunRecord{Stage: "check", Kind: kind, State: contract.StageRunStateFailed, FailureClass: class,
			Capacity: capacity, StartedAt: startedAt}
	}
	for _, tc := range []struct {
		name string
		rec  contract.StageRunRecord
		want bool
	}{
		{"declined before it started", failed(contract.StageKindCheck, &capacityLost, lost(contract.BrokerReasonTimeout), nil), true},
		{"lost for another reason", failed(contract.StageKindCheck, &capacityLost, lost(contract.BrokerReasonExpired), nil), false},
		{"lost after it started", failed(contract.StageKindCheck, &capacityLost, lost(contract.BrokerReasonTimeout), &started), false},
		{"another failure class", failed(contract.StageKindCheck, &spawnError, lost(contract.BrokerReasonTimeout), nil), false},
		{"not a check", failed(contract.StageKindIntegrate, &capacityLost, lost(contract.BrokerReasonTimeout), nil), false},
		{"no observation", failed(contract.StageKindCheck, &capacityLost, nil, nil), false},
	} {
		if got := declined(tc.rec); got != tc.want {
			t.Errorf("%s: declined %v, want %v", tc.name, got, tc.want)
		}
	}

	runs := []Run{
		{Record: failed(contract.StageKindCheck, &spawnError, nil, nil)},
		{Record: failed(contract.StageKindCheck, &capacityLost, lost(contract.BrokerReasonTimeout), nil)},
		{Record: failed(contract.StageKindCheck, &capacityLost, lost(contract.BrokerReasonTimeout), nil)},
	}
	if streak := consecutiveFailures(runs, nil, "check"); len(streak) != 1 || *streak[0].FailureClass != spawnError {
		t.Fatalf("streak %+v, want the one real failure with the declined requests skipped", streak)
	}
}
