package daemon_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// webhookToken stands for the secret part of a real webhook address.
const webhookToken = "daemon-fixture-webhook-token"

// hook is a local stand-in for the chat webhook the Notifier adapter posts to.
// The daemon runs on the wall clock, so its daily digest may fall due during a
// test: a digest post is answered and kept apart, never counted, held or
// handed to next.
type hook struct {
	server  *httptest.Server
	mu      sync.Mutex
	posts   []string
	digests []string
	status  int
	hold    chan struct{}
	arrived chan string
}

// isDigest reports whether a chat post is the daily digest (task 15686): its
// first line opens with "faro за 24ч:" or is "faro: тихо".
func isDigest(content string) bool {
	return strings.HasPrefix(content, "faro за 24ч:") || content == "faro: тихо" || strings.HasPrefix(content, "faro: тихо\n")
}

func newHook(t *testing.T) *hook {
	t.Helper()
	h := &hook{status: http.StatusOK, arrived: make(chan string, 16)}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Content string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		h.mu.Lock()
		if isDigest(body.Content) {
			h.digests = append(h.digests, body.Content)
			status := h.status
			h.mu.Unlock()
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"id":"digest-`+strconv.Itoa(len(h.digests))+`"}`)
			return
		}
		h.posts = append(h.posts, body.Content)
		n, status, hold := len(h.posts), h.status, h.hold
		h.hold = nil
		h.mu.Unlock()
		h.arrived <- body.Content
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"id":"`+strconv.Itoa(1000+n)+`"}`)
	}))
	t.Cleanup(h.server.Close)
	return h
}

func (h *hook) address() string { return h.server.URL + "/api/webhooks/7/" + webhookToken }

func (h *hook) answer(status int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status = status
}

// holdNext keeps the next post waiting until release is closed.
func (h *hook) holdNext(release chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hold = release
}

func (h *hook) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.posts)
}

// next waits for a post; the deadline bounds a failure only.
func (h *hook) next(t *testing.T) string {
	t.Helper()
	select {
	case content := <-h.arrived:
		return content
	case <-time.After(startDeadline):
		t.Fatal("no message reached the webhook")
		return ""
	}
}

// notifyTo turns notifications on, sending through the webhook in a file.
func (f *fixture) notifyTo(t *testing.T, h *hook, backoff ...int) {
	t.Helper()
	file := filepath.Join(f.dir, "state", "webhook")
	put(t, file, []byte(h.address()+"\n"))
	f.cfg["notify"] = document{"target": "faro-gates", "discord": document{"webhook_url_file": file}, "per_kind_min_interval_s": int64(0)}
	if len(backoff) > 0 {
		f.cfg["retry"].(document)["transient_backoff_s"] = backoff
	}
	f.writeConfig(t)
}

// seededSubject is the subject of the seeded alert: not the one the
// daemon's own no_runnable_account watch raises and clears, so the daemon
// leaves it open and posts it only as the seeded row.
const seededSubject = "seeded-outage"

// seedChatAlert raises no_runnable_account through the writer before the
// daemon starts, so its send_notification for the chat (Discord's one alert
// since task 15686) is queued in the same transaction, and leaves that
// command in state (dispatched: claimed once by a daemon that died). It
// returns the command's id.
func seedChatAlert(t *testing.T, db *sql.DB, cfg contract.Config, pin, state string) string {
	t.Helper()
	must(t, fixtureEngine(db, cfg, pin).RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, seededSubject))
	var command string
	must(t, db.QueryRowContext(t.Context(), `SELECT id FROM outbox WHERE kind='send_notification'
		AND json_extract(payload_json,'$.template')='alert'`).Scan(&command))
	if state == "dispatched" {
		execSQL(t, db, "UPDATE outbox SET state='dispatched', attempts=1, dispatched_at=? WHERE id=?", fixtureTime, command)
	}
	return command
}

// requireAlertMessage checks that a posted message names the alert's kind,
// subject and severity.
func requireAlertMessage(t *testing.T, content string) {
	t.Helper()
	for _, part := range []string{"no_runnable_account", seededSubject, "alert"} {
		if !strings.Contains(content, part) {
			t.Errorf("alert message lacks %q:\n%s", part, content)
		}
	}
}

// awaitCommand waits for a notification command to reach a state.
func (p *child) awaitCommand(t *testing.T, peer *sql.DB, command, state string) {
	t.Helper()
	p.await(t, "the alert notification "+state, func(ctx context.Context) bool {
		var got string
		err := peer.QueryRowContext(ctx, "SELECT state FROM outbox WHERE id=?", command).Scan(&got)
		return err == nil && got == state
	})
}

// finishedAttempts lists the recorded attempts of a notification command.
func finishedAttempts(t *testing.T, peer *sql.DB, command string) string {
	t.Helper()
	var got string
	must(t, peer.QueryRowContext(t.Context(), `SELECT coalesce(group_concat(causation_attempt||':'||json_extract(payload_json,'$.ok')||':'||
		coalesce(json_extract(payload_json,'$.result.message_ref'),'-')),'') FROM events
		WHERE kind='command.finished' AND causation_id=?`, command).Scan(&got))
	return got
}

