package step8_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func (b *lab) file(j contract.Job, name string) string {
	return filepath.Join(string(j.Paths.RunDir), name)
}

func (b *lab) waitStartedReport() {
	b.t.Helper()
	b.until("worker at the started write boundary", func() bool {
		select {
		case <-b.startedSeen:
			return true
		default:
			return false
		}
	})
}

func (b *lab) noEnd(j contract.Job) {
	b.t.Helper()
	b.pump()
	want(b.t, b.countEvent(j, "stage_run.ended"), 0)
}

func (b *lab) restartAfterStart(j contract.Job) {
	b.t.Helper()
	b.shutdown()
	b.holdStarted, b.holdLaunch = false, false
	b.boot()
	b.redispatch(j.StageRunID)
	want(b.t, b.attempts(j, "start_job"), 2)
}

func (b *lab) waitInactive(j contract.Job) {
	b.t.Helper()
	b.until("unit inactivity", func() bool { return !b.units.live(unitName(j)) })
}

func (b *lab) hasResult(j contract.Job) {
	b.t.Helper()
	want(b.t, scalar[string](b.t, b.peer, "SELECT routing_key FROM stage_runs WHERE id=?", j.StageRunID), "done")
	event := example[contract.EventRecord](b.t, "event.stage-run-ended-succeeded")
	expected := event.Payload["result"].(object)["body"]
	got := scalar[string](b.t, b.peer, "SELECT result_json FROM stage_runs WHERE id=?", j.StageRunID)
	equalJSON(b.t, []byte(got), encode(b.t, expected))
}

// G-1a, G-1b, G-1g. Kill the daemon with the unit before or after the
// started write boundary. The unit outlives its original dispatcher.
func TestRecoverExitedOrRunningUnit(t *testing.T) {
	for _, name := range []string{"G-1a-exited", "G-1b-live", "G-1g-already-running"} {
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				alreadyStarted := name == "G-1g-already-running"
				b.holdStarted = !alreadyStarted
				j := b.start(b.intake("reattach"), "execute")
				if alreadyStarted {
					s := b.started(j, false, true, 1)
					want(t, s.BrokerRef != nil, true)
				} else {
					b.waitStartedReport()
					want(t, b.countEvent(j, "stage_run.started"), 0)
				}
				fastExit := name == "G-1a-exited"
				if fastExit {
					b.finish(j)
					b.waitInactive(j)
					for _, name := range []string{"exit.json", "result.json"} {
						_, err := os.Stat(b.file(j, name))
						must(t, err)
					}
				}
				b.noEnd(j)
				b.restartAfterStart(j)
				if !alreadyStarted {
					s := b.started(j, true, !fastExit, 2)
					want(t, s.BrokerRef != nil, true)
				}
				if !fastExit {
					b.noEnd(j)
					b.finish(j)
				}
				b.terminal(j, "succeeded", "")
				b.hasResult(j)
				want(t, b.countEvent(j, "stage_run.started"), 1)
				want(t, b.process.count(), 1)
				want(t, b.units.callCounts().starts, 1)
				b.manifest(j, "succeeded")
			})
		})
	}
}

// G-1c. A persisted grant with no confirm and no D-Bus job can be started
// on recovery under the original unit name and reservation.
func TestRecoverUnstartedGrant(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		b.holdLaunch = true
		j := b.start(b.intake("prepared-only"), "execute")
		b.until("grant published before D-Bus", func() bool {
			select {
			case <-b.launchSeen:
				return true
			default:
				return false
			}
		})
		grant := read(t, b.file(j, "lease.json"))
		want(t, b.units.callCounts().starts, 0)
		want(t, b.countEvent(j, "stage_run.started"), 0)
		b.restartAfterStart(j)
		b.started(j, true, true, 2)
		equalJSON(t, read(t, b.file(j, "lease.json")), grant)
		b.finish(j)
		b.terminal(j, "succeeded", "")
		want(t, b.process.count(), 1)
		want(t, b.server.leaseCount(), 1)
	})
}

// G-1d. The retry must be in the same writer transaction as the failure.
// INV-13
func TestRecoverVanishedPayload(t *testing.T) {
	scenario(t, "hostres", func(b *lab) {
		b.holdStarted = true
		j := b.start(b.intake("vanished"), "execute")
		b.waitStartedReport()
		b.until("payload wrote exec evidence", func() bool { return b.process.count() == 1 })
		b.shutdown()
		b.units.settle(j, "absent")
		_, err := os.Stat(b.file(j, "exec.json"))
		must(t, err)
		_, err = os.Stat(b.file(j, "exit.json"))
		want(t, errors.Is(err, os.ErrNotExist), true)
		b.holdStarted = false
		b.boot()
		commits := b.watchCommits(j)
		cmd := b.dispatchOne(contract.CommandKindStartJob, j.StageRunID)
		b.terminal(j, "failed", "lost")
		b.started(j, true, false, 2)
		b.retry(j, cmd.ID)
		commits.require(t, "stage_run.started", "stage_run.ended", "stage_run.created", "start_job:done")
		next := b.start(j.TaskID, "execute")
		b.started(next, false, true, 1)
		want(t, next.Attempt, 2)
		want(t, b.units.callCounts().maxLive, 1)
	})
}

