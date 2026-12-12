package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A capacity observation stops a running run only for a loss Faro did not cause: Faro's own release, and a view
// that still holds, are stored with no stop and the run ends as usual; any other loss stops the run with one stop_job.
func TestOnlyALossFaroDidNotCauseStopsARunningRun(t *testing.T) {
	released, expired, revoked := contract.BrokerReasonReleased, contract.BrokerReasonExpired, contract.BrokerReasonRevoked
	for _, tc := range []struct {
		status contract.BrokerStatus
		reason *contract.BrokerReason
		stops  bool
	}{
		{contract.BrokerStatusEnded, &released, false},
		{contract.BrokerStatusLost, &released, false},
		{contract.BrokerStatusHeld, nil, false},
		{contract.BrokerStatusLost, &expired, true},
		{contract.BrokerStatusLost, &revoked, true},
		{contract.BrokerStatusLost, nil, true},
	} {
		d := newApplyDriver(t, testEnv(t, false))
		run, ref := d.startedExecute(), brokerRef("primary")
		d.accept(d.started(run, &ref))
		in := d.observed(run, ref, 1)
		p := in.Payload.(contract.EventPayloadStageRunCapacityObserved)
		p.Capacity.Status, p.Capacity.Reason = tc.status, tc.reason
		in.Payload = p
		out := d.accept(in)
		rec, name := d.run(run), string(tc.status)
		if tc.reason != nil {
			name += "/" + string(*tc.reason)
		}
		if rec.Capacity == nil || rec.Capacity.Status != tc.status {
			t.Fatalf("%s: view %+v not stored", name, rec.Capacity)
		}
		stopped := rec.State == contract.StageRunStateStopping && rec.StopCause != nil &&
			*rec.StopCause == contract.StopCauseCapacityLost && len(out.Commands) == 1 &&
			out.Commands[0].Record.Kind == contract.CommandKindStopJob
		if tc.stops {
			if !stopped {
				t.Fatalf("%s: run %s with commands %+v; want stopping(capacity_lost) and one stop_job", name, rec.State, out.Commands)
			}
			continue
		}
		if rec.State != contract.StageRunStateRunning || len(out.Commands) != 0 {
			t.Fatalf("%s: run %s with commands %+v; want it running with no command", name, rec.State, out.Commands)
		}
		d.accept(d.endedWith(run, testResult, researchDone()))
		if next := d.run(d.newestRun()); next.Stage != "deliver" {
			t.Fatalf("%s: the run did not end as usual after the view; newest run is %s", name, next.Stage)
		}
	}
}
