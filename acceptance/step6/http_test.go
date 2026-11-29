package step6_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
)

type object = map[string]any

func (f *fixture) engine(now string, afterRead func()) *engine.Engine {
	return engine.New(f.db, f.cfg, commitSHA(), func() time.Time { return instant(now) }, afterRead)
}

func (f *fixture) handler(e *engine.Engine) http.Handler { return api.NewWriteHandler(e, f.cfg) }
func intake(t *testing.T, key string) object {
	s := example[object](t, "task-spec.research")
	s["idempotency_key"] = key
	return s
}

func switchBody(key, kind string, v int) object {
	return object{"schema": "faro.switch-set.v1", "idempotency_key": key, "kind": kind, "value": v, "reason": "maintenance", "expires_at": nil}
}

func cancelBody(key string) object {
	return object{"schema": "faro.task-cancel.v1", "reason": "operator request", "idempotency_key": key}
}

func answer(key string) object {
	return object{"schema": "faro.gate-answer.v1", "option": "cancel", "idempotency_key": key}
}

func request(t *testing.T, h http.Handler, path, cred string, body object, status int, code string) object {
	t.Helper()
	return requestJSON(t, h, path, cred, encoded(t, body), status, code)
}

func requestJSON(t *testing.T, h http.Handler, path, cred, body string, status int, code string) object {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if cred != "" {
		r.Header.Set("Authorization", "Bearer "+cred)
	}
	r.Header.Set("X-Faro-Unix-Peer", "dima")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("POST %s: got %d %s, want %d %s", path, w.Code, w.Body, status, code)
	}
	schema := "accepted"
	if code != "" {
		schema = "error"
	} else if path == "/v1/tasks" {
		schema = "intake_response"
	}
	_, e := decode.Decode("faro/api-write.v1#/$defs/"+schema, w.Body.Bytes())
	must(t, e)
	var reply object
	must(t, json.Unmarshal(w.Body.Bytes(), &reply))
	if code != "" {
		want(t, reply["code"], any(code))
	}
	return reply
}

func total(t *testing.T, f *fixture, table string) int {
	t.Helper()
	return scalar[int](t, f.peer, "SELECT count(*) FROM "+table)
}

func TestBearerWritePermissions(t *testing.T) {
	f := setup(t)
	reader := f.cfg.Clients[0]
	reader.Name = "reader"
	reader.TokenSHA256 = digest("readonly")
	reader.May = []contract.ConfigClientsElemMayElem{"read"}
	other := f.cfg.Clients[0]
	other.Name = "other"
	other.Actor = contract.Actor{Kind: "dima", ID: "second-operator"}
	other.TokenSHA256 = digest("second")
	f.cfg.Clients = append(f.cfg.Clients, reader, other)
	h := f.handler(f.engine(epoch, nil))
	start := total(t, f, "events")
	for _, ep := range []struct {
		path string
		body object
	}{
		{"/v1/tasks", intake(t, "auth-key")}, {"/v1/tasks/" + id(10) + "/cancel", cancelBody("auth-key")},
		{"/v1/gates/" + id(20) + "/answer", answer("auth-key")}, {"/v1/switches", switchBody("auth-key", "pause", 1)},
	} {
		for _, cred := range []string{"", "unknown"} {
			request(t, h, ep.path, cred, ep.body, 401, "unauthenticated")
		}
		request(t, h, ep.path, "readonly", ep.body, 403, "forbidden")
	}
	s := intake(t, "auth-key")
	s["actor"] = object{"kind": "system", "id": "engine"}
	request(t, h, "/v1/tasks", token, s, 422, "schema_invalid")
	delete(s, "actor")
	want(t, total(t, f, "events"), start)
	a := request(t, h, "/v1/tasks", token, s, 201, "")
	b := request(t, h, "/v1/tasks", "second", s, 201, "")
	if a["task_id"] == b["task_id"] {
		t.Fatal("different actors shared a task")
	}
	for _, v := range []struct {
		reply object
		actor string
	}{{a, "randy:randy"}, {b, "dima:second-operator"}} {
		want(t, scalar[string](t, f.peer, "SELECT source_kind||':'||source_id FROM tasks WHERE id=?", v.reply["task_id"]), v.actor)
		want(t, scalar[string](t, f.peer, "SELECT actor_kind||':'||actor_id FROM events WHERE task_id=? AND kind='task.submitted'", v.reply["task_id"]), v.actor)
	}
}

