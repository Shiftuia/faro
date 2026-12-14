package step6_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/discord"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/notify"
)

// recorder is the acceptance implementation of the Notifier port: it keeps
// every message it is handed and fails those fail returns an error for. One
// pass sends each sink's rows side by side, so a send takes the lock; the
// test reads sent only between passes.
type recorder struct {
	mu   sync.Mutex
	sent []notify.Message
	fail func(notify.Message) error
}

func (r *recorder) Send(_ context.Context, m notify.Message) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, m)
	if r.fail != nil {
		if err := r.fail(m); err != nil {
			return "", err
		}
	}
	return "message-" + strconv.Itoa(len(r.sent)), nil
}

// ofKind lists the sent messages of one template, in send order.
func (r *recorder) ofKind(kind contract.NotificationTemplate) []notify.Message {
	var out []notify.Message
	for _, m := range r.sent {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

// sends counts the messages of one notification handed to the port.
func (r *recorder) sends(id contract.UUID) int {
	n := 0
	for _, m := range r.sent {
		if m.ID == id {
			n++
		}
	}
	return n
}

// notifier is the writer and the notification sender over one fake clock;
// its recorder stands for the chat sink and, when f.cfg configures one, the
// agent sink (each message names its target).
type notifier struct {
	now time.Time
	e   *engine.Engine
	out *recorder
	n   *dispatch.Notifications
}

func (f *fixture) notifier(t *testing.T) *notifier {
	t.Helper()
	s := &notifier{now: instant(minute), out: &recorder{}}
	clock := func() time.Time { return s.now }
	s.e = engine.New(f.db, f.cfg, suiteRoles(), clock, nil)
	s.n = dispatch.NewNotifications(f.db, s.e, dispatch.Sinks{Chat: s.out, Agent: s.out}, f.cfg, clock)
	return s
}

// pass runs one notification pass at minute + offset.
func (s *notifier) pass(t *testing.T, offset time.Duration) {
	t.Helper()
	s.now = instant(minute).Add(offset)
	must(t, s.n.Once(t.Context()))
}

// withGateAgent adds the agent sink taking only gate_opened: since task
// 15686 a gate reaches the agent sink alone, never the chat, and every other
// template stays with the chat.
func withGateAgent(cfg contract.Config) contract.Config {
	return withAgentSink(cfg, contract.NotificationTemplateGateOpened)
}

// queueGateNotification stores the send_notification the writer queues for
// the agent sink with task n's gate.opened, as notify.For builds it.
func (f *fixture) queueGateNotification(t *testing.T, n int) (command, notification string) {
	t.Helper()
	command, notification = id(n+500), id(n+501)
	payload := object{"notification_id": notification, "target": agentTarget, "sink": "agent",
		"template": "gate_opened", "about_event_id": id(n + 400)}
	write(t, f.db, `INSERT INTO outbox(id,kind,task_id,caused_by_event,payload_json,state,created_at)
 VALUES(?,'send_notification',?,?,?,'pending',?)`, command, id(n), id(n+400), encoded(t, payload), minute)
	return command, notification
}

func notificationText(m notify.Message) string { return m.Title + "\n" + m.Body }

// requireSent checks the one command.finished of a sent attempt.
func requireSent(t *testing.T, f *fixture, command string, attempt int, ref string) {
	t.Helper()
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||attempts FROM outbox WHERE id=?", command), "done/"+strconv.Itoa(attempt))
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events e JOIN outbox o ON o.result_event_id=e.id
		WHERE o.id=? AND e.kind='command.finished' AND e.causation_kind='command' AND e.causation_id=o.id
		AND e.causation_attempt=? AND json_extract(e.payload_json,'$.ok')=1
		AND json_extract(e.payload_json,'$.kind')='send_notification'
		AND json_extract(e.payload_json,'$.result.message_ref')=?`, command, attempt, ref), 1)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='command.finished' AND causation_id=?", command), 1)
}

// A gate's message carries what the owner needs to answer it, and a sent
// notification is never sent again.
func TestGateNotificationMessage(t *testing.T) {
	f := setup(t)
	f.cfg = withGateAgent(f.cfg)
	f.failureGate(t, 10)
	command, notification := f.queueGateNotification(t, 10)
	s := f.notifier(t)
	s.pass(t, 0)
	want(t, len(s.out.sent), 1)
	m := s.out.sent[0]
	want(t, m.ID, contract.UUID(notification))
	want(t, m.Target, agentTarget)
	want(t, m.Kind, contract.NotificationTemplateGateOpened)
	if m.GateID == nil || *m.GateID != contract.UUID(id(310)) || m.TaskID == nil || *m.TaskID != contract.UUID(id(10)) {
		t.Fatalf("message ids: gate %v task %v", m.GateID, m.TaskID)
	}
	g := example[contract.GateRecord](t, "gate.failure")
	text := notificationText(m)
	for _, part := range []string{
		example[contract.TaskSpec](t, "task-spec.research").Title, "execute", string(g.Kind), g.Question,
		string(*g.Context.FailureClass), string(g.Context.Source), "default: " + string(g.DefaultOption),
	} {
		if !strings.Contains(text, part) {
			t.Errorf("gate message lacks %q:\n%s", part, text)
		}
	}
	for _, option := range g.Options {
		if answer := "faro gate answer " + id(310) + " " + string(option.ID); !strings.Contains(text, answer) {
			t.Errorf("gate message lacks %q:\n%s", answer, text)
		}
	}
	requireSent(t, f, command, 1, "message-1")
	s.pass(t, time.Hour)
	want(t, len(s.out.sent), 1)

	t.Run("bounded", func(t *testing.T) {
		f.failureGate(t, 20)
		question := strings.Repeat("é", 4000)
		write(t, f.db, "UPDATE gates SET question=? WHERE id=?", question, id(320))
		write(t, f.db, "UPDATE events SET payload_json=json_set(payload_json,'$.question',?) WHERE id=?", question, id(420))
		f.queueGateNotification(t, 20)
		s.pass(t, 2*time.Hour)
		want(t, len(s.out.sent), 2)
		m := s.out.sent[1]
		text := notificationText(m)
		if !utf8.ValidString(text) || utf8.RuneCountInString(text) > 2000 {
			t.Fatalf("message of %d characters, valid UTF-8 %t", utf8.RuneCountInString(text), utf8.ValidString(text))
		}
		if !strings.Contains(text, strings.Repeat("é", 100)) {
			t.Errorf("the question was dropped instead of cut:\n%s", text)
		}
		for _, option := range g.Options {
			if answer := "faro gate answer " + id(320) + " " + string(option.ID); !strings.Contains(text, answer) {
				t.Errorf("bounded message lacks %q", answer)
			}
		}
	})
}

// An alert's message names its kind, subject and severity, and its clearing
// says so.
func TestAlertNotificationMessages(t *testing.T) {
	f := setup(t)
	f.cfg.Notify.PerKindMinIntervalS = 0
	s := f.notifier(t)
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "run-root"))
	s.pass(t, 0)
	must(t, s.e.ClearAlert(t.Context(), contract.AlertKindNoRunnableAccount, "run-root"))
	s.pass(t, time.Second)
	want(t, len(s.out.sent), 2)
	for i, parts := range [][]string{{"no_runnable_account", "run-root", "alert"}, {"no_runnable_account", "run-root", "cleared"}} {
		want(t, s.out.sent[i].Kind, contract.NotificationTemplateAlert)
		for _, part := range parts {
			if text := notificationText(s.out.sent[i]); !strings.Contains(text, part) {
				t.Errorf("alert message %d lacks %q:\n%s", i, part, text)
			}
		}
	}
}

// requireRetry checks the failed command's result and the retry it queued.
func requireRetry(t *testing.T, f *fixture, failed, notification string, code string, failedSends int, due time.Duration) string {
	t.Helper()
	want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", failed), "failed")
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events e JOIN outbox o ON o.result_event_id=e.id
		WHERE o.id=? AND json_extract(e.payload_json,'$.ok')=0 AND json_extract(e.payload_json,'$.error.code')=?
		AND json_extract(e.payload_json,'$.error.retryable')=1`, failed, code), 1)
	retry := scalar[string](t, f.peer, `SELECT next.id FROM outbox o JOIN outbox next ON next.caused_by_event=o.result_event_id
		WHERE o.id=? AND next.kind='send_notification' AND next.state='pending' AND next.attempts=0`, failed)
	want(t, scalar[string](t, f.peer, `SELECT json_extract(payload_json,'$.notification_id')||'/'||
		json_extract(payload_json,'$.failed_sends')||'/'||not_before FROM outbox WHERE id=?`, retry),
		notification+"/"+strconv.Itoa(failedSends)+"/"+instant(minute).Add(due).Format("2006-01-02T15:04:05.000000000Z"))
	return retry
}

