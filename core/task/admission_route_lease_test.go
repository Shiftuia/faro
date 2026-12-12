package task

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// An agent stage is admitted only on a route; a deliver stage only holding its declared repo and never on a route,
// its start job fenced by the admission's own seq.
func TestAdmissionChecksTheStagesRouteAndRepoLease(t *testing.T) {
	t.Run("execute needs a route", func(t *testing.T) {
		d := newApplyDriver(t, testEnv(t, false))
		d.submit()
		run := d.claim("execute")
		d.reject(d.admitted(run, nil, ""), contract.RejectReasonInvalidTransition)
		d.accept(d.admitted(run, &driverRoute, ""))
	})
	for _, tc := range []struct {
		name  string
		route *contract.Route
		repo  contract.Key
	}{
		{"no repo lease", nil, ""},
		{"a foreign repo's lease", nil, "faro"},
		{"a route", &driverRoute, "second-brain"},
	} {
		t.Run("deliver refuses "+tc.name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			d.accept(d.endedWith(d.startedExecute(), testResult, researchDone()))
			run := d.newestRun()
			d.reject(d.admitted(run, tc.route, tc.repo), contract.RejectReasonInvalidTransition)
			in := d.admitted(run, nil, "second-brain")
			out := d.accept(in)
			if len(out.Commands) != 1 || out.Commands[0].Record.Kind != contract.CommandKindStartJob {
				t.Fatalf("admission commands %+v, want one start_job", out.Commands)
			}
			job := out.Commands[0].Payload.(contract.CommandPayloadStartJob).Job
			if job.FencingToken == nil || *job.FencingToken != in.Event.Seq || d.run(run).Route != nil {
				t.Fatalf("delivery admitted with fencing token %v and route %+v, want its own seq %d and no route",
					job.FencingToken, d.run(run).Route, in.Event.Seq)
			}
		})
	}
}

// A retry that must keep its predecessor's route cannot when that predecessor holds none (a route-free historical
// row): admission is an aggregate error, whatever route it proposes.
func TestRetryOfARoutelessPredecessorFailsClosed(t *testing.T) {
	for _, class := range []contract.FailureClass{contract.FailureClassTransient, contract.FailureClassLimit, contract.FailureClassLost} {
		for _, proposed := range []string{"foreign", "none"} {
			t.Run(string(class)+"/"+proposed, func(t *testing.T) {
				d := newApplyDriver(t, testEnv(t, false))
				failed := d.startedExecute()
				var reset *contract.Timestamp
				if class == contract.FailureClassLimit {
					reset = ptr(formatUTC(d.now.Add(time.Hour)))
				}
				d.accept(d.endedFailed(failed, class, reset))
				retry := d.newestRun()
				d.now = d.now.Add(24 * time.Hour)
				d.run(failed).Route = nil
				var route *contract.Route
				if proposed == "foreign" {
					route = ptr(driverRoute)
					route.AccountID = "spare-account"
				}
				d.failClosed(d.admitted(retry, route, ""))
			})
		}
	}
}

// A transient backoff retry is pinned to its failed predecessor's route; without that predecessor the aggregate
// is refused.
func TestBackoffRetryKeepsItsPredecessorsRoute(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	first := d.startedExecute()
	d.accept(d.endedFailed(first, contract.FailureClassTransient, nil))
	retry := d.newestRun()
	rec := d.run(retry)
	if rec.Attempt != 2 || rec.State != contract.StageRunStateWaiting || rec.RetryAfter == nil || rec.ResumedFrom != nil {
		t.Fatalf("retry %+v, want a waiting attempt 2 with a backoff and no resumed_from", rec)
	}
	at, err := parseUTC(*rec.RetryAfter)
	if err != nil {
		t.Fatal(err)
	}
	d.now = at
	foreign := driverRoute
	foreign.AccountID = "spare-account"
	d.reject(d.admitted(retry, &foreign, ""), contract.RejectReasonInvalidTransition)

	d.state.Runs = d.state.Runs[1:]
	d.failClosed(d.admitted(retry, &driverRoute, ""))
}