func TestUnifiedWriteReplay(t *testing.T) {
	f := setup(t)
	f.failureGate(t, 30)
	h := f.handler(f.engine(epoch, nil))
	s := intake(t, "create-key")
	a := request(t, h, "/v1/tasks", token, s, 201, "")
	want(t, a["created"], any(true))
	taskID := a["task_id"].(string)
	cancel := "/v1/tasks/" + taskID + "/cancel"
	gate := "/v1/gates/" + id(330) + "/answer"
	// This document contains ordered ASCII keys, strings and small integers.
	// The compact sorted map encoding gives its canonical hash. Moving title
	// to the front and adding whitespace preserves the caller's identity.
	want(t, a["submit_sha256"], any(string(digest(encoded(t, s)))))
	reordered := maps.Clone(s)
	delete(reordered, "title")
	wire := "{ \"title\": " + encoded(t, s["title"]) + ", " + strings.TrimPrefix(encoded(t, reordered), "{")
	c := requestJSON(t, h, "/v1/tasks", token, wire, 200, "")
	want(t, c["created"], any(false))
	for _, field := range []string{"seq", "task_id", "submit_sha256"} {
		want(t, c[field], a[field])
	}
	for _, op := range []struct {
		path, key, kind string
		body            object
	}{
		{cancel, "cancel-key", "task.cancelled", cancelBody("cancel-key")}, {gate, "gate-key", "gate.answered", answer("gate-key")},
		{"/v1/switches", "switch-key", "switch.set", switchBody("switch-key", "pause", 1)},
	} {
		first := request(t, h, op.path, token, op.body, 200, "")
		want(t, first["replayed"], any(false))
		want(t, scalar[string](t, f.peer, "SELECT kind||':'||actor_kind||':'||actor_id FROM events WHERE id=? AND seq=? AND idempotency_key=?", first["event_id"], first["seq"], op.key), op.kind+":randy:randy")
		n := total(t, f, "events")
		again := request(t, h, op.path, token, op.body, 200, "")
		want(t, again["replayed"], any(true))
		want(t, again["event_id"], first["event_id"])
		want(t, again["seq"], first["seq"])
		mutated := maps.Clone(op.body)
		mutated["reason"] = "different caller reason"
		request(t, h, op.path, token, mutated, 409, "idempotency_conflict")
		request(t, h, "/v1/tasks", token, intake(t, op.key), 409, "idempotency_conflict")
		crossed := maps.Clone(op.body)
		crossed["idempotency_key"] = "create-key"
		request(t, h, op.path, token, crossed, 409, "idempotency_conflict")
		want(t, total(t, f, "events"), n)
	}
	n := total(t, f, "events")
	request(t, h, "/v1/tasks/"+id(99)+"/cancel", token, cancelBody("cancel-key"), 409, "idempotency_conflict")
	bad := maps.Clone(s)
	bad["title"] = nil
	request(t, h, "/v1/tasks", token, bad, 422, "schema_invalid")
	bad["title"] = "Changed after acceptance"
	request(t, h, "/v1/tasks", token, bad, 409, "idempotency_conflict")
	want(t, total(t, f, "events"), n)
}

