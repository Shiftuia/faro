package step3_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// Task 124767, AC-1: a check placed on the host asks its broker to be granted at once or declined. A decline (the
// reservation ended on its wait timeout while the run is still starting, never held) is no outcome of the check: the run
// stops with stop_cause not_placed and ends stopped whatever its stop reports, with no failure class, no gate and no
// retry consumed, and a fresh run of the check is derived at once to wait in faro for the first executor with room,
// without previous_failure or retry_after. capacity_lost stays for a reservation that was held and then lost.

var causeNotPlaced = ptr(contract.StopCauseNotPlaced)

// declineOnHost admits check on the host and reports the broker's decline of its request: the run stops
// not_placed with one stop_job and nothing else.
func declineOnHost(t *testing.T, d *devWorld, check contract.UUID) {
	t.Helper()
	d.advance(time.Second)
	admitPlaced(t, d, check, "host")
	d.advance(time.Second)
	gen, rev := d.nextRev(check)
	res := d.accept(d.observed(check, gen, rev, capacityTimedOut))
	d.mustRun(check, contract.StageRunStateStopping, causeNotPlaced)
	onlyCommand(t, res.out, contract.CommandKindStopJob, check, contract.StopCauseNotPlaced)
	if n := len(derivedOf[contract.EventPayloadStageRunCreated](res.out)) + len(derivedOf[contract.EventPayloadGateOpened](res.out)); n != 0 {
		t.Fatalf("the decline derived %d runs or gates, want none before the stop ends: %s", n, describe(res.in, res.out))
	}
}

// endNotPlaced ends the declined check with its stop's report and returns the fresh check run derived with it.
func endNotPlaced(t *testing.T, d *devWorld, check contract.UUID, report task.Input) contract.UUID {
	t.Helper()
	d.advance(10 * time.Second)
	res := d.accept(report)
	d.mustRun(check, contract.StageRunStateStopped, causeNotPlaced)
	if fc := d.run(check).FailureClass; fc != nil {
		t.Fatalf("a declined check recorded failure_class %s, want none", *fc)
	}
	d.mustTask(contract.TaskStateRunning)
	if gates := derivedOf[contract.EventPayloadGateOpened](res.out); len(gates) != 0 {
		t.Fatalf("a declined check opened %d gates, want none", len(gates))
	}
	created := derivedOf[contract.EventPayloadStageRunCreated](res.out)
	if len(created) != 1 || created[0].Stage != "check" || created[0].Kind != contract.StageKindCheck {
		t.Fatalf("want one fresh check run derived with the stop's end, got %+v", created)
	}
	if c := created[0]; c.Inputs.PreviousFailure != nil || c.RetryAfter != nil || c.ResumedFrom != nil || c.Inputs.GateAnswer != nil {
		t.Fatalf("the fresh check run carries %+v, want no previous_failure, retry_after, resumed_from or gate answer", c)
	}
	return d.next(check, "check")
}

// stopEndedFail is run's failed end of class, reported by its stop_job.
func stopEndedFail(d *devWorld, run contract.UUID, class contract.FailureClass, sig contract.SHA256) task.Input {
	return byCommand(d.endedFail(run, class, sig, nil), d.stopJob[run])
}

// grantedThenLost admits check on the host, starts it under a granted reservation and reports that reservation
// revoked: the run stops capacity_lost and ends failed(capacity_lost) with sig.
func grantedThenLost(t *testing.T, d *devWorld, check contract.UUID, sig contract.SHA256) result {
	t.Helper()
	d.advance(time.Second)
	admitPlaced(t, d, check, "host")
	d.advance(time.Second)
	d.accept(d.started(check, d.newLeaseRef(check)))
	d.advance(time.Minute)
	gen, rev := d.nextRev(check)
	d.accept(d.observed(check, gen, rev, capacityLost))
	d.mustRun(check, contract.StageRunStateStopping, causeLost)
	d.advance(10 * time.Second)
	res := d.accept(stopEndedFail(d, check, contract.FailureClassCapacityLost, sig))
	d.mustRun(check, contract.StageRunStateFailed, causeLost)
	return res
}

