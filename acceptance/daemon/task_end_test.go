package daemon_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// agentSecret stands for the key the orchestrating agent's webhook shares
// with Faro.
const agentSecret = "daemon-fixture-agent-secret"

// agentPost is one post the agent's webhook received, its signature checked
// by the receiver itself.
type agentPost struct {
	requestID string
	verified  bool
	body      contract.Notification
	raw       []byte
}

// agentHook is a local stand-in for the orchestrating agent's webhook.
type agentHook struct {
	server  *httptest.Server
	mu      sync.Mutex
	posts   []agentPost
	arrived chan agentPost
}

func newAgentHook(t *testing.T) *agentHook {
	t.Helper()
	h := &agentHook{arrived: make(chan agentPost, 16)}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		timestamp := r.Header.Get("X-Webhook-Timestamp")
		mac := hmac.New(sha256.New, []byte(agentSecret))
		mac.Write([]byte(timestamp + "."))
		mac.Write(raw)
		p := agentPost{requestID: r.Header.Get("X-Request-ID"), raw: raw,
			verified: timestamp != "" && hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(r.Header.Get("X-Webhook-Signature-V2")))}
		strict := json.NewDecoder(bytes.NewReader(raw))
		strict.DisallowUnknownFields()
		_ = strict.Decode(&p.body)
		h.mu.Lock()
		h.posts = append(h.posts, p)
		h.mu.Unlock()
		h.arrived <- p
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(h.server.Close)
	return h
}

func (h *agentHook) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.posts)
}

// next waits for a post; the deadline bounds a failure only.
func (h *agentHook) next(t *testing.T) agentPost {
	t.Helper()
	select {
	case p := <-h.arrived:
		return p
	case <-time.After(startDeadline):
		t.Fatal("no notification reached the agent's webhook")
		return agentPost{}
	}
}

// notifyBoth turns on the chat sink through chat and the agent sink
// through agent, its secret file written with mode.
func (f *fixture) notifyBoth(t *testing.T, chat *hook, agent *agentHook, mode os.FileMode) {
	t.Helper()
	file := filepath.Join(f.dir, "state", "webhook")
	put(t, file, []byte(chat.address()+"\n"))
	secret := filepath.Join(f.dir, "state", "agent.secret")
	put(t, secret, []byte(agentSecret+"\n"))
	must(t, os.Chmod(secret, mode))
	f.cfg["notify"] = document{"target": "faro-gates", "discord": document{"webhook_url_file": file}, "per_kind_min_interval_s": int64(0),
		"agent": document{"target": "agent", "url": agent.server.URL + "/hooks/faro", "secret_file": secret}}
	f.writeConfig(t)
}

// notifyOnEnd rewrites the fixture's research declaration to notify when a
// task of it ends.
func (f *fixture) notifyOnEnd(t *testing.T) {
	t.Helper()
	var d document
	must(t, json.Unmarshal(f.declaration, &d))
	d["notify_on_end"] = true
	f.declaration = jsonBytes(t, d)
	put(t, filepath.Join(f.dir, "types", "research.json"), f.declaration)
}

// A task created and cancelled through a running daemon reaches the agent's
// webhook once, signed, as JSON naming the task, its seq and outcome, with the
// notification id the store queued for it; the chat gets no per-event post
// (task 15686), only, by the wall clock, perhaps the day's digest.
func TestServeSendsATaskEndToTheAgentSinkAlone(t *testing.T) {
	f := newFixture(t)
	f.notifyOnEnd(t)
	chat, agent := newHook(t), newAgentHook(t)
	f.notifyBoth(t, chat, agent, 0600)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	spec := example[document](t, "task-spec.research")
	reply := decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response",
		f.cliOK(t, jsonBytes(t, spec), nil, "task", "create"))
	cancel := document{"schema": "faro.task-cancel.v1", "reason": "owner request", "idempotency_key": "daemon-end"}
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodPost,
		"http://faro/v1/tasks/"+string(reply.TaskID)+"/cancel", "", jsonBytes(t, cancel))
	response(t, resp, err, http.StatusOK)

	post := agent.next(t)
	if !post.verified {
		t.Errorf("the webhook post's signature does not verify: %s", post.raw)
	}
	b := post.body
	if b.Template != "task_ended" || b.TaskID == nil || *b.TaskID != reply.TaskID || b.Seq == nil || *b.Seq != reply.Seq ||
		b.TaskEnd == nil || b.TaskEnd.Outcome.Code != "cancelled" || b.TaskEnd.WorkType != "research" {
		t.Errorf("webhook body = %s", post.raw)
	}
	peer := f.openDB(t, "ro")
	p.await(t, "the agent's task_ended row sent", func(ctx context.Context) bool {
		var n int
		err := peer.QueryRowContext(ctx, `SELECT count(*) FROM outbox WHERE kind='send_notification' AND state='done'
			AND json_extract(payload_json,'$.template')='task_ended' AND json_extract(payload_json,'$.sink')='agent'`).Scan(&n)
		return err == nil && n == 1
	})
	var queued string
	must(t, peer.QueryRowContext(t.Context(), `SELECT json_extract(payload_json,'$.notification_id') FROM outbox
		WHERE kind='send_notification' AND json_extract(payload_json,'$.target')='agent'`).Scan(&queued))
	want(t, "X-Request-ID", post.requestID, queued)
	want(t, "notification_id", string(b.NotificationID), queued)
	p.terminate(t)
	want(t, "chat posts", chat.count(), 0)
	var rows int
	must(t, peer.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox WHERE kind='send_notification'
		AND json_extract(payload_json,'$.template')='task_ended'`).Scan(&rows))
	want(t, "task_ended rows", rows, 1)
	want(t, "agent posts", agent.count(), 1)
	if strings.Contains(p.output.String(), agentSecret) {
		t.Error("the daemon's output names the webhook secret")
	}
}

// A webhook secret file others can read stops serve and validate alike with
// schema_invalid naming notify.agent.secret_file, before any socket.
func TestServeRefusesAnUnsafeWebhookSecret(t *testing.T) {
	f := newFixture(t)
	f.notifyBoth(t, newHook(t), newAgentHook(t), 0644)
	got := start(t, faroBinary, f).refuse(t, exitDeadline)
	requireDiagnosticCode(t, got, "schema_invalid")
	if !strings.Contains(got, "notify.agent.secret_file") || strings.Contains(got, agentSecret) {
		t.Errorf("startup refusal should name notify.agent.secret_file and not the secret, got:\n%s", got)
	}
	if _, err := os.Stat(f.socket); err == nil {
		t.Error("a refused start left a socket")
	}
	_, stderr, err := f.cli(t, nil, nil, "config", "validate")
	if err == nil || !strings.Contains(stderr, "notify.agent.secret_file") || strings.Contains(stderr, agentSecret) {
		t.Errorf("config validate = %v, stderr:\n%s", err, stderr)
	}
}
