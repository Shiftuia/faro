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
type hook struct {
	server  *httptest.Server
	mu      sync.Mutex
	posts   []string
	status  int
	hold    chan struct{}
	arrived chan string
}

func newHook(t *testing.T) *hook {
	t.Helper()
	h := &hook{status: http.StatusOK, arrived: make(chan string, 16)}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Content string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		h.mu.Lock()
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

const (
	gateRun          = "0193a1b2-0000-7000-8000-000000000a01"
	gateRunCreated   = "0193a1b2-0000-7000-8000-000000000a02"
	gateID           = "0193a1b2-0000-7000-8000-000000000a03"
	gateOpened       = "0193a1b2-0000-7000-8000-000000000a04"
	gateCommand      = "0193a1b2-0000-7000-8000-000000000a05"
	gateNotification = "0193a1b2-0000-7000-8000-000000000a06"
)

// seedGateNotification stores a failure gate of a real task as the writer
// opens one, with the send_notification queued in the same transaction.
func seedGateNotification(t *testing.T, db *sql.DB, cfg contract.Config, pin, state string) contract.GateRecord {
	t.Helper()
	task := seedTask(t, db, cfg, pin)
	g := example[contract.GateRecord](t, "gate.failure")
	g.ID, g.TaskID, g.StageRunID, g.Context.StageRunID = gateID, task, ptr(contract.UUID(gateRun)), ptr(contract.UUID(gateRun))
	created := contract.EventPayloadStageRunCreated{Stage: "execute", Kind: "execute", Attempt: 1}
	execSQL(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
		VALUES(?,?,'stage_run.created',?,?,'system','engine','event',?,?)`, gateRunCreated, fixtureTime, task, gateRun, appliedEvent, string(jsonBytes(t, created)))
	execSQL(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,ended_at,failure_class,
		role,resolved_cli,resolved_model,resolved_effort,route_source,account_id)
		VALUES(?,?,'execute','execute',1,(SELECT seq FROM events WHERE id=?),'failed',?,?,?,'research','subscription','pinned-model','high','routing_table','primary-account')`,
		gateRun, task, gateRunCreated, fixtureTime, fixtureTime, string(*g.Context.FailureClass))
	actors := []string{"reviewer"}
	opened := map[string]any{"gate_id": g.ID, "kind": g.Kind, "options": g.Options, "context": g.Context, "allowed_actors": actors,
		"deadline": nil, "default_option": g.DefaultOption, "question": g.Question}
	execSQL(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
		VALUES(?,?,'gate.opened',?,?,'system','engine','event',?,?)`, gateOpened, fixtureTime, task, gateRun, gateRunCreated, string(jsonBytes(t, opened)))
	execSQL(t, db, `INSERT INTO gates(id,task_id,stage_run_id,kind,state,question,options_json,default_option,deadline,allowed_actors_json,context_json,opened_event_id,opened_at)
		VALUES(?,?,?,'failure','open',?,?,?,NULL,?,?,?,?)`, g.ID, task, gateRun, g.Question, string(jsonBytes(t, g.Options)), g.DefaultOption,
		string(jsonBytes(t, actors)), string(jsonBytes(t, g.Context)), gateOpened, fixtureTime)
	execSQL(t, db, "UPDATE tasks SET state='blocked', current_stage='execute' WHERE id=?", task)
	payload := map[string]any{"notification_id": gateNotification, "target": "faro-gates", "template": "gate_opened", "about_event_id": gateOpened}
	attempts := 0
	if state == "dispatched" {
		attempts = 1
	}
	execSQL(t, db, `INSERT INTO outbox(id,kind,task_id,caused_by_event,payload_json,state,attempts,created_at,dispatched_at)
		VALUES(?,'send_notification',?,?,?,?,?,?,CASE WHEN ?='dispatched' THEN ? END)`,
		gateCommand, task, gateOpened, string(jsonBytes(t, payload)), state, attempts, fixtureTime, state, fixtureTime)
	return g
}

func ptr[T any](v T) *T { return &v }

// requireGateMessage checks that a posted message lets the owner answer the gate.
func requireGateMessage(t *testing.T, content string, g contract.GateRecord) {
	t.Helper()
	parts := []string{example[contract.TaskSpec](t, "task-spec.research").Title, "execute", g.Question,
		string(*g.Context.FailureClass), string(g.Context.Source), "default: " + string(g.DefaultOption)}
	for _, option := range g.Options {
		parts = append(parts, "faro gate answer "+string(g.ID)+" "+string(option.ID))
	}
	for _, part := range parts {
		if !strings.Contains(content, part) {
			t.Errorf("gate message lacks %q:\n%s", part, content)
		}
	}
}

// awaitCommand waits for the gate's command to reach a state.
func (p *child) awaitCommand(t *testing.T, peer *sql.DB, state string) {
	t.Helper()
	p.await(t, "the gate notification "+state, func(ctx context.Context) bool {
		var got string
		err := peer.QueryRowContext(ctx, "SELECT state FROM outbox WHERE id=?", gateCommand).Scan(&got)
		return err == nil && got == state
	})
}

// finishedAttempts lists the recorded attempts of the gate's command.
func finishedAttempts(t *testing.T, peer *sql.DB) string {
	t.Helper()
	var got string
	must(t, peer.QueryRowContext(t.Context(), `SELECT coalesce(group_concat(causation_attempt||':'||json_extract(payload_json,'$.ok')||':'||
		coalesce(json_extract(payload_json,'$.result.message_ref'),'-')),'') FROM events
		WHERE kind='command.finished' AND causation_id=?`, gateCommand).Scan(&got))
	return got
}

// A gate opened before the daemon started reaches the webhook once, with what
// the owner needs to answer it, and its send is recorded.
func TestServeSendsGateNotificationOnce(t *testing.T) {
	f := newFixture(t)
	h := newHook(t)
	f.notifyTo(t, h)
	db, cfg := f.seedDB(t)
	g := seedGateNotification(t, db, cfg, f.pin, "pending")
	p := start(t, faroBinary, f)
	requireGateMessage(t, h.next(t), g)
	peer := f.openDB(t, "ro")
	p.awaitCommand(t, peer, "done")
	// Host 2026-12-03: a successful send has no error code, and health answered 500.
	health := readDocument(t, "health", f.cliOK(t, nil, nil, "health")).(*contract.Health)
	if health.Notifications.LastError != nil {
		t.Errorf("health last_error after a successful send = %+v", health.Notifications.LastError)
	}
	p.terminate(t)
	want(t, "recorded sends", finishedAttempts(t, peer), "1:1:1001")
	want(t, "posts", h.count(), 1)
}

// A daemon killed after claiming the gate's notification, before or during
// its send, leaves it to the next daemon, which sends and records it.
func TestServeDeliversNotificationAcrossKill(t *testing.T) {
	t.Run("claimed before the send", func(t *testing.T) {
		f := newFixture(t)
		h := newHook(t)
		f.notifyTo(t, h)
		db, cfg := f.seedDB(t)
		g := seedGateNotification(t, db, cfg, f.pin, "dispatched")
		p := start(t, faroBinary, f)
		requireGateMessage(t, h.next(t), g)
		peer := f.openDB(t, "ro")
		p.awaitCommand(t, peer, "done")
		p.terminate(t)
		want(t, "recorded sends", finishedAttempts(t, peer), "2:1:1001")
		want(t, "posts", h.count(), 1)
	})
	t.Run("killed during the send", func(t *testing.T) {
		f := newFixture(t)
		h := newHook(t)
		f.notifyTo(t, h)
		db, cfg := f.seedDB(t)
		g := seedGateNotification(t, db, cfg, f.pin, "pending")
		release := make(chan struct{})
		h.holdNext(release)
		p := start(t, faroBinary, f)
		first := h.next(t)
		must(t, p.cmd.Process.Kill())
		_ = p.exit(t, exitDeadline)
		close(release)
		peer := f.openDB(t, "ro")
		want(t, "unrecorded send", finishedAttempts(t, peer), "")
		again := start(t, faroBinary, f)
		second := h.next(t)
		requireGateMessage(t, second, g)
		want(t, "the same message", second, first)
		again.awaitCommand(t, peer, "done")
		again.terminate(t)
		// X-54: the killed send is not recorded, so it goes out once more.
		want(t, "recorded sends", finishedAttempts(t, peer), "2:1:1002")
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
	seedGateNotification(t, db, cfg, f.pin, "pending")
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
