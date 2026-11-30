package step8_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func (b *lab) stopping(j contract.Job, reason string) {
	b.t.Helper()
	want(b.t, b.state(j), "stopping")
	want(b.t, scalar[string](b.t, b.peer, "SELECT stop_cause FROM stage_runs WHERE id=?", j.StageRunID), reason)
	want(b.t, scalar[int](b.t, b.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", j.StageRunID), 1)
	b.noEnd(j)
}

func (b *lab) settled(j contract.Job, reason string) {
	b.t.Helper()
	b.until("settled reservation", func() bool {
		return scalar[bool](b.t, b.peer, "SELECT broker_settled FROM stage_runs WHERE id=?", j.StageRunID)
	})
	want(b.t, scalar[string](b.t, b.peer, "SELECT broker_reason FROM stage_runs WHERE id=?", j.StageRunID), reason)
}

func (b *lab) noPayload(j contract.Job) {
	b.t.Helper()
	_, err := os.Stat(b.file(j, "exec.json"))
	want(b.t, errors.Is(err, os.ErrNotExist), true)
	want(b.t, b.process.count(), 0)
}

func (b *lab) checkReleaseAfterQuiescence(j contract.Job) {
	b.t.Helper()
	b.server.setBeforeRelease(func() {
		if got := b.countEvent(j, "stage_run.unit_quiesced"); got != 1 {
			b.t.Errorf("broker release saw %d committed unit quiescence events, want 1", got)
		}
		if got := b.countEvent(j, "stage_run.ended"); got != 0 {
			b.t.Errorf("broker release saw %d terminal events while capacity was still held or awaited", got)
		}
	})
}

func (b *lab) quiescencePrecedesEnd(j contract.Job) {
	b.t.Helper()
	want(b.t, b.countEvent(j, "stage_run.unit_quiesced"), 1)
	want(b.t, scalar[int](b.t, b.peer, `SELECT count(*) FROM events q JOIN events e
ON e.stage_run_id=q.stage_run_id AND e.kind='stage_run.ended' AND q.seq<e.seq
WHERE q.stage_run_id=? AND q.kind='stage_run.unit_quiesced'`, j.StageRunID), 1)
}

// G-2. See the release cross the broker boundary only after the stop
// records the prepared run and resolved reservation.
// INV-17
func TestCancelQueuedReservation(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		t := b.t
		b.server.initial = "queued"
		j := b.start(b.intake("queued-cancel"), "execute")
		b.until("queued reservation", func() bool {
			capacity := b.capacity(j).Capacity
			return capacity != nil && capacity.Status == contract.BrokerStatusWaiting
		})
		b.waitForKind(j, contract.WaitKindBrokerWaiting)
		b.cancel(j.TaskID)
		b.stopping(j, "cancel")
		b.server.setBeforeRelease(func() {
			if got := b.countEvent(j, "stage_run.started"); got != 1 {
				t.Errorf("broker release saw %d committed started events, want 1", got)
			}
			if got := b.countEvent(j, "stage_run.ended"); got != 0 {
				t.Errorf("broker release saw %d terminal events while capacity was still awaited", got)
			}
			if got := b.countEvent(j, "stage_run.unit_quiesced"); got != 1 {
				t.Errorf("broker release saw %d committed unit quiescence events, want 1", got)
			}
		})
		stop := b.stop(j)
		b.cancelled(j, "stopped", "", 1)
		start := b.started(j, true, false, 1)
		want(t, start.BrokerRef != nil, true)
		want(t, b.terminalCommand(j), stop.ID)
		want(t, b.commandState(j, "start_job"), "cancelled")
		want(t, b.commandState(j, "stop_job"), "done")
		b.settled(j, "cancelled")
		want(t, b.server.releaseCount(), 1)
		b.server.mu.Lock()
		b.server.initial = "granted"
		b.server.mu.Unlock()
		time.Sleep(16 * time.Second)
		b.pump()
		want(t, b.units.callCounts().starts, 0)
		b.noPayload(j)
		b.server.setBeforeRelease(nil)
		next := b.start(b.intake("capacity-available-again"), "execute")
		b.started(next, false, true, 1)
		want(t, b.units.callCounts().starts, 1)
		want(t, b.countEvent(j, "stage_run.ended"), 1)
		b.finish(next)
		b.terminal(next, "succeeded", "")
	})
}

func (b *lab) commandState(j contract.Job, kind string) string {
	b.t.Helper()
	return scalar[string](b.t, b.peer, "SELECT state FROM outbox WHERE stage_run_id=? AND kind=?", j.StageRunID, kind)
}

