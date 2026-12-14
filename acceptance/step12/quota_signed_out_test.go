package step12_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// Task 1536: a signed-out account is a state, not a disabled account: a run on it that ends failed auth raises its
// account_signed_out alert (subject the account id) in that end's transaction, notified as any alert reaches
// Discord; while the alert is open the router does not route to the account. Only the owner's
// POST /v1/quota/{account}/signed-in (control) clears it, appending alert.cleared by the owner's actor.

// auth is the failure of an expired login.
var auth = object{"class": "auth", "http_status": 401, "resets_at": nil}

func signedInBody(key string) object {
	return object{"schema": "faro.account-signed-in.v1", "idempotency_key": key}
}

func signedInPath(account string) string { return "/v1/quota/" + account + "/signed-in" }

// openSignedOut lists the subjects of the open account_signed_out alerts.
func openSignedOut(t *testing.T, f *fixture) string {
	t.Helper()
	return strings.Join(rowsOf(t, f.peer, `SELECT subject FROM alerts WHERE kind='account_signed_out'
		AND cleared_event_id IS NULL ORDER BY subject`), ",")
}

// signedOutNotices counts the alert notifications about the raise of account's account_signed_out alert.
func signedOutNotices(t *testing.T, f *fixture, account string) int {
	t.Helper()
	return scalar[int](t, f.peer, `SELECT count(*) FROM outbox o JOIN events ev ON ev.id=json_extract(o.payload_json,'$.about_event_id')
		WHERE o.kind='send_notification' AND json_extract(o.payload_json,'$.template')='alert' AND ev.kind='alert.raised'
		AND json_extract(ev.payload_json,'$.kind')='account_signed_out' AND json_extract(ev.payload_json,'$.subject')=?`, account)
}

// routeOf is the cli/account the start command of task's starting run names.
func routeOf(t *testing.T, f *fixture, e *engine.Engine, task contract.UUID) (job, string) {
	t.Helper()
	j := admitted(t, f, e, task)
	_, _, route := admittedJob(t, f, j.run)
	return j, route
}

// Task 1536: an expired login signs its account out: the run's failure gate opens on it with no failover, the
// account's one account_signed_out alert opens and is notified, and /v1/quota shows the account signed out since
// that end. New work falls through to the next account, then the next candidate, never to a signed-out account;
// once the owner signs the account in, the alert clears and the account takes work again.
func TestAuthFailureSignsTheAccountOut(t *testing.T) {
	f := codexRouting(t)
	// The alert is notified on the agent sink: the chat takes no per-event notification (task 15686).
	f.cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: "agent", URL: "http://127.0.0.1:9/hooks/faro",
		SecretFile: "/run/faro/webhook.secret"}
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	first, route := routeOf(t, f, e, submit(t, w, "signed-out-first"))
	want(t, route, "codex/codex-a")
	now = instant(minute)
	endAt(t, f, e, first, minute, auth, nil)

	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", first.task), 1)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=? AND stage_run_id=? AND kind='failure' AND state='open'",
		first.task, first.run), 1)
	want(t, openSignedOut(t, f), "codex-a")
	want(t, signedOutNotices(t, f, "codex-a"), 1)
	q := quotaOf(t, f, minute)
	a := quotaAccount(t, q, "codex-a")
	want(t, a["state"], any("signed_out"))
	quotaInstant(t, "signed_out_since", a["signed_out_since"], minute)
	for _, id := range []string{"primary-account", "codex-off", "codex-b"} {
		want(t, quotaAccount(t, q, id)["state"], any("ok"))
	}

	second, route := routeOf(t, f, e, submit(t, w, "signed-out-second"))
	want(t, route, "codex/codex-b")
	endAt(t, f, e, second, minute, auth, nil)
	want(t, openSignedOut(t, f), "codex-a,codex-b")
	want(t, signedOutNotices(t, f, "codex-a"), 1)
	want(t, signedOutNotices(t, f, "codex-b"), 1)

	_, route = routeOf(t, f, e, submit(t, w, "signed-out-third"))
	want(t, route, "subscription/primary-account")

	now = instant(gateTime)
	reply := post(t, w, signedInPath("codex-a"), signedInBody("signed-in-codex-a"), http.StatusOK)
	want(t, reply["replayed"], any(false))
	want(t, scalar[string](t, f.peer, "SELECT kind||'/'||actor_id FROM events WHERE id=?", reply["event_id"]), "alert.cleared/reviewer")
	want(t, openSignedOut(t, f), "codex-b")
	a = quotaAccount(t, quotaOf(t, f, gateTime), "codex-a")
	want(t, a["state"], any("ok"))
	want(t, a["signed_out_since"], nil)

	// The subscription account (max_concurrent 1) is held by the third task's run.
	_, route = routeOf(t, f, e, submit(t, w, "signed-out-fourth"))
	want(t, route, "codex/codex-a")
}

