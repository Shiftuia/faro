package task

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// withFraction is t's whole second with the given fractional digits.
func withFraction(t time.Time, fraction string) contract.Timestamp {
	return contract.Timestamp(t.UTC().Format("2006-01-02T15:04:05") + "." + fraction + "Z")
}

// Timestamps carry at most nanoseconds: a tenth fractional digit in an input's time, a reported reset or a stored
// deadline is refused, and a deadline one nanosecond past the end it came from is kept to the nanosecond.
func TestRetryDeadlinesKeepNanosecondPrecision(t *testing.T) {
	limitAt := func(d *applyDriver, run contract.UUID, ts, reset contract.Timestamp) Input {
		in := d.endedFailed(run, contract.FailureClassLimit, &reset)
		in.Event.Ts = ts
		return in
	}
	t.Run("ten digits", func(t *testing.T) {
		for _, field := range []string{"input time", "reported reset"} {
			d := newApplyDriver(t, testEnv(t, false))
			run := d.startedExecute()
			ts, reset := withFraction(d.now, "000000000"), withFraction(d.now, "000000001")
			if field == "input time" {
				ts = withFraction(d.now, "0000000000")
			} else {
				reset = withFraction(d.now, "0000000001")
			}
			d.failClosed(limitAt(d, run, ts, reset))
		}
	})
	t.Run("one nanosecond before and at the deadline", func(t *testing.T) {
		d := newApplyDriver(t, testEnv(t, false))
		run := d.startedExecute()
		ts, reset := withFraction(d.now, "000000000"), withFraction(d.now, "000000001")
		d.accept(limitAt(d, run, ts, reset))
		retry := d.newestRun()
		if got := d.run(retry).RetryAfter; got == nil || *got != reset {
			t.Fatalf("retry deadline %v, want %s", got, reset)
		}
		early := d.admitted(retry, &driverRoute, "")
		early.Event.Ts = ts
		d.reject(early, contract.RejectReasonInvalidTransition)
		at := d.admitted(retry, &driverRoute, "")
		at.Event.Ts = reset
		d.accept(at)
	})
	t.Run("stored deadline with ten digits", func(t *testing.T) {
		d := newApplyDriver(t, testEnv(t, false))
		run := d.startedExecute()
		d.accept(d.endedFailed(run, contract.FailureClassLimit, ptr(formatUTC(d.now.Add(time.Second)))))
		retry := d.newestRun()
		d.run(retry).RetryAfter = ptr(withFraction(d.now, "0000000001"))
		d.failClosed(d.admitted(retry, &driverRoute, ""))
	})
	t.Run("whole-second backoff keeps the fraction", func(t *testing.T) {
		d := newApplyDriver(t, testEnv(t, false))
		run := d.startedExecute()
		in := d.endedFailed(run, contract.FailureClassTransient, nil)
		in.Event.Ts = withFraction(d.now, "123456789")
		d.accept(in)
		backoff := time.Duration(d.env.Config.Retry.TransientBackoffS[0]) * time.Second
		want := withFraction(d.now.Add(backoff), "123456789")
		if got := d.run(d.newestRun()).RetryAfter; got == nil || *got != want {
			t.Fatalf("retry deadline %v, want %s", got, want)
		}
	})
}
