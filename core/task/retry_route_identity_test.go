package task

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// failedForRetry ends a started execute run with class (a limit with a reset an hour on) and moves the clock past
// any backoff; it returns the failed run and the retry the ladder queued.
func (d *applyDriver) failedForRetry(class contract.FailureClass) (failed, retry contract.UUID) {
	d.t.Helper()
	failed = d.startedExecute()
	var reset *contract.Timestamp
	if class == contract.FailureClassLimit {
		reset = ptr(formatUTC(d.now.Add(time.Hour)))
	}
	d.accept(d.endedFailed(failed, class, reset))
	d.now = d.now.Add(2 * time.Hour)
	return failed, d.newestRun()
}

// A run that resumes a session, or retries a limit or a transient failure, is admitted only on its predecessor's
// route: the same cli, model, effort and account, whatever source the admission names (INV-13).
func TestAPinnedRetryIsAdmittedOnlyOnItsPredecessorsRoute(t *testing.T) {
	other := map[string]*contract.Route{"no route": nil}
	for name, edit := range map[string]func(r *contract.Route){
		"other account": func(r *contract.Route) { r.AccountID = "spare-account" },
		"other model":   func(r *contract.Route) { r.Model = "alternate-model" },
		"other effort":  func(r *contract.Route) { r.Effort = contract.EffortLow },
	} {
		r := driverRoute
		edit(&r)
		other[name] = &r
	}
	same := driverRoute
	same.Source = contract.RouteSourceResume
	for _, class := range []contract.FailureClass{contract.FailureClassLimit, contract.FailureClassTransient, contract.FailureClassLost} {
		t.Run(string(class), func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			_, retry := d.failedForRetry(class)
			for name, route := range other {
				out, err := Apply(d.state, d.admitted(retry, route, ""), d.env, d.ids)
				if got := rejectionOf(out); err != nil || got != contract.RejectReasonInvalidTransition {
					t.Errorf("admission with %s: rejection %q, err %v; want invalid_transition", name, got, err)
				}
			}
			d.accept(d.admitted(retry, &same, ""))
		})
	}
}

// A run resumed from a run the task does not hold is an inconsistent aggregate: admitting it fails closed whatever
// route the admission names.
func TestAdmittingARunResumedFromAnUnknownRunFailsClosed(t *testing.T) {
	spare := driverRoute
	spare.AccountID = "spare-account"
	for name, route := range map[string]*contract.Route{"same": &driverRoute, "other": &spare, "none": nil} {
		t.Run(name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			_, retry := d.failedForRetry(contract.FailureClassLimit)
			d.run(retry).ResumedFrom = ptr(contract.UUID("0193a1b2-7a5c-7000-8000-00000000ffff"))
			d.failClosed(d.admitted(retry, route, ""))
		})
	}
}
