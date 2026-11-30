package step8_test

import (
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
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