// An alert raised before the daemon started reaches the chat webhook once,
// naming what stopped, and its send is recorded.
func TestServeSendsChatAlertOnce(t *testing.T) {
	f := newFixture(t)
	h := newHook(t)
	f.notifyTo(t, h)
	db, cfg := f.seedDB(t)
	command := seedChatAlert(t, db, cfg, f.pin, "pending")
	p := start(t, faroBinary, f)
	requireAlertMessage(t, h.next(t))
	peer := f.openDB(t, "ro")
	p.awaitCommand(t, peer, command, "done")
	// Host 2026-12-03: a successful send has no error code, and health answered 500.
	health := readDocument(t, "health", f.cliOK(t, nil, nil, "health")).(*contract.Health)
	if health.Notifications.LastError != nil {
		t.Errorf("health last_error after a successful send = %+v", health.Notifications.LastError)
	}
	p.terminate(t)
	want(t, "recorded sends", finishedAttempts(t, peer, command), "1:1:1001")
	want(t, "posts", h.count(), 1)
}

// A daemon killed after claiming the alert's notification, before or during
// its send, leaves it to the next daemon, which sends and records it.
func TestServeDeliversNotificationAcrossKill(t *testing.T) {
	t.Run("claimed before the send", func(t *testing.T) {
		f := newFixture(t)
		h := newHook(t)
		f.notifyTo(t, h)
		db, cfg := f.seedDB(t)
		command := seedChatAlert(t, db, cfg, f.pin, "dispatched")
		p := start(t, faroBinary, f)
		requireAlertMessage(t, h.next(t))
		peer := f.openDB(t, "ro")
		p.awaitCommand(t, peer, command, "done")
		p.terminate(t)
		want(t, "recorded sends", finishedAttempts(t, peer, command), "2:1:1001")
		want(t, "posts", h.count(), 1)
	})
	t.Run("killed during the send", func(t *testing.T) {
		f := newFixture(t)
		h := newHook(t)
		f.notifyTo(t, h)
		db, cfg := f.seedDB(t)
		command := seedChatAlert(t, db, cfg, f.pin, "pending")
		release := make(chan struct{})
		h.holdNext(release)
		p := start(t, faroBinary, f)
		first := h.next(t)
		must(t, p.cmd.Process.Kill())
		_ = p.exit(t, exitDeadline)
		close(release)
		peer := f.openDB(t, "ro")
		want(t, "unrecorded send", finishedAttempts(t, peer, command), "")
		again := start(t, faroBinary, f)
		second := h.next(t)
		requireAlertMessage(t, second)
		want(t, "the same message", second, first)
		again.awaitCommand(t, peer, command, "done")
		again.terminate(t)
		// X-54: the killed send is not recorded, so it goes out once more.
		want(t, "recorded sends", finishedAttempts(t, peer, command), "2:1:1002")
		want(t, "posts", h.count(), 2)
	})
}

// While every send fails, health shows the backlog and its last error and the
// target's alert is open; the webhook address appears in no output, event or
// answer. A send that succeeds again clears the alert.
func TestServeReportsFailingNotifications(t *testing.T) {
	f := newFixture(t)
	h := newHook(t)
	h.answer(http.StatusServiceUnavailable)
	f.notifyTo(t, h, 1)
	db, cfg := f.seedDB(t)
	seedChatAlert(t, db, cfg, f.pin, "pending")
	p := start(t, faroBinary, f)
	peer := f.openDB(t, "ro")
	alerted := func(open bool) func(context.Context) bool {
		return func(ctx context.Context) bool {
			var n int
			err := peer.QueryRowContext(ctx, `SELECT count(*) FROM alerts WHERE kind='notification_failed' AND subject='faro-gates'
				AND (cleared_event_id IS NULL) = ?`, open).Scan(&n)
			return err == nil && n == 1
		}
	}
	p.await(t, "notification_failed after three failed sends", alerted(true))
	out := f.cliOK(t, nil, nil, "health")
	health := readDocument(t, "health", out).(*contract.Health)
	if n := health.Notifications; n.Pending < 1 || n.OldestPendingS == nil || n.LastError == nil ||
		n.LastError.Code != contract.HealthNotificationsLastErrorCodeUnavailable {
		t.Errorf("health notifications = %+v", n)
	}
	h.answer(http.StatusOK)
	p.await(t, "notification_failed cleared by a sent message", alerted(false))
	p.terminate(t)

	var recorded string
	must(t, peer.QueryRowContext(t.Context(), `SELECT group_concat(payload_json, ' ') FROM
		(SELECT payload_json FROM events UNION ALL SELECT payload_json FROM outbox)`).Scan(&recorded))
	for name, text := range map[string]string{"daemon output": p.output.String(), "health": string(out), "store": recorded} {
		if strings.Contains(text, webhookToken) || strings.Contains(text, h.address()) {
			t.Errorf("%s names the webhook", name)
		}
	}
}

func want[T comparable](t *testing.T, what string, got, expected T) {
	t.Helper()
	if got != expected {
		t.Errorf("%s = %v, want %v", what, got, expected)
	}
}
