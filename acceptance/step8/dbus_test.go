package step8_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// G-2g. A timeout carries no liveness decision. Both probes are required
// before attaching, collecting a completed payload, or reporting absence.
func TestStartTimeoutReconcilesJobAndUnit(t *testing.T) {
	for _, mode := range []string{"attach", "collect", "absent"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				b.units.startMode = mode
				if mode == "collect" {
					b.units.startMode, b.units.badProbe = "attach", true
				}
				j := b.start(b.intake("uncertain-dbus"), "execute")
				b.until("D-Bus start", func() bool { return b.units.callCounts().starts == 1 })
				switch mode {
				case "attach":
					b.until("attachment to the live unit", func() bool { return b.state(j) == "running" })
					b.noEnd(j)
					b.finish(j)
				case "collect":
					b.until("liveness alert", func() bool { return b.alert(j, "liveness_query_failed") == 1 })
					b.finish(j)
					b.waitInactive(j)
					b.noEnd(j)
					want(t, b.server.releaseCount(), 0)
					b.units.setBadProbe(false)
				case "absent":
					b.terminal(j, "failed", "spawn_error")
					b.noPayload(j)
					b.settled(j, "released")
				}
				if mode != "absent" {
					b.terminal(j, "succeeded", "")
					b.hasResult(j)
					want(t, b.countEvent(j, "stage_run.started"), 1)
					want(t, b.process.count(), 1)
				}
				counts := b.units.callCounts()
				if counts.lists == 0 || counts.lookups == 0 {
					t.Fatal("ambiguous start was resolved without both systemd probes")
				}
				want(t, counts.starts, 1)
				want(t, b.server.releaseCount(), 1)
			})
		})
	}
}

// G-2b, G-2g. Release fences a late unit whose start crossed D-Bus before
// stop. The job still prevents a terminal event until reconciliation.
func TestCancelTimedOutStartWaitsForLateJob(t *testing.T) {
	for _, late := range []bool{false, true} {
		name := "cancel-pending-job"
		if late {
			name = "late-job-enters-launcher"
		}
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				b.units.startMode = "hold"
				b.units.lateJob = late
				j := b.start(b.intake("timeout-cancel"), "execute")
				b.until("in-flight start job", func() bool { return b.units.live(unitName(j)) })
				b.noEnd(j)
				want(t, b.countEvent(j, "stage_run.started"), 0)
				b.cancel(j.TaskID)
				b.stopping(j, "cancel")
				stop := b.stop(j)
				if late {
					b.settled(j, "released")
					b.noEnd(j)
					want(t, b.units.live(unitName(j)), true)
					b.units.lateEntry(j)
				}
				b.cancelled(j, "stopped", "", 1)
				b.settled(j, "released")
				want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
				want(t, b.commandState(j, "start_job"), "cancelled")
				want(t, b.terminalCommand(j), stop.ID)
				b.noPayload(j)
				counts := b.units.callCounts()
				if counts.cancels == 0 || counts.lists == 0 || counts.lookups == 0 {
					t.Fatal("stop did not reconcile the in-flight D-Bus request")
				}
			})
		})
	}
}

// G-2b, G-2g. The manager has already accepted the start and
// cannot cancel it once it is transitioning. Exercise entry after cancel
// commits while the stop's recovered start and the release are still due.
func TestSubmittedJobCannotEnterBetweenCancelAndRelease(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		t := b.t
		b.units.startMode, b.units.lateJob = "hold", true
		j := b.start(b.intake("late-before-release"), "execute")
		b.until("submitted systemd job", func() bool { return b.units.live(unitName(j)) })
		b.cancel(j.TaskID)
		b.stopping(j, "cancel")
		resume := make(chan struct{})
		b.holdStarted, b.resumeStarted = true, resume
		stop := b.stop(j)
		b.waitStartedReport()
		want(t, b.server.releaseCount(), 0)
		b.noEnd(j)

		if b.units.live(unitName(j)) {
			b.units.activate(j)
			b.pump()
		}
		b.noPayload(j)
		close(resume)
		b.cancelled(j, "stopped", "", 1)
		want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
		want(t, b.terminalCommand(j), stop.ID)
		b.settled(j, "released")
		want(t, b.units.callCounts().starts, 1)
		b.noPayload(j)
	})
}

// G-2g. A timed-out job becomes a live unit while liveness reads fail.
// The stop must retry those reads, stop the unit, and wait for inactivity.
func TestCancelAfterAmbiguousStartBecomesLive(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		b.units.startMode, b.units.badProbe = "hold", true
		j := b.start(b.intake("timeout-active-cancel"), "execute")
		b.until("in-flight start job", func() bool { return b.units.live(unitName(j)) })
		b.units.activate(j)
		b.invocation(j)
		b.cancel(j.TaskID)
		b.stop(j)
		b.noEnd(j)
		want(t, b.units.live(unitName(j)), true)
		b.units.setBadProbe(false)
		b.until("reconciled unit received SIGTERM", func() bool { return b.units.stopped(j) })
		b.noEnd(j)
		b.interrupt(j)
		b.cancelled(j, "stopped", "", 1)
		b.settled(j, "released")
		want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
		want(t, b.process.count(), 1)
	})
}

// L-5, R-3. These launcher codes are evidence about the reservation only
// before the fake payload enters. They cannot be classified as lost.
func TestLauncherRefusalWithoutPayload(t *testing.T) {
	for _, tc := range launcherCases {
		t.Run(tc.name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				b.server.refuseEntry = tc.code
				j := b.start(b.intake("launcher-refusal"), "execute")
				b.until("launcher classified or capacity stop queued", func() bool {
					return b.state(j) == string(contract.StageRunStateStopping) || b.countEvent(j, "stage_run.ended") == 1
				})
				if b.state(j) == "stopping" {
					b.stop(j)
				}
				b.terminal(j, "failed", tc.failure)
				b.noPayload(j)
				b.settled(j, tc.reason)
				if tc.failure == "spawn_error" {
					want(t, b.server.releaseCount(), 1)
				}
			})
		})
	}
}

var launcherCases = []struct {
	name            string
	code            int
	failure, reason string
}{
	{"L-5-stale", wire.ExitLeaseLost, "capacity_lost", "revoked"},
	{"R-3-unavailable", wire.ExitUnavailable, "spawn_error", "released"},
	{"bad-invocation", wire.ExitUsage, "spawn_error", "released"},
}

// The L-5 and R-3 launcher meanings apply before payload entry. The same exit
// codes from a confirmed payload keep their typed result classification.
func TestPayloadExitCodesDoNotImpersonateLauncher(t *testing.T) {
	for _, tc := range launcherCases {
		t.Run(tc.name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				j := b.start(b.intake("payload-exit-code"), "execute")
				b.started(j, false, true, 1)
				b.units.payloadExit(j, tc.code)
				b.failInvocation(j, tc.code)
				b.terminal(j, "failed", "protocol_error")
				b.settled(j, "released")
				want(t, b.process.count(), 1)
			})
		})
	}
}