func (b *lab) terminalCommand(j contract.Job) contract.UUID {
	b.t.Helper()
	return scalar[contract.UUID](b.t, b.peer, "SELECT causation_id FROM events WHERE stage_run_id=? AND kind='stage_run.ended'", j.StageRunID)
}

// G-2b. Cancel wins a concurrent pre-submit start and releases the
// prepared grant after quiescence.
func TestCancelPreparedGrantBeforeUnitSubmission(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		b.holdLaunch = true
		j := b.start(b.intake("prepared-cancel"), "execute")
		b.until("pre-spawn fence", func() bool {
			select {
			case <-b.launchSeen:
				return true
			default:
				return false
			}
		})
		grant := read(t, b.file(j, "lease.json"))
		b.cancel(j.TaskID)
		b.stopping(j, "cancel")
		resume := make(chan struct{})
		b.holdStarted, b.resumeStarted = true, resume
		b.checkReleaseAfterQuiescence(j)
		stop := b.stop(j)
		b.until("stop cancelled the in-flight start context", func() bool {
			select {
			case <-b.launchCancelled:
				return true
			default:
				return false
			}
		})
		b.waitStartedReport()
		want(t, b.countEvent(j, "stage_run.started"), 0)
		b.noEnd(j)
		want(t, b.units.callCounts().starts, 0)
		close(resume)
		b.cancelled(j, "stopped", "", 1)
		want(t, b.terminalCommand(j), stop.ID)
		want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
		equalJSON(t, read(t, b.file(j, "lease.json")), grant)
		b.settled(j, "released")
		want(t, len(b.server.submissions()), 1)
		want(t, b.units.callCounts().starts, 0)
		b.noPayload(j)
	})
}

// G-2, G-2b, G-2g. Force a capacity pass after the stop claim while the
// recovered start is held outside the writer. A submitted job also needs
// reconciliation before the terminal report.
func TestStopClaimCannotReleaseBeforeRecoveredStart(t *testing.T) {
	for _, mode := range []string{"queued", "submitted-job"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				if mode == "queued" {
					b.server.initial = "queued"
				} else {
					b.units.startMode = "hold"
				}
				j := b.start(b.intake("capacity-tick-after-stop-claim"), "execute")
				status := contract.BrokerStatusWaiting
				if mode == "submitted-job" {
					status = contract.BrokerStatusHeld
					b.until("submitted systemd job", func() bool { return b.units.live(unitName(j)) })
				}
				b.until("observed reservation", func() bool {
					capacity := b.capacity(j).Capacity
					return capacity != nil && capacity.Status == status
				})
				b.cancel(j.TaskID)
				b.stopping(j, "cancel")
				resume := make(chan struct{})
				b.holdStarted, b.resumeStarted = true, resume
				b.checkReleaseAfterQuiescence(j)
				stop := b.stop(j)
				b.waitStartedReport()
				want(t, b.attempts(j, "stop_job"), 1)
				want(t, b.commandState(j, "stop_job"), "dispatched")
				want(t, b.countEvent(j, "stage_run.started"), 0)

				must(t, b.e.ReconcileCapacity(t.Context()))
				if got := b.server.releaseCount(); got != 0 {
					t.Errorf("capacity pass released %d reservation(s) before recovered started committed", got)
				}
				want(t, b.capacity(j).Capacity.Status, status)
				b.noEnd(j)
				close(resume)
				b.cancelled(j, "stopped", "", 1)
				if mode == "submitted-job" {
					counts := b.units.callCounts()
					want(t, counts.starts, 1)
					if counts.cancels == 0 || counts.lists == 0 || counts.lookups == 0 {
						t.Fatal("stop did not probe and cancel the submitted job")
					}
				}
				want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
				want(t, b.terminalCommand(j), stop.ID)
				want(t, b.server.releaseCount(), 1)
				b.noPayload(j)
			})
		})
	}
}

