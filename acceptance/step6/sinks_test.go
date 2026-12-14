package step6_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/notify"
)

// unavailable answers every send as a transient failure.
func unavailable(notify.Message) error {
	return &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeUnavailable, Detail: "status 503"}
}

// A webhook that hangs holds back neither the chat's due rows nor the ones
// queued after it hung: while the webhook's first alert waits for its answer,
// an alert raised later reaches the chat, and the webhook gets that alert
// only once its first answered, never two sends at once.
func TestHungWebhookNeverHoldsANewChatNotification(t *testing.T) {
	f := setup(t)
	f.cfg = withAgentSink(f.cfg)
	f.cfg.Notify.PerKindMinIntervalS = 0
	s := f.sinks(t)
	release := make(chan struct{})
	s.hook.hold = release
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- s.n.Serve(ctx) }()
	released := false
	defer func() {
		if !released {
			close(release)
		}
		cancel()
		select {
		case err := <-served:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("serve returned %v, want context.Canceled", err)
			}
		case <-time.After(livewait.Bound(t)):
			t.Error("serve never returned")
		}
	}()

	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "first"))
	hung := s.hook.next(t, "the webhook's first alert")
	first := s.chat.next(t, "the chat's first alert")
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "second"))
	second := s.chat.next(t, "the chat's alert raised while the webhook hangs")
	want(t, second.Kind, contract.NotificationTemplateAlert)
	if second.ID == first.ID {
		t.Fatalf("the chat got notification %s twice", first.ID)
	}
	select {
	case m := <-s.hook.arrived:
		t.Fatalf("the webhook got %s while its first send still hangs", m.ID)
	default:
	}

	close(release)
	released = true
	later := s.hook.next(t, "the webhook's second alert once its first answered")
	if later.ID == hung.ID {
		t.Fatalf("the webhook got notification %s twice", hung.ID)
	}
	s.hook.mu.Lock()
	most := s.hook.maxInFlight
	s.hook.mu.Unlock()
	want(t, most, 1)
}

// A queued retry stays with the sink it was built for, whatever the config
// says after a restart: with the agent sink gone it closes failed(rejected)
// and never reaches the chat; with the agent sink's target renamed the
// webhook still sends it; with the chat's target renamed the chat still sends
// its own.
func TestQueuedRetryStaysWithItsSink(t *testing.T) {
	for _, tc := range []struct {
		name       string
		failing    contract.NotificationSink
		restart    func(*contract.Config)
		agent      bool
		sentBy     contract.NotificationSink
		retryState string
	}{
		{"agent sink removed", contract.NotificationSinkAgent, func(c *contract.Config) { c.Notify.Agent = nil },
			false, "", "failed/rejected"},
		{"agent target renamed", contract.NotificationSinkAgent, func(c *contract.Config) { c.Notify.Agent.Target = "agent-renamed" },
			true, contract.NotificationSinkAgent, "done/ok"},
		{"chat target renamed", contract.NotificationSinkChat, func(c *contract.Config) { c.Notify.Target = new("faro-renamed") },
			true, contract.NotificationSinkChat, "done/ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.cfg = withAgentSink(f.cfg)
			f.cfg.Notify.PerKindMinIntervalS = 0
			f.cfg.Retry.TransientBackoffS = []int{60}
			s := f.sinks(t)
			map[contract.NotificationSink]*sinkFake{contract.NotificationSinkChat: s.chat, contract.NotificationSinkAgent: s.hook}[tc.failing].fail = unavailable
			must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "run-root"))
			s.pass(t, 0)
			want(t, len(s.chat.messages()), 1)
			want(t, len(s.hook.messages()), 1)
			retried := contract.UUID(scalar[string](t, f.peer, `SELECT json_extract(payload_json,'$.notification_id') FROM outbox
				WHERE kind='send_notification' AND state='failed'`))

			tc.restart(&f.cfg)
			var hook *sinkFake
			if tc.agent {
				hook = newSinkFake()
			}
			restarted := f.sinksWith(newSinkFake(), hook)
			restarted.pass(t, time.Hour)
			sends := map[contract.NotificationSink]int{}
			for sink, fake := range map[contract.NotificationSink]*sinkFake{contract.NotificationSinkChat: restarted.chat, contract.NotificationSinkAgent: hook} {
				if fake == nil {
					continue
				}
				for _, m := range fake.messages() {
					if m.ID == retried {
						sends[sink]++
					}
				}
			}
			expected := map[contract.NotificationSink]int{}
			if tc.sentBy != "" {
				expected[tc.sentBy] = 1
			}
			want(t, encoded(t, sends), encoded(t, expected))
			want(t, scalar[string](t, f.peer, `SELECT o.state||'/'||coalesce(json_extract(e.payload_json,'$.error.code'),'ok') FROM outbox o
				JOIN events e ON e.id=o.result_event_id WHERE o.kind='send_notification'
				AND json_extract(o.payload_json,'$.notification_id')=? AND json_extract(o.payload_json,'$.failed_sends')=1`, retried),
				tc.retryState)
		})
	}
}

// A send's result is recorded when the send ends: a failure answered 90 s
// after the send began is retried one backoff step after that answer, never
// sooner.
func TestSlowFailedSendBacksOffFromItsAnswer(t *testing.T) {
	f := setup(t)
	f.cfg.Notify.PerKindMinIntervalS = 0
	f.cfg.Retry.TransientBackoffS = []int{60}
	s := f.sinksWith(newSinkFake(), nil)
	s.chat.during = func(notify.Message) { s.advance(90 * time.Second) }
	s.chat.fail = unavailable
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "run-root"))
	s.pass(t, 0)
	want(t, len(s.chat.messages()), 1)
	s.chat.during = nil
	s.pass(t, 149*time.Second)
	want(t, len(s.chat.messages()), 1)
	s.pass(t, 150*time.Second)
	want(t, len(s.chat.messages()), 2)
}

// The per-template interval starts when a send ends: after an alert whose
// send took 300 s, the next alert waits the full interval from that answer.
func TestSlowSentAlertStartsItsIntervalWhenItEnds(t *testing.T) {
	f := setup(t)
	f.cfg.Notify.PerKindMinIntervalS = 600
	s := f.sinksWith(newSinkFake(), nil)
	s.chat.during = func(notify.Message) { s.advance(300 * time.Second) }
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "first"))
	s.pass(t, 0)
	want(t, len(s.chat.messages()), 1)
	s.chat.during = nil
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "second"))
	s.pass(t, 899*time.Second)
	want(t, len(s.chat.messages()), 1)
	s.pass(t, 900*time.Second)
	want(t, len(s.chat.messages()), 2)
}
