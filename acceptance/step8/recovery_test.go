package step8_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// K-45, G-1b, ADR 0018. Once recovery has rejected the unreadable result
// and stopped the unit, the same read error cannot hold the run or its grant.
func TestRestartLosesRunAndReleasesCapacityWithUnreadableResult(t *testing.T) {
	scenario(t, "fake", func(b *lab) {
		t := b.t
		j := b.start(b.intake("restart-persistent-result-error"), "execute")
		b.started(j, false, true, 1)
		b.invocation(j)
		want(t, b.capacity(j).Capacity.Status, contract.BrokerStatusHeld)
		b.shutdown()

		// Reading a directory as a file fails even when running as root.
		result := b.file(j, "result.json")
		must(t, os.Mkdir(result, 0700))
		b.boot()
		b.redispatch(j.StageRunID)
		b.until("StopUnit for the old unit", func() bool { return b.units.stopped(j) })
		b.noEnd(j)
		want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
		want(t, b.fake.Releases[j.StageRunID], 0)

		b.interrupt(j)
		b.until("recorded quiescence", func() bool { return b.countEvent(j, "stage_run.unit_quiesced") == 1 })
		b.until("lost terminal event and release with result.json still unreadable", func() bool {
			return b.countEvent(j, "stage_run.ended") == 1 && b.fake.Releases[j.StageRunID] == 1
		})
		b.terminal(j, "failed", "lost")
		b.quiescencePrecedesEnd(j)
		b.settled(j, "released")
		want(t, scalar[string](t, b.peer, `SELECT json_extract(payload_json,'$.failure.error_code')
FROM events WHERE stage_run_id=? AND kind='stage_run.ended'`, j.StageRunID), "daemon_restart")
		info, err := os.Stat(result)
		must(t, err)
		want(t, info.IsDir(), true)
		want(t, b.units.callCounts().starts, 1)
		want(t, b.process.count(), 1)
	})
}

// K-39, G-1b, ADR 0018. A filesystem read error during startup must not
// postpone stopping the live unit left by the previous daemon.
func TestRestartStopsLiveUnitWhileResultIsUnreadable(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		j := b.start(b.intake("restart-unreadable-result"), "execute")
		b.started(j, false, true, 1)
		b.invocation(j)
		b.shutdown()
		want(t, b.units.live(unitName(j)), true)
		// A directory produces a read error even when this test runs as root.
		path := b.file(j, "result.json")
		must(t, os.Mkdir(path, 0700))
		before := b.units.callCounts()
		stopCalls := make(chan unitCallCounts, 1)
		b.units.setBeforeStop(func(context.Context, string) error {
			select {
			case stopCalls <- b.units.callCounts():
			default:
			}
			return nil
		})
		b.boot()
		b.redispatch(j.StageRunID)
		want(t, b.attempts(j, "start_job"), 2)
		if !b.units.stopped(j) {
			t.Fatal("restart deferred StopUnit after the result.json read error")
		}
		atStop := <-stopCalls
		if atStop.lookups != before.lookups || atStop.lists != before.lists {
			t.Errorf("restart probed systemd before StopUnit after the result.json read error: GetUnit +%d, ListJobs +%d",
				atStop.lookups-before.lookups, atStop.lists-before.lists)
		}
		want(t, b.units.live(unitName(j)), true)
		want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
		b.noEnd(j)

		must(t, os.Remove(path))
		b.interrupt(j)
		b.terminal(j, "failed", "lost")
		b.quiescencePrecedesEnd(j)
		want(t, scalar[string](t, b.peer, `SELECT json_extract(payload_json,'$.failure.error_code')
FROM events WHERE stage_run_id=? AND kind='stage_run.ended'`, j.StageRunID), "daemon_restart")
		want(t, b.units.callCounts().starts, 1)
		want(t, b.process.count(), 1)
	})
}