// G-2d. A confirmed unit remains live after its stop is requested. A
// result in grace is retained even when the task must finish cancelled.
func TestCancelConfirmedUnit(t *testing.T) {
	for _, grace := range []bool{false, true} {
		name := "stopped"
		if grace {
			name = "result-in-grace"
		}
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				j := b.start(b.intake("confirmed-cancel"), "execute")
				b.started(j, false, true, 1)
				b.cancel(j.TaskID)
				b.stopping(j, "cancel")
				b.checkReleaseAfterQuiescence(j)
				b.stop(j)
				b.until("SIGTERM to the confirmed unit", func() bool { return b.units.stopped(j) })
				must(t, b.e.ReconcileCapacity(t.Context()))
				want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
				want(t, b.capacity(j).Capacity.Status, contract.BrokerStatusHeld)
				want(t, b.server.releaseCount(), 0)
				b.noEnd(j)
				if grace {
					b.finish(j)
					b.cancelled(j, "succeeded", "", 1)
					b.hasResult(j)
				} else {
					b.interrupt(j)
					b.cancelled(j, "stopped", "", 1)
				}
				b.settled(j, "released")
				want(t, b.server.releaseCount(), 1)
			})
		})
	}
}

// G-2e, G-2e2, G-2e3, G-2e4. Expired credentials retain read authority over
// the original reservation until every dependent request is resolved.
func TestCancelBeforeStartedAfterExpiry(t *testing.T) {
	for _, name := range []string{"observed", "lost-reply", "never-received", "two-intents", "two-intents-across-restart"} {
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				restarted := name == "two-intents-across-restart"
				twoIntents := name == "two-intents" || restarted
				b.server.initial = "queued"
				b.server.loseReplies = name != "observed"
				b.server.neverReceive = name == "never-received"
				j := b.start(b.intake("expired-cancel"), "execute")
				key := b.waitLostSubmit(j)
				original := b.server.submissions()[0]
				if name == "observed" {
					b.until("observed queue", func() bool { return b.capacity(j).Capacity != nil })
				}
				var second contract.Job
				var secondKey string
				if twoIntents {
					second = b.start(b.intake("second-expired-cancel"), "execute")
					secondKey = b.waitLostSubmit(second)
					b.server.setHoldLookup(secondKey)
					b.cancel(second.TaskID)
				}
				b.cancel(j.TaskID)
				if restarted {
					b.shutdown()
				}
				b.server.expireSessions()
				b.server.endAll("expired", "session_expired")
				b.server.mu.Lock()
				b.server.loseReplies = false
				b.server.mu.Unlock()
				if restarted {
					b.boot()
				}
				if name == "observed" {
					b.settled(j, "expired")
				}
				b.stop(j)
				var secondStop contract.CommandRecord
				if twoIntents {
					secondStop = b.stop(second)
				}
				b.cancelled(j, "stopped", "", 1)
				start := b.started(j, true, false, 1)
				want(t, start.BrokerRef != nil, name != "never-received")
				if name != "never-received" {
					b.settled(j, "expired")
				}
				if name != "observed" {
					b.oldLookup(j, original)
				} else {
					want(t, len(b.server.submissions()), 1)
				}
				if twoIntents {
					b.noEnd(second)
					want(t, b.retains(original.session), true)
					attempt := 1
					if restarted {
						b.shutdown()
						_, before := b.server.requestHistory()
						b.boot()
						want(t, b.stop(second).ID, secondStop.ID)
						attempt = 2
						b.until("unresolved request still looked up using its original session after restart", func() bool {
							_, lookups := b.server.requestHistory()
							for _, lookup := range lookups[len(before):] {
								if lookup.request == secondKey && lookup.session == original.session {
									return true
								}
							}
							return false
						})
						b.noEnd(second)
						want(t, b.retains(original.session), true)
					}
					b.server.setHoldLookup("")
					b.cancelled(second, "stopped", "", 1)
					want(t, b.started(second, true, false, attempt).BrokerRef != nil, true)
					b.settled(second, "expired")
					b.oldLookup(second, original)
				}
				b.until("retirement after settlement", func() bool { return !b.retains(original.session) })
				want(t, key, original.request)
				want(t, b.units.callCounts().starts, 0)
				b.noPayload(j)
			})
		})
	}
}

func (b *lab) retains(sid string) bool {
	b.t.Helper()
	type session struct {
		ID string `json:"session_id"`
	}
	info := parse[struct {
		Current  session
		Retiring []session
	}](b.t, read(b.t, string(b.cfg.Hostres.SessionsFile)))
	if info.Current.ID == sid {
		return true
	}
	for _, s := range info.Retiring {
		if s.ID == sid {
			return true
		}
	}
	return false
}

func (b *lab) alert(j contract.Job, kind string) int {
	b.t.Helper()
	return scalar[int](b.t, b.peer, "SELECT count(*) FROM alerts WHERE kind=? AND subject=? AND cleared_event_id IS NULL", kind, j.StageRunID)
}
