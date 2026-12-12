package task

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// failureClassOf is a run's failure class, or "none".
func failureClassOf(rec *contract.StageRunRecord) contract.FailureClass {
	if rec.FailureClass == nil {
		return "none"
	}
	return *rec.FailureClass
}

// A limit failure waits for its account only when it names a reset after the end's own time. Without one, or with
// one at or before that time, it is a protocol_error that drops the limit's signature and opens a failure gate at
// once; one second after the end is the first reset that resumes the run, keeping the signature.
func TestALimitRetriesOnlyOnAResetAfterItsEnd(t *testing.T) {
	for name, reset := range map[string]*time.Duration{
		"no reset": nil, "at the end": ptr(time.Duration(0)), "a second before": ptr(-time.Second), "hours before": ptr(-5 * time.Hour),
	} {
		t.Run(name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			run := d.startedExecute()
			var at *contract.Timestamp
			if reset != nil {
				at = ptr(formatUTC(d.now.Add(*reset)))
			}
			d.accept(d.endedFailed(run, contract.FailureClassLimit, at))
			rec := d.run(run)
			if rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassProtocolError || rec.FailureSignature != nil {
				t.Fatalf("run class %s keeping a signature %v; want protocol_error with none", failureClassOf(rec), rec.FailureSignature != nil)
			}
			if len(d.state.Runs) != 1 || len(d.state.Gates) != 1 || d.state.Gates[0].Kind != contract.GateKindFailure ||
				d.state.Gates[0].Context.FailureSignature != nil {
				t.Fatalf("%d runs, gates %+v; want no retry and one failure gate naming no signature", len(d.state.Runs), d.state.Gates)
			}
		})
	}
	t.Run("a second after", func(t *testing.T) {
		d := newApplyDriver(t, testEnv(t, false))
		run := d.startedExecute()
		reset := formatUTC(d.now.Add(time.Second))
		d.accept(d.endedFailed(run, contract.FailureClassLimit, &reset))
		if rec := d.run(run); rec.FailureClass == nil || *rec.FailureClass != contract.FailureClassLimit || rec.FailureSignature == nil {
			t.Fatalf("run class %s keeping a signature %v; want limit keeping it", failureClassOf(rec), rec.FailureSignature != nil)
		}
		retry := d.run(d.newestRun())
		if len(d.state.Gates) != 0 || retry.Attempt != 2 || retry.RetryAfter == nil || *retry.RetryAfter != reset ||
			retry.ResumedFrom == nil || *retry.ResumedFrom != run {
			t.Fatalf("retry %+v, gates %d; want attempt 2 resumed from %s after %s and no gate", retry, len(d.state.Gates), run, reset)
		}
	})
}
