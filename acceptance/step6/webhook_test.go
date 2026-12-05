package step6_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/webhook"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/notify"
)

// hmacSecret stands for the key the orchestrating agent's webhook shares
// with Faro.
const hmacSecret = "fixture-hmac-secret"

// secretFile writes content to a fresh secret file with mode.
func secretFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "webhook.secret")
	must(t, os.WriteFile(path, []byte(content), 0600))
	must(t, os.Chmod(path, mode))
	return path
}

// post is one request the receiver got.
type post struct {
	method, path, contentType   string
	timestamp, signature, reqID string
	body                        []byte
}

// signature is the receiver's own check: lowercase hex HMAC-SHA256 of
// "<timestamp>.<raw body>" keyed by the shared secret.
func signature(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// receiver records every post and answers 204.
func receiver(t *testing.T) (*httptest.Server, func() []post) {
	t.Helper()
	var mu sync.Mutex
	var posts []post
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		posts = append(posts, post{method: r.Method, path: r.URL.Path, contentType: r.Header.Get("Content-Type"),
			timestamp: r.Header.Get("X-Webhook-Timestamp"), signature: r.Header.Get("X-Webhook-Signature-V2"),
			reqID: r.Header.Get("X-Request-ID"), body: body})
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	return server, func() []post {
		mu.Lock()
		defer mu.Unlock()
		return append([]post(nil), posts...)
	}
}

// Each post carries the notification as common.v1 notification JSON, the
// adapter clock's unix seconds, a signature an independent HMAC over
// "<timestamp>.<body>" verifies, and the notification id for the receiver's
// idempotency; the secret is never sent.
func TestWebhookSinkSignsEachPost(t *testing.T) {
	server, posts := receiver(t)
	now := instant(minute)
	adapter, err := webhook.New(server.URL+"/hooks/faro", secretFile(t, hmacSecret+"\n", 0600), livewait.Bound(t), func() time.Time { return now })
	must(t, err)

	task, gate, ref, cost := contract.UUID(id(10)), contract.UUID(id(310)), "faro/63-f980545f@64b088f", contract.Decimal("1.25")
	ended := notify.Message{ID: contract.UUID(id(601)), Target: "agent", Kind: "task_ended",
		Title: "checked: Fix the parser", Body: "task 63 dev.repo-lite\nfaro task show " + string(task),
		TaskID: &task, Seq: new(contract.Seq(63)),
		TaskEnd: &contract.TaskEnd{Title: "Fix the parser", WorkType: "dev.repo-lite",
			Outcome: contract.Outcome{Code: "checked", DeliveryRef: &ref}, CostUSD: &cost, DurationS: 723}}
	opened := notify.Message{ID: contract.UUID(id(602)), Target: "agent", Kind: contract.NotificationTemplateGateOpened,
		Title: "failure: Fix the parser", Body: "stage check\nretry: faro gate answer " + string(gate) + " retry",
		TaskID: &task, GateID: &gate, Seq: new(contract.Seq(63))}

	for i, m := range []notify.Message{ended, opened} {
		now = instant(minute).Add(time.Duration(i) * 5 * time.Second)
		_, err := adapter.Send(t.Context(), m)
		must(t, err)
		got := posts()
		want(t, len(got), i+1)
		p := got[i]
		want(t, p.method, http.MethodPost)
		want(t, p.path, "/hooks/faro")
		want(t, p.contentType, "application/json")
		want(t, p.timestamp, strconv.FormatInt(now.Unix(), 10))
		want(t, p.signature, signature(hmacSecret, p.timestamp, p.body))
		want(t, p.reqID, string(m.ID))
		if bytes.Contains(p.body, []byte(hmacSecret)) {
			t.Error("the post carries the secret")
		}
		_, err = decode.Decode("faro/common.v1#/$defs/notification", p.body)
		must(t, err)
		var n contract.Notification
		strict := json.NewDecoder(bytes.NewReader(p.body))
		strict.DisallowUnknownFields()
		must(t, strict.Decode(&n))
		want(t, n.Schema, "faro.notification.v1")
		want(t, n.NotificationID, m.ID)
		want(t, n.Template, m.Kind)
		want(t, n.Text, m.Title+"\n"+m.Body)
		want(t, encoded(t, []any{n.TaskID, n.Seq, n.GateID, n.TaskEnd}), encoded(t, []any{m.TaskID, m.Seq, m.GateID, m.TaskEnd}))
	}
	if signature("another-secret", posts()[0].timestamp, posts()[0].body) == posts()[0].signature {
		t.Error("the signature does not depend on the secret")
	}
}

// The receiver's answer maps to the Notifier port's codes as the chat
// adapter's does: 2xx sent, 400 and 413 refused, any other status, a redirect
// (never followed) or a lost connection unavailable, the deadline a timeout;
// no error names the secret.
func TestWebhookSinkMapsAnswersWithoutTheSecret(t *testing.T) {
	var answer atomic.Pointer[func(http.ResponseWriter, *http.Request)]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*answer.Load())(w, r) }))
	t.Cleanup(server.Close)
	file := secretFile(t, hmacSecret+"\n", 0600)
	clock := func() time.Time { return instant(minute) }
	adapter, err := webhook.New(server.URL+"/hooks/faro", file, livewait.Bound(t), clock)
	must(t, err)
	late, err := webhook.New(server.URL+"/hooks/faro", file, 200*time.Millisecond, clock)
	must(t, err)
	m := notify.Message{ID: contract.UUID(id(1)), Target: "agent", Kind: contract.NotificationTemplateAlert,
		Title: "disk_low: run-root", Body: "subject run-root\nalert"}

	accept := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }
	answer.Store(&accept)
	_, err = adapter.Send(t.Context(), m)
	must(t, err)

	release := make(chan struct{})
	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter, *http.Request)
		code   contract.EventPayloadCommandFinishedErrorCode
	}{
		{"refused", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }, "rejected"},
		{"too large", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusRequestEntityTooLarge) }, "rejected"},
		{"unauthorized", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }, "unavailable"},
		{"down", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }, "unavailable"},
		{"redirected", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/elsewhere" {
				t.Error("the adapter followed a redirect")
			}
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}, "unavailable"},
		{"hung up", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}, "unavailable"},
		{"too late", func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}, "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer.Store(&tc.answer)
			sender := adapter
			if tc.code == "timeout" {
				sender = late
			}
			_, err := sender.Send(t.Context(), m)
			var failure *notify.Failure
			if !errors.As(err, &failure) || failure.Code != tc.code {
				t.Fatalf("send error %v, want code %s", err, tc.code)
			}
			if strings.Contains(err.Error(), hmacSecret) {
				t.Errorf("error names the secret: %v", err)
			}
		})
	}
	close(release)
}

