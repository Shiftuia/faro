package dispatch

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/notify"
	"github.com/Shiftuia/faro/store"
)

// raceWriter claims and records with no lock shared between callers, so
// nothing here orders one sink's goroutine relative to the other's: the
// only thing a two-sink Once pass must do to stay safe is give each its own
// lastSent map.
type raceWriter struct {
	mu       sync.Mutex
	claimed  map[string]bool
	finished []contract.EventRecord
}

func (w *raceWriter) ClaimCommandAttempt(_ context.Context, id string, _ int64, _ string) (int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.claimed == nil {
		w.claimed = map[string]bool{}
	}
	if w.claimed[id] {
		return 0, nil
	}
	w.claimed[id] = true
	return 1, nil
}

func (w *raceWriter) Submit(_ context.Context, ev contract.EventRecord) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.finished = append(w.finished, ev)
	return nil
}

func (w *raceWriter) WatchChatSignals(context.Context) error { return nil }

// holdingNotifier blocks every Send on hold until the test releases it, so
// two sinks sending at once can be made to answer together.
type holdingNotifier struct {
	hold    chan struct{}
	arrived chan struct{}
	sent    int
}

func (n *holdingNotifier) Send(ctx context.Context, _ notify.Message) (string, error) {
	n.arrived <- struct{}{}
	select {
	case <-n.hold:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	n.sent++
	return "ref", nil
}

// id is a well-formed test UUID distinguished by n.
func id(n int) string { return fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n) }

// seedAlertNotification inserts one alert-raised event and one pending
// send_notification row about it, built for sink/target, each row named by
// its own n so every id, however it is used, is a distinct, valid UUID.
func seedAlertNotification(t *testing.T, db *sql.DB, n int, sink, target string) {
	t.Helper()
	const ts = "2026-12-05T00:00:00.000000000Z"
	rowID, eventID, alertID, notificationID := id(n), id(n+1), id(n+2), id(n+3)
	raised := `{"alert_id":"` + alertID + `","kind":"disk_low","subject":"run-root","severity":"alert"}`
	if _, err := db.Exec(`INSERT INTO events(id, ts, kind, actor_kind, actor_id, payload_json)
		VALUES (?, ?, 'alert.raised', 'system', 'engine', ?)`, eventID, ts, raised); err != nil {
		t.Fatal(err)
	}
	payload := `{"notification_id":"` + notificationID + `","target":"` + target + `","sink":"` + sink +
		`","template":"alert","about_event_id":"` + eventID + `"}`
	if _, err := db.Exec(`INSERT INTO outbox(id, kind, caused_by_event, payload_json, state, created_at)
		VALUES (?, 'send_notification', ?, ?, 'pending', ?)`, rowID, eventID, payload, ts); err != nil {
		t.Fatal(err)
	}
}