func openFailureAlerts(t *testing.T, f *fixture) int {
	t.Helper()
	return scalar[int](t, f.peer, `SELECT count(*) FROM alerts WHERE kind='notification_failed' AND subject=?
		AND cleared_event_id IS NULL`, *f.cfg.Notify.Target)
}

// Failed sends retry with backoff under the same notification id; the third
// failure in a row raises notification_failed and the next sent message
// clears it.
func TestNotificationFailureRetriesThenAlerts(t *testing.T) {
	f := setup(t)
	f.cfg.Notify.PerKindMinIntervalS = 0
	f.cfg.Retry.TransientBackoffS = []int{60, 300}
	s := f.notifier(t)
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "run-root"))
	first := scalar[string](t, f.peer, "SELECT id FROM outbox WHERE kind='send_notification'")
	notification := scalar[string](t, f.peer, "SELECT json_extract(payload_json,'$.notification_id') FROM outbox WHERE id=?", first)
	s.out.fail = func(notify.Message) error {
		return &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeUnavailable, Detail: "status 503"}
	}
	s.pass(t, 0)
	second := requireRetry(t, f, first, notification, "unavailable", 1, 60*time.Second)
	s.pass(t, 59*time.Second)
	want(t, s.out.sends(contract.UUID(notification)), 1)
	s.pass(t, 60*time.Second)
	third := requireRetry(t, f, second, notification, "unavailable", 2, 360*time.Second)
	want(t, openFailureAlerts(t, f), 0)
	s.pass(t, 360*time.Second)
	fourth := requireRetry(t, f, third, notification, "unavailable", 3, 660*time.Second)
	want(t, openFailureAlerts(t, f), 1)

	s.out.fail = nil
	s.pass(t, 660*time.Second)
	want(t, s.out.sends(contract.UUID(notification)), 4)
	want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", fourth), "done")
	want(t, openFailureAlerts(t, f), 0)
}