// The adapter refuses, before any send, a secret file that is not an
// owner-only 0600 regular file holding one line, and an address that is not
// an absolute http or https URL naming a host; no refusal names the secret.
func TestWebhookSinkRefusesAnUnsafeSecretFile(t *testing.T) {
	good := secretFile(t, hmacSecret+"\n", 0600)
	link := filepath.Join(t.TempDir(), "linked.secret")
	must(t, os.Symlink(good, link))
	clock := func() time.Time { return instant(minute) }
	for name, file := range map[string]string{
		"group readable": secretFile(t, hmacSecret+"\n", 0640),
		"world readable": secretFile(t, hmacSecret+"\n", 0644),
		"a symlink":      link,
		"empty":          secretFile(t, "", 0600),
		"a blank line":   secretFile(t, "\n", 0600),
		"two lines":      secretFile(t, hmacSecret+"\n"+hmacSecret+"\n", 0600),
		"absent":         filepath.Join(t.TempDir(), "absent.secret"),
		"a directory":    t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := webhook.New("https://hooks.invalid/faro", file, time.Second, clock)
			if err == nil {
				t.Fatal("secret file accepted")
			}
			if strings.Contains(err.Error(), hmacSecret) {
				t.Errorf("refusal names the secret: %v", err)
			}
		})
	}
	for _, address := range []string{"", "hooks.invalid/faro", "/hooks/faro", "ftp://hooks.invalid/faro",
		"https:/hooks/faro", "https:hooks.invalid/faro", "https:///hooks/faro", "http://:8080/hooks/faro"} {
		if _, err := webhook.New(address, good, time.Second, clock); err == nil {
			t.Errorf("address %q accepted", address)
		}
	}
	_, err := webhook.New("https://hooks.invalid/faro", good, time.Second, clock)
	must(t, err)
}