// Once runs the chat and agent sinks side by side, each over its own
// lastSent map (Serve's own per-sink read gives it the same ownership): with
// nothing else ordering the two goroutines, sending to both at once in one
// pass must still leave each sink's send recorded exactly once.
func TestOnceGivesEachSinkItsOwnRateLimitMap(t *testing.T) {
	ctx := t.Context()
	db, err := store.OpenWriter(ctx, filepath.Join(t.TempDir(), "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.MigrateUp(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO ref_event_kinds(value, origin, added_seq) VALUES ('alert.raised', 'fixture', 1)`); err != nil {
		t.Fatal(err)
	}
	seedAlertNotification(t, db, 1, "chat", "chat-target")
	seedAlertNotification(t, db, 10, "agent", "agent-target")

	release := make(chan struct{})
	chat := &holdingNotifier{hold: release, arrived: make(chan struct{}, 1)}
	agent := &holdingNotifier{hold: release, arrived: make(chan struct{}, 1)}
	cfg := contract.Config{Notify: contract.ConfigNotify{PerKindMinIntervalS: 0}}
	n := NewNotifications(db, &raceWriter{}, Sinks{Chat: chat, Agent: agent}, cfg, func() time.Time {
		return time.Date(2026, 12, 5, 0, 1, 0, 0, time.UTC)
	})

	done := make(chan error, 1)
	go func() { done <- n.Once(ctx) }()
	bound := time.After(10 * time.Second)
	for _, arrived := range []chan struct{}{chat.arrived, agent.arrived} {
		select {
		case <-arrived:
		case err := <-done:
			t.Fatalf("Once returned %v before both sinks' sends arrived", err)
		case <-bound:
			t.Fatal("a sink's send never arrived")
		}
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-bound:
		t.Fatal("Once never returned")
	}
	if chat.sent != 1 {
		t.Errorf("chat sent %d messages, want 1", chat.sent)
	}
	if agent.sent != 1 {
		t.Errorf("agent sent %d messages, want 1", agent.sent)
	}
}

// recordingNotifier remembers what it was asked to send.
type recordingNotifier struct{ bodies []string }

func (n *recordingNotifier) Send(_ context.Context, m notify.Message) (string, error) {
	n.bodies = append(n.bodies, m.Title+m.Body)
	return "ref", nil
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.OpenWriter(t.Context(), filepath.Join(t.TempDir(), "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.MigrateUp(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"alert.raised", "digest.composed"} {
		if _, err := db.Exec(`INSERT INTO ref_event_kinds(value, origin, added_seq) VALUES (?, 'fixture', 1)`, kind); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func chatConfig() contract.Config {
	target := "chat-target"
	return contract.Config{Notify: contract.ConfigNotify{Target: &target}}
}

func rejectedCount(w *raceWriter) int {
	n := 0
	for _, ev := range w.finished {
		if ev.Payload["ok"] == false {
			n++
		}
	}
	return n
}

// A chat row queued before the chat took only the digest and one alert kind
// (a pending alert of another kind, or a legacy row with no sink) is closed
// without a send after an upgrade, while the agent's row about the same alert
// still goes out.
func TestChatRowTheChatNoLongerTakesIsRetiredUnsent(t *testing.T) {
	db := openTestDB(t)
	seedAlertNotification(t, db, 1, "chat", "chat-target")
	seedAlertNotification(t, db, 10, "agent", "agent-target")
	if _, err := db.Exec(`INSERT INTO events(id, ts, kind, actor_kind, actor_id, payload_json)
		VALUES (?, '2026-12-05T00:00:00.000000000Z', 'alert.raised', 'system', 'engine',
		'{"alert_id":"` + id(22) + `","kind":"disk_low","subject":"run-root","severity":"alert"}')`, id(21)); err != nil {
		t.Fatal(err)
	}
	legacy := `{"notification_id":"` + id(23) + `","target":"chat-target","template":"alert","about_event_id":"` + id(21) + `"}`
	if _, err := db.Exec(`INSERT INTO outbox(id, kind, caused_by_event, payload_json, state, created_at)
		VALUES (?, 'send_notification', ?, ?, 'pending', '2026-12-05T00:00:00.000000000Z')`, id(20), id(21), legacy); err != nil {
		t.Fatal(err)
	}
	chat, agent, w := &recordingNotifier{}, &recordingNotifier{}, &raceWriter{}
	n := NewNotifications(db, w, Sinks{Chat: chat, Agent: agent}, chatConfig(), func() time.Time {
		return time.Date(2026, 12, 5, 0, 1, 0, 0, time.UTC)
	})
	if err := n.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(chat.bodies) != 0 || len(agent.bodies) != 1 {
		t.Errorf("chat sent %d and agent %d messages, want 0 and 1", len(chat.bodies), len(agent.bodies))
	}
	if got := rejectedCount(w); got != 2 {
		t.Errorf("%d chat rows closed as rejected, want 2", got)
	}
}

// Yesterday's digest still pending when today's is due is closed unsent: only
// the newest digest goes out.
func TestSupersededDigestIsRetiredUnsent(t *testing.T) {
	db := openTestDB(t)
	for i, day := range []string{"2026-12-12", "2026-12-13"} {
		eventID := id(30 + i*10)
		if _, err := db.Exec(`INSERT INTO events(id, ts, kind, actor_kind, actor_id, payload_json)
			VALUES (?, '2026-12-13T07:00:00.000000000Z', 'digest.composed', 'system', 'engine', ?)`,
			eventID, `{"day":"`+day+`","text":"digest of `+day+`"}`); err != nil {
			t.Fatal(err)
		}
		payload := `{"notification_id":"` + id(31+i*10) + `","target":"chat-target","sink":"chat","template":"digest","about_event_id":"` + eventID + `"}`
		if _, err := db.Exec(`INSERT INTO outbox(id, kind, caused_by_event, payload_json, state, created_at)
			VALUES (?, 'send_notification', ?, ?, 'pending', '2026-12-13T07:00:00.000000000Z')`, id(32+i*10), eventID, payload); err != nil {
			t.Fatal(err)
		}
	}
	chat, w := &recordingNotifier{}, &raceWriter{}
	n := NewNotifications(db, w, Sinks{Chat: chat}, chatConfig(), func() time.Time {
		return time.Date(2026, 12, 13, 7, 1, 0, 0, time.UTC)
	})
	if err := n.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(chat.bodies) != 1 || chat.bodies[0] != "digest of 2026-12-13" {
		t.Errorf("chat sent %q, want only today's digest", chat.bodies)
	}
	if got := rejectedCount(w); got != 1 {
		t.Errorf("%d rows closed as rejected, want 1", got)
	}
}

// A digest still pending after its local day ended (the chat was unreachable
// through the day) is closed unsent when the chat recovers before the next
// slot: the next day's own digest follows at its slot.
func TestDigestOfAPastLocalDayIsRetiredUnsent(t *testing.T) {
	db := openTestDB(t)
	eventID := id(30)
	if _, err := db.Exec(`INSERT INTO events(id, ts, kind, actor_kind, actor_id, payload_json)
		VALUES (?, '2026-12-14T07:00:00.000000000Z', 'digest.composed', 'system', 'engine', ?)`,
		eventID, `{"day":"2026-12-14","text":"digest of Monday"}`); err != nil {
		t.Fatal(err)
	}
	payload := `{"notification_id":"` + id(31) + `","target":"chat-target","sink":"chat","template":"digest","about_event_id":"` + eventID + `"}`
	if _, err := db.Exec(`INSERT INTO outbox(id, kind, caused_by_event, payload_json, state, created_at)
		VALUES (?, 'send_notification', ?, ?, 'pending', '2026-12-14T07:00:00.000000000Z')`, id(32), eventID, payload); err != nil {
		t.Fatal(err)
	}
	cfg := chatConfig()
	cfg.Notify.Discord = &contract.ConfigNotifyDiscord{DigestAt: "09:00", Timezone: "Asia/Jerusalem"}
	chat, w := &recordingNotifier{}, &raceWriter{}
	// 22:30 UTC on Monday is 00:30 on Tuesday in Jerusalem, before Tuesday's slot.
	n := NewNotifications(db, w, Sinks{Chat: chat}, cfg, func() time.Time {
		return time.Date(2026, 12, 14, 22, 30, 0, 0, time.UTC)
	})
	if err := n.Once(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(chat.bodies) != 0 || rejectedCount(w) != 1 {
		t.Errorf("chat sent %q and %d rows closed, want nothing sent and 1 closed", chat.bodies, rejectedCount(w))
	}
}
