package step8_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// L-1, L-2, L-7. Expiry and revocation create one durable stop and keep
// retries behind termination. A claimed stop is recovered after SIGTERM.
func TestCapacityLossStopsBeforeRetry(t *testing.T) {
	for _, name := range []string{"L-1-expired", "L-2-restart-after-SIGTERM", "L-7-revoked"} {
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				j := b.start(b.intake("lose-capacity"), "execute")
				b.started(j, false, true, 1)
				reason := "revoked"
				if name == "L-1-expired" {
					b.shutdown()
					time.Sleep(16 * time.Second)
					b.server.endAll("draining", "session_expired")
					b.boot()
					reason = "expired"
				} else {
					b.server.endAll("revoked", "operator_revoke")
				}
				b.until("capacity loss", func() bool { return b.state(j) == "stopping" })
				b.stopping(j, "capacity_lost")
				want(t, *b.capacity(j).Capacity.Reason, contract.BrokerReason(reason))
				stop := b.stop(j)
				b.until("stop reached live unit", func() bool { return b.units.stopped(j) })
				want(t, b.units.live(unitName(j)), true)
				b.noEnd(j)
				want(t, scalar[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", j.TaskID), 1)
				if name == "L-2-restart-after-SIGTERM" {
					b.shutdown()
					b.interrupt(j)
					b.waitInactive(j)
					b.boot()
					want(t, b.stop(j).ID, stop.ID)
					want(t, b.attempts(j, "stop_job"), 2)
				} else {
					b.interrupt(j)
				}
				if reason == "expired" {
					b.waitInactive(j)
					b.server.endAll("expired", "session_expired")
				}
				b.terminal(j, "failed", "capacity_lost")
				b.settled(j, reason)
				b.retry(j, stop.ID)
				want(t, b.countEvent(j, "stage_run.started"), 1)
				want(t, b.process.count(), 1)
			})
		})
	}
}

// L-3. Only the claimed stop can finish a stopping run. Its grace result,
// successor and outbox closure appear together.
func TestGraceResultCompletesClaimedCapacityStop(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		t := b.t
		j := b.start(b.intake("loss-grace"), "execute")
		b.started(j, false, true, 1)
		b.server.endAll("revoked", "operator_revoke")
		b.until("pending capacity stop", func() bool { return b.state(j) == "stopping" })
		b.stopping(j, "capacity_lost")
		want(t, b.commandState(j, "stop_job"), "pending")
		commits := b.watchCommits(j)
		b.finish(j)
		b.waitInactive(j)
		time.Sleep(time.Second)
		b.noEnd(j)
		want(t, b.commandState(j, "stop_job"), "pending")
		stop := b.stop(j)
		b.terminal(j, "succeeded", "")
		b.hasResult(j)
		want(t, b.terminalCommand(j), stop.ID)
		want(t, b.commandState(j, "start_job"), "cancelled")
		want(t, b.commandState(j, "stop_job"), "done")
		want(t, b.attempts(j, "stop_job"), 1)
		commits.require(t, "stage_run.ended", "stage_run.created", "start_job:cancelled", "stop_job:done")
		ended := scalar[string](t, b.peer, "SELECT id FROM events WHERE stage_run_id=? AND kind='stage_run.ended'", j.StageRunID)
		want(t, scalar[int](t, b.peer, `SELECT count(*) FROM stage_runs r JOIN events e ON e.seq=r.created_seq
WHERE r.task_id=? AND r.stage='deliver' AND r.attempt=1 AND e.causation_id=?`, j.TaskID, ended), 1)
		want(t, scalar[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", j.TaskID), "running")
	})
}