func (b *lab) retry(j contract.Job, command contract.UUID) {
	b.t.Helper()
	want(b.t, scalar[int](b.t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage=? AND attempt=2", j.TaskID, j.Stage), 1)
	if command != "" {
		want(b.t, scalar[string](b.t, b.peer, "SELECT state FROM outbox WHERE id=?", command), "done")
	}
}

// G-1h, G-1i. After a lost reply only the old session can answer whether
// the request landed. The live path also proves replay through Engine.Run.
func TestLostReplyRecovery(t *testing.T) {
	for _, name := range []string{"G-1h-expired", "G-1h-never-received", "G-1i-replay", "G-1i-cancel", "G-1i-expired"} {
		t.Run(name, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				server := b.server
				server.loseReplies = true
				server.neverReceive = name == "G-1h-never-received"
				j := b.start(b.intake("lost-reply"), "execute")
				key := b.waitLostSubmit(j)
				old := server.submissions()[0]
				b.until("outage alert", func() bool { return b.alert(j, "broker_unreachable") == 1 })
				want(t, b.state(j), "starting")
				b.waitForKind(j, contract.WaitKindBrokerUnavailable)
				want(t, b.units.callCounts().starts, 0)

				restarted := name == "G-1h-expired" || name == "G-1h-never-received"
				if restarted {
					b.shutdown()
					time.Sleep(16 * time.Second)
				}
				if name == "G-1i-expired" {
					server.expireSessions()
				}
				if restarted || name == "G-1i-expired" {
					server.endAll("expired", "session_expired")
				}
				server.mu.Lock()
				server.loseReplies = false
				server.mu.Unlock()
				if restarted {
					b.boot()
					b.redispatch(j.StageRunID)
				}
				switch name {
				case "G-1i-replay", "G-1h-never-received":
					attempt := b.attempts(j, "start_job")
					start := b.started(j, restarted, true, attempt)
					want(t, start.BrokerRef != nil, true)
					if restarted {
						b.oldLookup(j, old, 1)
					} else {
						want(t, server.leaseCount(), 1)
						submits := server.submissions()
						want(t, submits[len(submits)-1], old)
					}
					b.finish(j)
					b.terminal(j, "succeeded", "")
				case "G-1i-cancel":
					b.cancel(j.TaskID)
					b.stop(j)
					b.cancelled(j, "stopped", "", 1)
					want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
					want(t, b.units.callCounts().starts, 0)
				default:
					b.until("capacity-loss stop", func() bool { return b.state(j) == "stopping" })
					if name == "G-1h-expired" {
						// The terminal view can commit before its grant file is
						// published. Recovery can finish without that file.
						err := os.Remove(b.file(j, "lease.json"))
						if !errors.Is(err, os.ErrNotExist) {
							must(t, err)
						}
					}
					b.stop(j)
					b.terminal(j, "failed", "capacity_lost")
					want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
					b.settled(j, "expired")
					b.retry(j, "")
					b.oldLookup(j, old, 0)
					want(t, b.units.callCounts().starts, 0)
				}
				want(t, old.request, key)
				want(t, b.alert(j, "broker_unreachable"), 0)
			})
		})
	}
}

func (b *lab) waitLostSubmit(j contract.Job) string {
	b.t.Helper()
	key := scalar[string](b.t, b.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='start_job'", j.StageRunID)
	b.until("the ambiguous submit", func() bool {
		for _, submission := range b.server.submissions() {
			if submission.request == key {
				return true
			}
		}
		return false
	})
	return key
}

func (b *lab) oldLookup(j contract.Job, old submitRecord, newSubmits int) {
	b.t.Helper()
	key := scalar[string](b.t, b.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='start_job'", j.StageRunID)
	submits, lookups := b.server.requestHistory()
	found, fresh := false, 0
	for _, lookup := range lookups {
		found = found || (lookup.session == old.session && lookup.request == key)
	}
	for _, submit := range submits {
		if submit.request == key && submit.session != old.session {
			fresh++
		}
	}
	want(b.t, found, true)
	want(b.t, fresh, newSubmits)
}