// K-39, G-1b, ADR 0018. GetUnit can report absent while a start is queued.
// On a read error the replacement must stop that start before probing.
func TestRestartReplacesQueuedStartWhileResultIsUnreadable(t *testing.T) {
	scenario(t, "none", func(b *lab) {
		t := b.t
		b.units.startMode = "hold"
		j := b.start(b.intake("restart-unreadable-queued-start"), "execute")
		b.until("queued start from the old daemon", func() bool { return b.units.live(unitName(j)) })
		b.shutdown()
		unit, err := b.units.GetUnit(t.Context(), unitName(j))
		must(t, err)
		want(t, unit.State, worker.UnitAbsent)
		b.noPayload(j)

		path := b.file(j, "result.json")
		must(t, os.Mkdir(path, 0700))
		before := b.units.callCounts()
		acceptStop := make(chan struct{})
		b.units.setBeforeStop(func(ctx context.Context, name string) error {
			want(t, name, unitName(j))
			select {
			case <-acceptStop:
				b.units.settle(j, worker.UnitAbsent)
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		b.boot()
		b.redispatch(j.StageRunID)
		want(t, b.attempts(j, "start_job"), 2)
		during := b.units.callCounts()
		if !b.units.stopped(j) || during.lookups != before.lookups || during.lists != before.lists {
			t.Fatalf("restart must issue StopUnit before probing a queued start: stopped=%t, GetUnit +%d, ListJobs +%d",
				b.units.stopped(j), during.lookups-before.lookups, during.lists-before.lists)
		}
		want(t, b.units.live(unitName(j)), true)
		want(t, b.countEvent(j, "stage_run.unit_quiesced"), 0)
		b.noEnd(j)

		must(t, os.Remove(path))
		close(acceptStop)
		b.terminal(j, "failed", "lost")
		b.quiescencePrecedesEnd(j)
		want(t, scalar[string](t, b.peer, `SELECT json_extract(payload_json,'$.failure.error_code')
FROM events WHERE stage_run_id=? AND kind='stage_run.ended'`, j.StageRunID), "daemon_restart")
		want(t, b.units.callCounts().starts, 1)
		want(t, b.units.callCounts().lists, before.lists)
		want(t, b.units.callCounts().lookups > before.lookups, true)
		b.noPayload(j)
	})
}

// AC-2, G-1h. The replacement resolves the persisted request under the
// original identity. Only a definitive absence permits one new submit.
func TestRestartPreservesAmbiguousBrokerRequestIdentity(t *testing.T) {
	for _, mode := range []string{"ended-reservation", "never-received"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				t := b.t
				server := b.server
				server.loseReplies = true
				server.neverReceive = mode == "never-received"
				j := b.start(b.intake("restart-ambiguous-submit"), "execute")
				key := b.waitLostSubmit(j)
				old := server.submissions()[0]
				want(t, old.request, key)
				want(t, b.state(j), "starting")
				b.noPayload(j)
				b.shutdown()
				_, before := server.requestHistory()

				server.expireSessions()
				server.endAll("expired", "session_expired")
				server.loseReplies = false
				b.boot()
				b.until("replacement lookup using the original session and request", func() bool {
					_, lookups := server.requestHistory()
					for _, lookup := range lookups[len(before):] {
						if lookup.session == old.session && lookup.request == key {
							return true
						}
					}
					return false
				})
				if mode == "ended-reservation" {
					b.until("capacity-loss stop", func() bool { return b.state(j) == "stopping" })
					b.stopping(j, "capacity_lost")
					stop := b.stop(j)
					b.terminal(j, "failed", "capacity_lost")
					b.settled(j, "expired")
					want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
					want(t, b.terminalCommand(j), stop.ID)
					b.retry(j, stop.ID)
					b.oldLookup(j, old)
				} else {
					b.until("grant under a replacement session", func() bool {
						capacity := b.capacity(j).Capacity
						return capacity != nil && capacity.Status == contract.BrokerStatusHeld
					})
					b.redispatch(j.StageRunID)
					b.terminal(j, "failed", "lost")
					b.settled(j, "released")
					want(t, b.started(j, true, false, 2).BrokerRef != nil, true)
					b.retry(j, contract.UUID(key))
					want(t, server.leaseCount(), 1)
					fresh := 0
					for _, submit := range server.submissions() {
						if submit.session != old.session {
							fresh++
							want(t, submit.request, key)
							want(t, submit.body, old.body)
						}
					}
					want(t, fresh, 1)
				}
				b.quiescencePrecedesEnd(j)
				want(t, b.units.callCounts().starts, 0)
				b.noPayload(j)
			})
		})
	}
}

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

func (b *lab) retry(j contract.Job, command contract.UUID) {
	b.t.Helper()
	want(b.t, scalar[int](b.t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage=? AND attempt=2", j.TaskID, j.Stage), 1)
	if command != "" {
		want(b.t, scalar[string](b.t, b.peer, "SELECT state FROM outbox WHERE id=?", command), "done")
	}
}

// G-1i. While Faro stays up, an ambiguous submit is resolved against
// its original session. A cancel or session expiry can win before launch.
func TestLostReplyRecovery(t *testing.T) {
	for _, mode := range []string{"reply-replayed", "cancel", "session-expired"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, "hostres", func(b *lab) {
				server := b.server
				server.loseReplies = true
				j := b.start(b.intake("lost-reply"), "execute")
				key := b.waitLostSubmit(j)
				old := server.submissions()[0]
				b.until("outage alert", func() bool { return b.alert(j, "broker_unreachable") == 1 })
				want(t, b.state(j), "starting")
				b.waitForKind(j, contract.WaitKindBrokerUnavailable)
				want(t, b.units.callCounts().starts, 0)

				if mode == "session-expired" {
					server.expireSessions()
					server.endAll("expired", "session_expired")
				}
				if mode == "cancel" {
					b.cancel(j.TaskID)
				}
				server.mu.Lock()
				server.loseReplies = false
				server.mu.Unlock()
				switch mode {
				case "reply-replayed":
					start := b.started(j, false, true, 1)
					want(t, start.BrokerRef != nil, true)
					want(t, server.leaseCount(), 1)
					submits := server.submissions()
					want(t, submits[len(submits)-1], old)
					b.finish(j)
					b.terminal(j, "succeeded", "")
				case "cancel":
					b.stop(j)
					b.cancelled(j, "stopped", "", 1)
					want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
					want(t, b.units.callCounts().starts, 0)
				case "session-expired":
					b.until("capacity-loss stop", func() bool { return b.state(j) == "stopping" })
					b.stop(j)
					b.terminal(j, "failed", "capacity_lost")
					want(t, b.started(j, true, false, 1).BrokerRef != nil, true)
					b.settled(j, "expired")
					b.retry(j, "")
					b.oldLookup(j, old)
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

func (b *lab) oldLookup(j contract.Job, old submitRecord) {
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
	want(b.t, fresh, 0)
}

func invalidBlockedResult(t *testing.T) *contract.EventPayloadStageRunEndedResult {
	t.Helper()
	event := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	result := parse[contract.EventPayloadStageRunEnded](t, encode(t, event.Payload)).Result
	result.RoutingKey, result.Body["status"] = "blocked", "blocked"
	result.Body["question"] = object{
		"text": "Which source?", "options": []object{{"id": "docs", "label": "Documentation"}},
		"default_option": "absent",
	}
	_, err := decode.Decode("faro/result.research.v1", encode(t, result.Body))
	must(t, err)
	return result
}