// A message the adapter refuses is not sent again: the alert opens at once.
func TestRefusedNotificationIsNotRetried(t *testing.T) {
	f := setup(t)
	s := f.notifier(t)
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "run-root"))
	first := scalar[string](t, f.peer, "SELECT id FROM outbox WHERE kind='send_notification'")
	s.out.fail = func(notify.Message) error {
		return &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeRejected, Detail: "status 400"}
	}
	s.pass(t, 0)
	want(t, scalar[string](t, f.peer, `SELECT o.state||'/'||json_extract(e.payload_json,'$.error.code')||'/'||
		json_extract(e.payload_json,'$.error.retryable') FROM outbox o JOIN events e ON e.id=o.result_event_id WHERE o.id=?`, first),
		"failed/rejected/0")
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox WHERE kind='send_notification' AND
		json_extract(payload_json,'$.notification_id')=(SELECT json_extract(payload_json,'$.notification_id') FROM outbox WHERE id=?)`, first), 1)
	want(t, openFailureAlerts(t, f), 1)
}

// A template other than gate_opened waits the configured interval after its
// last sent message, unclaimed; a gate (the agent sink's) never waits.
func TestNotificationRateLimitPerKind(t *testing.T) {
	f := setup(t)
	f.cfg = withGateAgent(f.cfg)
	f.cfg.Notify.PerKindMinIntervalS = 600
	s := f.notifier(t)
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "first"))
	s.pass(t, 0)
	want(t, len(s.out.sent), 1)
	must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, "second"))
	second := scalar[string](t, f.peer, "SELECT id FROM outbox WHERE kind='send_notification' AND state='pending'")
	f.failureGate(t, 10)
	f.queueGateNotification(t, 10)
	s.pass(t, 0)
	want(t, len(s.out.sent), 2)
	want(t, s.out.sent[1].Kind, contract.NotificationTemplateGateOpened)
	want(t, s.out.sent[1].Target, agentTarget)
	s.pass(t, 599*time.Second)
	want(t, len(s.out.sent), 2)
	want(t, scalar[string](t, f.peer, "SELECT state||'/'||attempts FROM outbox WHERE id=?", second), "pending/0")
	s.pass(t, 600*time.Second)
	want(t, len(s.out.sent), 3)
	want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", second), "done")
}

// Two messages of one template due in the same pass, as after a restart, are
// still one interval apart: a send counts at once, not from the next pass.
func TestNotificationRateLimitWithinOnePass(t *testing.T) {
	f := setup(t)
	f.cfg = withGateAgent(f.cfg)
	f.cfg.Notify.PerKindMinIntervalS = 600
	s := f.notifier(t)
	for _, subject := range []string{"first", "second", "third"} {
		must(t, s.e.RaiseAlert(t.Context(), contract.AlertKindNoRunnableAccount, subject))
	}
	f.failureGate(t, 10)
	f.queueGateNotification(t, 10)
	s.pass(t, 0)
	want(t, len(s.out.sent), 2)
	want(t, len(s.out.ofKind(contract.NotificationTemplateGateOpened)), 1)
	want(t, len(s.out.ofKind(contract.NotificationTemplateAlert)), 1)
	want(t, scalar[string](t, f.peer, `SELECT group_concat(state||'/'||attempts) FROM (SELECT state, attempts FROM outbox
		WHERE kind='send_notification' AND json_extract(payload_json,'$.template')='alert' ORDER BY seq)`), "done/1,pending/0,pending/0")
	s.pass(t, 599*time.Second)
	want(t, len(s.out.sent), 2)
	s.pass(t, 600*time.Second)
	want(t, len(s.out.sent), 3)
	s.pass(t, 1199*time.Second)
	want(t, len(s.out.sent), 3)
	s.pass(t, 1200*time.Second)
	want(t, len(s.out.sent), 4)
}

// A gate notification's attempts, outcomes and retries stay in its task's
// history.
func TestFailedGateNotificationKeepsItsTask(t *testing.T) {
	f := setup(t)
	f.cfg = withGateAgent(f.cfg)
	f.cfg.Retry.TransientBackoffS = []int{60}
	f.failureGate(t, 10)
	first, notification := f.queueGateNotification(t, 10)
	s := f.notifier(t)
	s.out.fail = func(notify.Message) error {
		return &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeUnavailable, Detail: "status 503"}
	}
	s.pass(t, 0)
	retry := requireRetry(t, f, first, notification, "unavailable", 1, 60*time.Second)
	s.out.fail = nil
	s.pass(t, 60*time.Second)
	want(t, scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", retry), "done")
	for _, command := range []string{first, retry} {
		want(t, scalar[string](t, f.peer, `SELECT coalesce(o.task_id,'none')||'/'||coalesce(e.task_id,'none') FROM outbox o JOIN events e
			ON e.id=o.result_event_id WHERE o.id=?`, command), id(10)+"/"+id(10))
	}
}

// webhookSecret stands for the token part of a real webhook address.
const webhookSecret = "fixture-webhook-secret"

// The adapter posts one JSON message that mentions no one, maps the answer to
// the port's failure codes, and never names the webhook address.
func TestNotifierAdapterPostsWithoutSecrets(t *testing.T) {
	var answers atomic.Pointer[func(http.ResponseWriter, *http.Request)]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*answers.Load())(w, r) }))
	t.Cleanup(server.Close)
	file := filepath.Join(t.TempDir(), "webhook")
	address := server.URL + "/api/webhooks/1/" + webhookSecret
	must(t, os.WriteFile(file, []byte(address+"\n"), 0600))
	// Only the "too late" case is about the send timeout; every other answer
	// must arrive, so it gets the shared liveness bound.
	adapter, err := discord.New(file, livewait.Bound(t))
	must(t, err)
	late, err := discord.New(file, 200*time.Millisecond)
	must(t, err)
	m := notify.Message{ID: contract.UUID(id(1)), Target: "faro-gates", Kind: contract.NotificationTemplateAlert,
		Title: "Alert disk_low", Body: "@everyone subject run-root"}
	noSecret := func(err error) {
		t.Helper()
		if err != nil && (strings.Contains(err.Error(), webhookSecret) || strings.Contains(err.Error(), address)) {
			t.Errorf("error names the webhook: %v", err)
		}
	}

	accept := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content         string `json:"content"`
			AllowedMentions struct {
				Parse []string `json:"parse"`
			} `json:"allowed_mentions"`
		}
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/webhooks/1/"+webhookSecret || r.URL.Query().Get("wait") != "true" ||
			json.Unmarshal(raw, &body) != nil || body.Content != notificationText(m) || body.AllowedMentions.Parse == nil ||
			len(body.AllowedMentions.Parse) != 0 {
			t.Errorf("posted %s %s: %s", r.Method, r.URL, raw)
		}
		_, _ = io.WriteString(w, `{"id":"112233"}`)
	}
	answers.Store(&accept)
	ref, err := adapter.Send(t.Context(), m)
	must(t, err)
	want(t, ref, "112233")

	release := make(chan struct{})
	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request)
		code   contract.EventPayloadCommandFinishedErrorCode
	}{
		{"refused", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }, "rejected"},
		{"throttled", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }, "unavailable"},
		{"down", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }, "unavailable"},
		{"redirected", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/elsewhere" {
				t.Error("the adapter followed a redirect")
			}
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}, "unavailable"},
		{"too late", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}, "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answers.Store(&tc.answer)
			sender := adapter
			if tc.code == "timeout" {
				sender = late
			}
			_, err := sender.Send(t.Context(), m)
			var failure *notify.Failure
			if !errors.As(err, &failure) || failure.Code != tc.code {
				t.Fatalf("send error %v, want code %s", err, tc.code)
			}
			noSecret(err)
		})
	}
	close(release)

	for name, content := range map[string]string{"relative": "webhook/" + webhookSecret, "not http": "ftp://host/" + webhookSecret} {
		t.Run("startup refuses "+name, func(t *testing.T) {
			bad := filepath.Join(t.TempDir(), "webhook")
			must(t, os.WriteFile(bad, []byte(content), 0600))
			_, err := discord.New(bad, time.Second)
			if err == nil {
				t.Fatalf("webhook file %q accepted", name)
			}
			noSecret(err)
		})
	}
	if _, err := discord.New(filepath.Join(t.TempDir(), "absent"), time.Second); err == nil {
		t.Error("a missing webhook file was accepted")
	}
}

// Task 5559 AC-1. A gate message's answer line for an option whose gate kind table entry needs extend_budget_s (a
// failure gate's extend_budget) ends in `--extend-budget-s <seconds>`, so the copied command is one the CLI accepts;
// every other option's line is the bare command.
func TestGateNotificationExtendBudgetLineNamesSeconds(t *testing.T) {
	f := setup(t)
	f.cfg = withGateAgent(f.cfg)
	f.failureGate(t, 10)
	f.queueGateNotification(t, 10)
	s := f.notifier(t)
	s.pass(t, 0)
	want(t, len(s.out.sent), 1)
	lines := strings.Split(s.out.sent[0].Body, "\n")

	g := example[contract.GateRecord](t, "gate.failure")
	spec, ok := contract.GateKindTable(g.Kind)
	if !ok {
		t.Fatalf("no gate kind table entry for %s", g.Kind)
	}
	extends := false
	for _, o := range g.Options {
		line := string(o.Label) + ": faro gate answer " + id(310) + " " + string(o.ID)
		for _, fo := range spec.FixedOptions {
			if fo.ID == o.ID && fo.NeedsExtendBudgetS {
				line += " --extend-budget-s <seconds>"
				extends = true
			}
		}
		found := false
		for _, l := range lines {
			found = found || l == line
		}
		if !found {
			t.Errorf("gate message has no line %q:\n%s", line, s.out.sent[0].Body)
		}
	}
	if !extends {
		t.Fatal("the failure gate example offers no option that needs extend_budget_s")
	}
}
