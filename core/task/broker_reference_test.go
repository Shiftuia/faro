package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// brokerRef is an opaque broker reference; refs of the same length differing only in channel name different
// reservations.
func brokerRef(channel string) contract.BrokerRef {
	return contract.BrokerRef(`{"reservation":["0193a1b2-7a5c-7000-8000-00000000aaaa","` + channel + `"]}`)
}

func (d *applyDriver) started(run contract.UUID, ref *contract.BrokerRef) Input {
	return d.input(contract.EventKindStageRunStarted, &run, driverSystem, contract.EventPayloadStageRunStarted{
		Unit: "faro-run.service", RunDir: "runs/r1", BrokerRef: ref, Recovered: ref == nil,
	})
}

func (d *applyDriver) observed(run contract.UUID, ref contract.BrokerRef, version int) Input {
	return d.input(contract.EventKindStageRunCapacityObserved, &run, driverSystem, contract.EventPayloadStageRunCapacityObserved{
		Capacity: contract.BrokerObservation{Ref: ref, Version: version, Status: contract.BrokerStatusHeld},
	})
}

func (d *applyDriver) cancelled() Input {
	return d.input(contract.EventKindTaskCancelled, nil, driverOwner, contract.EventPayloadTaskCancelled{Reason: "not needed"})
}

// A run's reservation is its whole reference: once a run has observed or recorded one, a started report or an
// observation naming a reference that differs in any field is refused.
func TestBrokerReferenceComparesEveryField(t *testing.T) {
	primary, standby := brokerRef("primary"), brokerRef("standby")
	for _, stopping := range []bool{false, true} {
		name := "starting"
		if stopping {
			name = "stopping"
		}
		t.Run("started after an observation/"+name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			run := d.startedExecute()
			if stopping {
				d.accept(d.cancelled())
			}
			d.accept(d.observed(run, primary, 1))
			d.reject(d.started(run, &standby), contract.RejectReasonInvalidTransition)
			d.accept(d.started(run, &primary))
		})
	}
	for _, first := range []string{"started", "observed"} {
		t.Run("observation after "+first, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			run := d.startedExecute()
			if first == "started" {
				d.accept(d.started(run, &primary))
			} else {
				d.accept(d.observed(run, primary, 1))
			}
			d.reject(d.observed(run, standby, 2), contract.RejectReasonStaleRun)
			d.accept(d.observed(run, primary, 2))
		})
	}
}

// A stopping run whose started report resolved to no reservation can no longer take a first observation.
func TestResolvedNullBrokerRefRulesOutAFirstObservation(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	run := d.startedExecute()
	d.accept(d.cancelled())
	d.accept(d.started(run, nil))
	if rec := d.run(run); rec.State != contract.StageRunStateStopping || rec.StopCause == nil || *rec.StopCause != contract.StopCauseCancel {
		t.Fatalf("run %+v, want stopping on cancel", rec)
	}
	d.reject(d.observed(run, brokerRef("primary"), 1), contract.RejectReasonStaleRun)
}
