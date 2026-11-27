package step3_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func TestAdmitChecksDeliveryRepoAndStageRoute(t *testing.T) {
	t.Run("execute needs a route", func(t *testing.T) {
		w := newWorld(t)
		w.accept(w.submitted())
		w.accept(w.claimed("execute"))
		run := w.last()
		in := w.admittedRoute(run, nil)
		expectValidEnvelope(t, in)
		w.reject(in, contract.RejectReasonInvalidTransition)
		w.mustRun(run, contract.StageRunStateWaiting, nil)
		w.accept(w.admitted(run, false))
	})
	for _, tc := range []struct {
		name   string
		repo   *contract.Key
		routed bool
	}{
		{"absent lease", nil, false},
		{"foreign repo lease", ptr(contract.Key("faro")), false},
		{"routed delivery", ptr(contract.Key("second-brain")), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			route := w.run(run).Route
			w.accept(w.endedOK(run, contract.StageOutcomeDone))
			delivery := w.last()
			in := w.admitted(delivery, false)
			p := in.Payload.(contract.EventPayloadStageRunAdmitted)
			if tc.repo != nil {
				p.RepoLease = &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: *tc.repo}
			}
			if tc.routed {
				p.Route = route
			}
			in.Payload = p
			expectValidEnvelope(t, in)
			w.reject(in, contract.RejectReasonInvalidTransition)

			in = w.admitted(delivery, true)
			res := w.accept(in)
			onlyCommand(t, res.out, contract.CommandKindStartJob, delivery, "")
			job := res.out.Commands[0].Payload.(contract.CommandPayloadStartJob).Job
			if job.FencingToken == nil || *job.FencingToken != in.Event.Seq || w.run(delivery).Route != nil {
				t.Fatalf("vault admit must use its own seq for fencing and have no route: %+v", job)
			}
		})
	}
}

func TestPinnedRetryWithNullPredecessorRouteFailsClosed(t *testing.T) {
	for _, class := range []contract.FailureClass{contract.FailureClassTransient, contract.FailureClassLimit, contract.FailureClassLost} {
		t.Run(string(class), func(t *testing.T) {
			for _, route := range []string{"foreign", "null"} {
				t.Run(route, func(t *testing.T) {
					w := newWorld(t)
					failed := w.toRunning()
					var reset *time.Time
					if class == contract.FailureClassLimit {
						reset = ptr(w.now.Add(time.Hour))
					}
					w.accept(w.endedFail(failed, class, w.sig(), reset))
					retry := w.last()
					w.advance(24 * time.Hour)
					w.find(failed).Route = nil // historical row from a route-free admission
					in := w.admitted(retry, false)
					p := in.Payload.(contract.EventPayloadStageRunAdmitted)
					if route == "foreign" {
						p.Route.AccountID = "claude-team"
					} else {
						p.Route = nil
					}
					in.Payload = p
					res := w.try(in)
					if res.err == nil {
						t.Fatalf("retry with a route-less predecessor must produce an error and zero output, got %s", describe(in, res.out))
					}
				})
			}
		})
	}
}

func TestBackoffRetryWithMissingPredecessorFailsClosed(t *testing.T) {
	w := newWorld(t)
	first := w.toRunning()
	w.accept(w.endedFail(first, contract.FailureClassTransient, w.sig(), nil))
	retry := w.last()
	rec := w.run(retry)
	if rec.Kind != contract.StageKindExecute || rec.State != contract.StageRunStateWaiting ||
		rec.Attempt != 2 || rec.RetryAfter == nil || rec.ResumedFrom != nil || len(w.state.Runs) != 2 {
		t.Fatalf("wanted a waiting execute attempt 2 with backoff and no resumed_from, got %+v", rec)
	}
	w.now = parseTS(t, *rec.RetryAfter)
	admit := w.admitted(retry, false)
	p := admit.Payload.(contract.EventPayloadStageRunAdmitted)
	p.Route.AccountID = "claude-team"
	admit.Payload = p
	expectValidEnvelope(t, admit)
	w.reject(admit, contract.RejectReasonInvalidTransition)

	// Reload the same waiting row after losing its failed predecessor.
	w.state.Runs = w.state.Runs[1:]
	admit = w.admitted(retry, false)
	admit.Payload = p
	if res := w.try(admit); res.err == nil {
		t.Fatalf("missing backoff predecessor must produce an error and zero output, got %s", describe(admit, res.out))
	}
}

func startPending(w *world) contract.UUID {
	w.accept(w.submitted())
	w.accept(w.claimed("execute"))
	run := w.last()
	w.accept(w.admitted(run, false))
	return run
}

func TestHostresIdentityIncludesSession(t *testing.T) {
	for _, stopping := range []bool{false, true} {
		name := "starting"
		if stopping {
			name = "stopping"
		}
		t.Run("view before ref/"+name, func(t *testing.T) {
			w := newWorld(t)
			run := startPending(w)
			if stopping {
				w.accept(w.cancelled())
			}
			lease := w.newLeaseRef(run)
			w.accept(w.observedLease(run, lease.LeaseID, 0, 1, contract.HostresLeaseStateGranted))
			start := w.started
			if stopping {
				start = w.startedByStop
			}
			other := *lease
			other.SessionID = uuid7(nsSession, 2)
			in := start(run, &other)
			expectValidEnvelope(t, in)
			w.reject(in, contract.RejectReasonInvalidTransition)
			w.accept(start(run, lease))
		})
	}
	for _, first := range []string{"started ref", "observed view"} {
		t.Run("observation after "+first, func(t *testing.T) {
			w := newWorld(t)
			run := startPending(w)
			ref := w.newLeaseRef(run)
			if first == "started ref" {
				w.accept(w.started(run, ref))
			} else {
				w.accept(w.observedLease(run, ref.LeaseID, 0, 1, contract.HostresLeaseStateGranted))
			}
			in := w.observedLease(run, ref.LeaseID, 1, 2, contract.HostresLeaseStateGranted)
			p := in.Payload.(contract.EventPayloadStageRunLeaseObserved)
			p.Lease.SessionID = uuid7(nsSession, 2)
			in.Payload = p
			expectValidEnvelope(t, in)
			w.reject(in, contract.RejectReasonStaleRun)
			w.accept(w.observedLease(run, ref.LeaseID, 1, 2, contract.HostresLeaseStateGranted))
		})
	}
}

func TestResolvedNullHostresRefRulesOutFirstObservation(t *testing.T) {
	w := newWorld(t)
	run := startPending(w)
	w.accept(w.cancelled())
	unresolved := w.clone()
	unresolved.accept(unresolved.observed(run, 0, 1, contract.HostresLeaseStateGranted))

	resolved := w.startedByStop(run, nil)
	expectValidEnvelope(t, resolved)
	w.accept(resolved)
	w.mustRun(run, contract.StageRunStateStopping, ptr(contract.StopCauseCancel))
	w.reject(w.observed(run, 0, 1, contract.HostresLeaseStateGranted), contract.RejectReasonStaleRun)
}