// L-3b, L-3b2, L-3b3, L-3b4. The persisted cancel wins regardless of
// whether the worker collected a result, a failure, or completed delivery.
// INV-12
func TestCancelWinsAgainstGraceOutcome(t *testing.T) {
	for _, name := range []string{"result", "failure", "deliver", "already-stopping"} {
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				j := b.start(b.intake("grace-cancel"), "execute")
				b.started(j, false, true, 1)
				runCount := 1
				if name == "deliver" {
					b.finish(j)
					b.terminal(j, "succeeded", "")
					j = b.start(j.TaskID, "deliver")
					b.started(j, false, true, 1)
					runCount++
				}
				if name == "already-stopping" {
					b.server.endAll("revoked", "operator_revoke")
					b.until("capacity stop", func() bool { return b.state(j) == "stopping" })
					b.stopping(j, "capacity_lost")
				}
				b.cancel(j.TaskID)
				if name == "deliver" {
					want(t, scalar[string](t, b.peer, "SELECT pending_intent FROM tasks WHERE id=?", j.TaskID), "cancel")
					want(t, b.countEvent(j, "stage_run.ended"), 0)
					want(t, scalar[int](t, b.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", j.StageRunID), 0)
				} else {
					b.stopping(j, "cancel")
				}
				// Collect the result or failure under the owner of the run.
				var stop contract.CommandRecord
				if name != "deliver" {
					stop = b.stop(j)
					b.until("stop reached the running unit", func() bool { return b.units.stopped(j) })
				}
				if name == "failure" {
					b.failInvocation(j, 1)
				} else {
					b.finish(j)
				}
				switch name {
				case "failure":
					b.cancelled(j, "failed", "protocol_error", runCount)
				case "deliver":
					b.cancelled(j, "succeeded", "", runCount)
					want(t, scalar[string](t, b.peer, "SELECT routing_key FROM stage_runs WHERE id=?", j.StageRunID), "delivered")
				default:
					b.cancelled(j, "succeeded", "", runCount)
					b.hasResult(j)
				}
				if name != "deliver" {
					want(t, b.terminalCommand(j), stop.ID)
					want(t, b.commandState(j, "start_job"), "cancelled")
					want(t, b.commandState(j, "stop_job"), "done")
				}
				want(t, scalar[bool](t, b.peer, "SELECT pending_intent IS NULL FROM tasks WHERE id=?", j.TaskID), true)
			})
		})
	}
}

// L-6. Keep the process alive while the terminal reservation arrives.
// Deliver duplicate and stale observations through the independent broker.
// INV-22
func TestSettledCapacitySurvivesEndAndReplay(t *testing.T) {
	scenario(t, "fake", func(b *lab) {
		j := b.start(b.intake("settled-usage"), "execute")
		b.started(j, false, true, 1)
		ref := b.capacity(j).Ref
		held := b.fake.Views[j.StageRunID]
		b.fake.Transition(j.StageRunID, contract.BrokerStatusLost, contract.BrokerReasonRevoked)
		b.until("loss triggers stop", func() bool { return b.state(j) == "stopping" })
		b.stop(j)
		b.until("stop reached unit", func() bool { return b.units.stopped(j) })
		view := b.fake.Views[j.StageRunID]
		waited := 1729
		view.Version++
		view.Settled, view.WaitedMs, view.Usage = true, &waited, &contract.BrokerUsage{CPUMs: 31415}
		b.fake.Views[j.StageRunID] = view
		b.settled(j, "revoked")
		b.noEnd(j)
		// A following adapter can have read these replies before the
		// settled reply committed. Deliver them at the writer boundary,
		// even if the engine's pass has stopped polling this run.
		const host = "test-broker"
		must(t, b.e.InitBrokerCursor(b.t.Context(), host, id(900)))
		replay := func(key contract.IdempotencyKey, previous broker.Observation) {
			t.Helper()
			must(t, b.e.ObserveCapacity(b.t.Context(), host, 0, j.StageRunID, key,
				func(broker.Run) (broker.Observation, bool, error) { return previous, true, nil }))
			b.checkCapacity(j, view)
		}
		replay("same-version", view)
		replay("older-version", held)
		b.interrupt(j)
		b.terminal(j, "failed", "capacity_lost")
		b.checkCapacity(j, view)
		after := view
		after.Version++
		after.Usage = &contract.BrokerUsage{CPUMs: 99}
		replay("later-than-terminal", after)
		for _, run := range b.detail(j).StageRuns {
			if run.ID == j.StageRunID {
				equalJSON(t, encode(t, run.Capacity), encode(t, view))
				equalJSON(t, encode(t, run.BrokerRef), []byte(ref))
				return
			}
		}
		t.Fatal("task detail lost the settled run")
	})
}

func (b *lab) checkCapacity(j contract.Job, view broker.Observation) {
	b.t.Helper()
	equalJSON(b.t, encode(b.t, b.capacity(j).Capacity), encode(b.t, view))
}