// Task 1536: with every account it could use signed out, new work waits account_signed_out naming them instead of
// starting or failing, and starts once the owner signs the account in.
func TestSignedOutAccountWaitsUntilSignedIn(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	first := admitted(t, f, e, submit(t, w, "signed-out-only"))
	now = instant(minute)
	endAt(t, f, e, first, minute, auth, nil)
	want(t, openSignedOut(t, f), "primary-account")

	second := submit(t, w, "signed-out-waits")
	must(t, e.Schedule(t.Context()))
	starts := func() int { return scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'") }
	want(t, starts(), 1)
	waits := read(t, f.reads(at(minute)), "/v1/tasks/"+string(second), schemaTask)["waits"]
	signedOut := waitOf(t, waits, "account_signed_out")
	if signedOut == nil || waitOf(t, waits, "account_off") != nil {
		t.Fatalf("new work for the only account, signed out, waits %v; want account_signed_out and no account_off", waits)
	}
	want(t, strings.Join(strs(t, signedOut["accounts"]), ","), "primary-account")

	post(t, w, signedInPath("primary-account"), signedInBody("signed-in-primary"), http.StatusOK)
	must(t, e.Schedule(t.Context()))
	want(t, starts(), 2)
	if waitOf(t, read(t, f.reads(at(minute)), "/v1/tasks/"+string(second), schemaTask)["waits"], "account_signed_out") != nil {
		t.Error("the task still waits account_signed_out after the account was signed in")
	}
}

// Task 1536: the signed-in write needs control, a configured account that is signed out and a well-formed body
// without free text; a repeat of its key replays, the same key for another account conflicts, and nothing it
// refuses clears an alert.
func TestSignedInWriteRefusals(t *testing.T) {
	f := codexRouting(t)
	reader := f.cfg.Clients[0]
	reader.Name, reader.TokenSHA256 = "reader", digest("read-submit")
	reader.May = []contract.ConfigClientsElemMayElem{"read", "submit", "answer_gates"}
	f.cfg.Clients = append(f.cfg.Clients, reader)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	j := admitted(t, f, e, submit(t, w, "signed-in-refusals"))
	now = instant(minute)
	endAt(t, f, e, j, minute, auth, nil)
	cleared := func() int { return scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='alert.cleared'") }

	send := func(account, authorization string, body object) (int, string) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, signedInPath(account), strings.NewReader(encoded(t, body)))
		r.Header.Set("Content-Type", "application/json")
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, r)
		var reply struct{ Code string }
		_ = json.Unmarshal(rec.Body.Bytes(), &reply) // a route that is missing answers no JSON; its status tells
		return rec.Code, reply.Code
	}
	for name, c := range map[string]struct {
		account, authorization string
		body                   object
		status                 int
		code                   string
	}{
		"no token":          {"codex-a", "", signedInBody("r-1"), http.StatusUnauthorized, "unauthenticated"},
		"no control":        {"codex-a", "Bearer read-submit", signedInBody("r-2"), http.StatusForbidden, "forbidden"},
		"unknown account":   {"nobody", "Bearer " + token, signedInBody("r-3"), http.StatusNotFound, "not_found"},
		"not signed out":    {"codex-b", "Bearer " + token, signedInBody("r-4"), http.StatusConflict, "invalid_transition"},
		"no key":            {"codex-a", "Bearer " + token, object{"schema": "faro.account-signed-in.v1"}, http.StatusUnprocessableEntity, "schema_invalid"},
		"free text":         {"codex-a", "Bearer " + token, object{"schema": "faro.account-signed-in.v1", "idempotency_key": "r-5", "reason": "owner@example.com"}, http.StatusUnprocessableEntity, "schema_invalid"},
		"another schema id": {"codex-a", "Bearer " + token, object{"schema": "faro.switch-set.v1", "idempotency_key": "r-6"}, http.StatusUnprocessableEntity, "schema_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			status, code := send(c.account, c.authorization, c.body)
			if status != c.status || code != c.code {
				t.Errorf("got %d %s, want %d %s", status, code, c.status, c.code)
			}
		})
	}
	want(t, cleared(), 0)
	want(t, openSignedOut(t, f), "codex-a")

	first := post(t, w, signedInPath("codex-a"), signedInBody("signed-in-once"), http.StatusOK)
	again := post(t, w, signedInPath("codex-a"), signedInBody("signed-in-once"), http.StatusOK)
	want(t, again["replayed"], any(true))
	want(t, again["event_id"], first["event_id"])
	want(t, post(t, w, signedInPath("codex-b"), signedInBody("signed-in-once"), http.StatusConflict)["code"], any("idempotency_conflict"))
	want(t, post(t, w, signedInPath("codex-a"), signedInBody("signed-in-twice"), http.StatusConflict)["code"], any("invalid_transition"))
	want(t, openSignedOut(t, f), "")
}