func TestRejectedWriteReplay(t *testing.T) {
	f := setup(t)
	h := f.handler(f.engine(epoch, nil))
	for _, op := range []struct {
		path, code, key, kind string
		body                  object
	}{
		{"/v1/tasks/" + id(10) + "/cancel", "unknown_task", "c-missing", "task.cancelled", cancelBody("c-missing")},
		{"/v1/gates/" + id(320) + "/answer", "not_found", "g-missing", "gate.answered", answer("g-missing")},
	} {
		request(t, h, op.path, token, op.body, 404, op.code)
		want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events i JOIN events r ON r.causation_id=i.id AND r.causation_kind='event'
 WHERE i.kind=? AND i.idempotency_key=? AND r.kind='event.rejected' AND json_extract(r.payload_json,'$.reason_code')='unknown_entity'`, op.kind, op.key), 1)
	}
	// Make both targets valid. Re-evaluating either request now would succeed.
	f.task(t, f.db, 10, "queued", "execute", "p2", nil, f.decl.Ref)
	f.failureGate(t, 20)
	n := total(t, f, "events")
	h = f.handler(f.engine(epoch, nil))
	request(t, h, "/v1/tasks/"+id(10)+"/cancel", token, cancelBody("c-missing"), 404, "unknown_task")
	request(t, h, "/v1/gates/"+id(320)+"/answer", token, answer("g-missing"), 404, "not_found")
	want(t, total(t, f, "events"), n)
	want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", id(10)), "queued")
	want(t, scalar[string](t, f.peer, "SELECT state FROM gates WHERE id=?", id(320)), "open")
}

func TestFreshIntakeValidation(t *testing.T) {
	f := setup(t)
	h := f.handler(f.engine(epoch, nil))
	n := total(t, f, "events")
	s := intake(t, "fix-and-repeat")
	for _, v := range []struct {
		field string
		value any
		code  string
	}{
		{"work_type", "no-such-type", "unknown_work_type"}, {"role", "missing", "unknown_role"}, {"repos", []object{{"repo_id": "retired", "kind": "primary"}}, "unknown_repo"},
		{"work_type", "research.multi", "repo_count"}, {"title", nil, "schema_invalid"},
	} {
		bad := maps.Clone(s)
		bad[v.field] = v.value
		request(t, h, "/v1/tasks", token, bad, 422, v.code)
		want(t, total(t, f, "tasks"), 0)
		want(t, total(t, f, "events"), n)
	}
	s["work_type"] = "research.repo"
	a := request(t, h, "/v1/tasks", token, s, 201, "")
	want(t, a["work_type"].(map[string]any)["sha256"], any(string(f.decl.Ref.SHA256)))
}

func TestGateDomainErrorsKeepTheirKeys(t *testing.T) {
	f := setup(t)
	f.failureGate(t, 30)
	path := "/v1/gates/" + id(330) + "/answer"
	write(t, f.db, "UPDATE gates SET allow_randy=0 WHERE id=?", id(330))
	h := f.handler(f.engine(minute, nil))
	denied := answer("denied-gate")
	request(t, h, path, token, denied, 403, "not_allowed_actor")
	write(t, f.db, "UPDATE gates SET allow_randy=1 WHERE id=?", id(330))
	missing := answer("missing-option")
	missing["option"] = "no-such-option"
	request(t, h, path, token, missing, 422, "unknown_option")
	request(t, h, path, token, answer("accepted-gate"), 200, "")
	n := total(t, f, "events")
	h = f.handler(f.engine(minute, nil))
	request(t, h, path, token, denied, 403, "not_allowed_actor")
	request(t, h, path, token, missing, 422, "unknown_option")
	want(t, total(t, f, "events"), n)
	// The gate answer cancelled its task. A fresh cancel and its replay both
	// return the original transition error.
	path = "/v1/tasks/" + id(30) + "/cancel"
	c := cancelBody("too-late")
	request(t, h, path, token, c, 409, "invalid_transition")
	n = total(t, f, "events")
	request(t, h, path, token, c, 409, "invalid_transition")
	want(t, total(t, f, "events"), n)
}