func TestADeclinedHostCheckEndsNotPlacedAndWaitsForPlacementAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		report func(d *devWorld, run contract.UUID) task.Input
	}{
		{"its stop reports stopped", func(d *devWorld, run contract.UUID) task.Input { return d.endedStopped(run) }},
		{"its stop reports the wrapper's capacity_lost", func(d *devWorld, run contract.UUID) task.Input {
			return stopEndedFail(d, run, contract.FailureClassCapacityLost, d.sig())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := placedDevWorld(t)
			check := toCheck(t, d)
			declineOnHost(t, d, check)
			fresh := endNotPlaced(t, d, check, tc.report(d, check))
			if r := d.run(fresh); r.State != contract.StageRunStateWaiting || r.Attempt != d.run(check).Attempt+1 {
				t.Fatalf("fresh check run is %s#%d %s, want the next attempt waiting", r.Stage, r.Attempt, r.State)
			}
			// The fresh run is placed again like any waiting check.
			d.advance(time.Second)
			if job := admitPlaced(t, d, fresh, "mini"); job.Placement == nil || *job.Placement != "mini" {
				t.Fatalf("fresh check placement %v, want mini", job.Placement)
			}
		})
	}
}

// Declines neither count in a check's retry ladder nor break its streak: any number of them before a granted
// reservation is lost still leaves that loss its one retry, and a decline between two losses still makes the second
// the streak's second, which opens the failure gate.
func TestADeclinedHostCheckConsumesNoRetry(t *testing.T) {
	t.Run("declines count nothing", func(t *testing.T) {
		d := placedDevWorld(t)
		check := toCheck(t, d)
		for range 3 {
			declineOnHost(t, d, check)
			check = endNotPlaced(t, d, check, d.endedStopped(check))
		}
		res := grantedThenLost(t, d, check, d.sig())
		mustRetry(t, d.world, res, check, contract.FailureClassCapacityLost, retryWant{attempt: 5, resumedFrom: false})
	})
	t.Run("a decline breaks no streak", func(t *testing.T) {
		d := placedDevWorld(t)
		check := toCheck(t, d)
		res := grantedThenLost(t, d, check, d.sig())
		check = mustRetry(t, d.world, res, check, contract.FailureClassCapacityLost, retryWant{attempt: 2, resumedFrom: false})
		declineOnHost(t, d, check)
		check = endNotPlaced(t, d, check, d.endedStopped(check))
		sig := d.sig()
		res = grantedThenLost(t, d, check, sig)
		mustFailureGate(t, d.world, res, check, contract.FailureClassCapacityLost, sig)
	})
}

// Only a starting check's reservation that ended on its wait timeout unheld is a decline: a starting check's reservation
// lost for another reason or after it was held, a running check's, and any other run's are capacity losses.
func TestOnlyADeclinedRequestIsNotPlaced(t *testing.T) {
	t.Run("a starting check's reservation expired", func(t *testing.T) {
		d := placedDevWorld(t)
		check := toCheck(t, d)
		d.advance(time.Second)
		admitPlaced(t, d, check, "host")
		gen, rev := d.nextRev(check)
		d.accept(d.observed(check, gen, rev, capacityExpired))
		d.mustRun(check, contract.StageRunStateStopping, causeLost)
	})
	t.Run("a starting check's held reservation timed out", func(t *testing.T) {
		d := placedDevWorld(t)
		check := toCheck(t, d)
		d.advance(time.Second)
		admitPlaced(t, d, check, "host")
		gen, rev := d.nextRev(check)
		d.accept(d.observed(check, gen, rev, capacityHeld))
		gen, rev = d.nextRev(check)
		d.accept(d.observed(check, gen, rev, capacityTimedOut))
		d.mustRun(check, contract.StageRunStateStopping, causeLost)
	})
	t.Run("a running check's reservation timed out", func(t *testing.T) {
		d := placedDevWorld(t)
		check := toCheck(t, d)
		d.advance(time.Second)
		admitPlaced(t, d, check, "host")
		d.accept(d.started(check, d.newLeaseRef(check)))
		gen, rev := d.nextRev(check)
		d.accept(d.observed(check, gen, rev, capacityTimedOut))
		d.mustRun(check, contract.StageRunStateStopping, causeLost)
	})
	t.Run("a starting implement run's reservation timed out", func(t *testing.T) {
		d := placedDevWorld(t)
		_, impl := v9Tests(t, d)
		d.admit(impl)
		gen, rev := d.nextRev(impl)
		d.accept(d.observed(impl, gen, rev, capacityTimedOut))
		d.mustRun(impl, contract.StageRunStateStopping, causeLost)
	})
}
