package step8_test

import (
	"testing"
	"time"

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

// G-2b, G-2g. A transitioning job keeps the reservation charged after the
// stop is dispatched. The stop seals entry before the job can activate.
func TestCancelTimedOutStartWaitsForLateJob(t *testing.T) {
	for _, late := range []bool{false, true} {
		name := "cancel-pending-job"
		if late {
			name = "late-job-enters-launcher"
		}
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				b.units.startMode = "hold"
				b.units.lateJob = late
				j := b.start(b.intake("timeout-cancel"), "execute")
				b.until("in-flight start job", func() bool { return b.units.live(unitName(j)) })
				b.noEnd(j)
				want(t, b.countEvent(j, "stage_run.started"), 0)
				b.cancel(j.TaskID)
				b.stopping(j, "cancel")
				b.checkReleaseAfterQuiescence(j)
				stop := b.stop(j)
				if late {
					b.until("stop attempted to cancel the transitioning job", func() bool {
						return b.units.callCounts().cancels > 0
					})
					must(t, b.e.ReconcileCapacity(t.Context()))
					want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
					want(t, b.server.releaseCount(), 0)
					b.noEnd(j)
					want(t, b.units.live(unitName(j)), true)
					b.units.activate(j)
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

// G-2b, G-2g, X-34. Force the submitted job to enter before stop dispatch,
// on either side of the cancel commit. Exercise both a live payload that
// the stop drains and a payload that exits before the stop can be claimed.
// INV-17
func TestSubmittedJobActivatesBeforeStopDispatch(t *testing.T) {
	for _, order := range []string{"started-first", "cancel-first"} {
		t.Run(order, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				b.units.startMode = "hold"
				j := b.start(b.intake("late-before-stop-dispatch"), "execute")
				b.until("submitted systemd job", func() bool { return b.units.live(unitName(j)) })
				want(t, b.countEvent(j, "stage_run.started"), 0)
				if order == "cancel-first" {
					b.cancel(j.TaskID)
					b.stopping(j, "cancel")
					want(t, b.commandState(j, "stop_job"), "pending")
				}
				b.units.activate(j)
				b.invocation(j)
				if order == "started-first" {
					b.started(j, false, true, 1)
					b.cancel(j.TaskID)
					b.stopping(j, "cancel")
				}
				must(t, b.e.ReconcileCapacity(t.Context()))
				want(t, b.commandState(j, "stop_job"), "pending")
				want(t, b.units.stopped(j), false)
				want(t, b.server.releaseCount(), 0)
				b.noEnd(j)
				if order == "cancel-first" {
					b.interrupt(j)
					b.waitInactive(j)
					time.Sleep(time.Second)
					b.stopping(j, "cancel")
					want(t, b.commandState(j, "stop_job"), "pending")
					want(t, b.capacity(j).Capacity.Status, contract.BrokerStatusHeld)
				}

				b.checkReleaseAfterQuiescence(j)
				stop := b.stop(j)
				if order == "started-first" {
					b.until("stop reached the late unit", func() bool { return b.units.stopped(j) })
					must(t, b.e.ReconcileCapacity(t.Context()))
					want(t, b.units.live(unitName(j)), true)
					want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
					want(t, b.capacity(j).Capacity.Status, contract.BrokerStatusHeld)
					want(t, b.server.releaseCount(), 0)
					b.noEnd(j)
					b.interrupt(j)
				}
				b.cancelled(j, "stopped", "", 1)
				if order == "cancel-first" {
					want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
					want(t, scalar[contract.UUID](t, b.peer, `SELECT causation_id FROM events
WHERE stage_run_id=? AND kind='stage_run.started'`, j.StageRunID), stop.ID)
				}
				want(t, b.terminalCommand(j), stop.ID)
				want(t, b.commandState(j, "start_job"), "cancelled")
				want(t, b.commandState(j, "stop_job"), "done")
				want(t, b.countEvent(j, "stage_run.started"), 1)
				b.settled(j, "released")
				want(t, b.server.releaseCount(), 1)
				want(t, b.units.callCounts().starts, 1)
				want(t, b.process.count(), 1)
			})
		})
	}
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
