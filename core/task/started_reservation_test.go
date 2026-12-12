package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Once a run has observed its reservation, its started report must name it: a report naming no reservation is
// refused, in starting and in stopping alike, and the run stays open for the report that names it.
func TestAStartedReportNamingNoReservationAfterAnObservationIsRefused(t *testing.T) {
	ref := brokerRef("primary")
	for _, stopping := range []bool{false, true} {
		d := newApplyDriver(t, testEnv(t, false))
		run := d.startedExecute()
		if stopping {
			d.accept(d.cancelled())
		}
		d.accept(d.observed(run, ref, 1))
		d.reject(d.started(run, nil), contract.RejectReasonInvalidTransition)
		d.accept(d.started(run, &ref))
		if got := d.run(run).BrokerRef; got == nil || !sameRef(*got, ref) {
			t.Fatalf("stopping %v: recorded reference %v, want the observed one", stopping, got)
		}
	}
}
