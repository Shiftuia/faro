package step6_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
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
	r.Header.Set("X-Faro-Unix-Peer", "maintainer")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("POST %s: got %d %s, want %d %s", path, w.Code, w.Body, status, code)
	}
	schema := "accepted"
	if status >= 400 {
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

func actorKey(a contract.Actor) string { return string(a.Kind) + ":" + a.ID }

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
	other.Actor = contract.Actor{Kind: "human", ID: "second-operator"}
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
	}{{a, actorKey(f.cfg.Clients[0].Actor)}, {b, actorKey(other.Actor)}} {
		want(t, scalar[string](t, f.peer, "SELECT source_kind||':'||source_id FROM tasks WHERE id=?", v.reply["task_id"]), v.actor)
		want(t, scalar[string](t, f.peer, "SELECT actor_kind||':'||actor_id FROM events WHERE task_id=? AND kind='task.submitted'", v.reply["task_id"]), v.actor)
	}
}

// INV-11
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
	keyRead := observeEventKey(t, f)
	c := requestJSON(t, h, "/v1/tasks", token, wire, 200, "")
	want(t, keyRead.Load(), true)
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
		want(t, scalar[string](t, f.peer, "SELECT kind||':'||actor_kind||':'||actor_id FROM events WHERE id=? AND seq=? AND idempotency_key=?", first["event_id"], first["seq"], op.key), op.kind+":"+actorKey(f.cfg.Clients[0].Actor))
		n := total(t, f, "events")
		keyRead.Store(false)
		again := request(t, h, op.path, token, op.body, 200, "")
		want(t, keyRead.Load(), true)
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

// INV-11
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

// INV-11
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
	write(t, f.db, "UPDATE gates SET allowed_actors_json=? WHERE id=?", encoded(t, []string{"other-reviewer"}), id(330))
	h := f.handler(f.engine(minute, nil))
	denied := answer("denied-gate")
	request(t, h, path, token, denied, 403, "not_allowed_actor")
	write(t, f.db, "UPDATE gates SET allowed_actors_json=? WHERE id=?", encoded(t, []string{f.cfg.Clients[0].Actor.ID}), id(330))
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

func TestEndpointPermissionMatrix(t *testing.T) {
	f := setup(t)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.failureGate(t, 30)
	perms := []contract.ConfigClientsElemMayElem{"submit", "answer_gates", "control"}
	for _, perm := range perms {
		c := f.cfg.Clients[0]
		c.Name = contract.Key(strings.ReplaceAll(string(perm), "_", "-"))
		c.TokenSHA256 = digest(string(perm))
		c.May = []contract.ConfigClientsElemMayElem{perm}
		f.cfg.Clients = append(f.cfg.Clients, c)
	}
	h := f.handler(f.engine(epoch, nil))
	for _, ep := range []struct {
		path   string
		may    contract.ConfigClientsElemMayElem
		body   object
		status int
	}{
		{"/v1/tasks", "submit", intake(t, "only-submit"), 201},
		{"/v1/tasks/" + id(10) + "/cancel", "control", cancelBody("only-control"), 200},
		{"/v1/gates/" + id(330) + "/answer", "answer_gates", answer("only-answer"), 200},
		{"/v1/switches", "control", switchBody("control-switch", "pause", 1), 200},
	} {
		n := total(t, f, "events")
		for _, perm := range perms {
			if perm != ep.may {
				request(t, h, ep.path, string(perm), ep.body, 403, "forbidden")
			}
		}
		want(t, total(t, f, "events"), n)
		request(t, h, ep.path, string(ep.may), ep.body, ep.status, "")
	}
}

func TestGateAndSwitchReplayIdentity(t *testing.T) {
	f := setup(t)
	f.failureGate(t, 30)
	h := f.handler(f.engine(epoch, nil))
	path := "/v1/gates/" + id(330) + "/answer"
	g := answer("budget")
	g["option"], g["extend_budget_s"] = "extend_budget", 600
	missing := maps.Clone(g)
	delete(missing, "extend_budget_s")
	missing["idempotency_key"] = "missing-budget"
	request(t, h, path, token, missing, 422, "schema_invalid")
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM events i JOIN events r ON r.causation_id=i.id
		WHERE i.idempotency_key='missing-budget' AND i.kind='gate.answered' AND r.kind='event.rejected'
		AND json_extract(r.payload_json,'$.reason_code')='schema_invalid'`), 1)
	request(t, h, path, token, g, 200, "")
	nRejected := total(t, f, "events")
	request(t, h, path, token, missing, 422, "schema_invalid")
	want(t, total(t, f, "events"), nRejected)
	request(t, h, path, token, answer("closed"), 409, "gate_closed")
	n := total(t, f, "events")
	request(t, h, path, token, answer("closed"), 409, "gate_closed")
	request(t, h, "/v1/gates/"+id(331)+"/answer", token, g, 409, "idempotency_conflict")
	mutated := maps.Clone(g)
	mutated["extend_budget_s"] = 601
	request(t, h, path, token, mutated, 409, "idempotency_conflict")
	mutated = maps.Clone(g)
	mutated["option"] = "retry"
	request(t, h, path, token, mutated, 409, "idempotency_conflict")
	// A wire-invalid repeat still fails validation before reading the key.
	mutated["extend_budget_s"] = 59
	request(t, h, path, token, mutated, 422, "schema_invalid")
	want(t, total(t, f, "events"), n)

	sw := switchBody("fields", "agent_slots", 1)
	request(t, h, "/v1/switches", token, sw, 200, "")
	n = total(t, f, "events")
	for _, field := range []struct {
		k string
		v any
	}{
		{"kind", "pause"}, {"value", 0}, {"value", nil}, {"expires_at", minute},
	} {
		m := maps.Clone(sw)
		m[field.k] = field.v
		request(t, h, "/v1/switches", token, m, 409, "idempotency_conflict")
	}
	want(t, total(t, f, "events"), n)
}

func TestDeclarationIntakeRules(t *testing.T) {
	raw := shipped.WorkType(t, "research")
	var d contract.WorkType
	must(t, json.Unmarshal(raw, &d))
	d.Name = "restricted"
	d.Intake.AcceptanceMin = 2
	d.Intake.OptionsAllowed = []contract.OptionAllowed{}
	d.Intake.Aliases = []contract.WorkTypeIntakeAliasesElem{}
	d.Stages[0].TaskMayAdd = []contract.OptionAllowed{}
	d.Workspace.Many = nil
	cfg := example[contract.Config](t, "config.example")
	role := cfg.Roles["research"]
	cfg.Roles["research-only"] = role
	role.WorkTypes = []contract.Key{"research", "restricted"}
	cfg.Roles["research"] = role
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": raw, "restricted.json": []byte(encoded(t, d))})
	h := f.handler(f.engine(epoch, nil))
	s := intake(t, "correctable")
	s["work_type"] = "restricted"
	s["acceptance"] = []object{{"n": 1, "text": "Identify the source"}, {"n": 2, "text": "Compare the findings"}}
	n := total(t, f, "events")
	for _, tc := range []struct {
		k    string
		v    any
		code string
	}{
		{"role", "research-only", "role_incompatible"},
		{"repos", []object{{"repo_id": "hostres", "kind": "primary"}, {"repo_id": "second-brain", "kind": "extra"}}, "repo_count"},
		{"options", object{"web": true}, "option_not_allowed"},
		{"acceptance", []object{{"n": 1, "text": "One criterion is too few"}}, ""},
		{"acceptance", []object{{"n": 1, "text": "First"}, {"n": 3, "text": "Missing AC-2"}}, ""},
		{"repos", []object{{"repo_id": "hostres", "kind": "extra"}}, ""},
	} {
		bad := maps.Clone(s)
		bad[tc.k] = tc.v
		request(t, h, "/v1/tasks", token, bad, 422, tc.code)
		want(t, total(t, f, "events"), n)
		want(t, total(t, f, "tasks"), 0)
	}
	request(t, h, "/v1/tasks", token, s, 201, "")
}

func TestWebAliasHashesCallerRequest(t *testing.T) {
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	var d contract.WorkType
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &d))
	d.Intake.OptionsAllowed = []contract.OptionAllowed{"web"}
	d.Intake.Aliases = append(d.Intake.Aliases,
		contract.WorkTypeIntakeAliasesElem{Name: "research.web", Repos: "zero", ImpliesOptions: []contract.OptionAllowed{"web"}})
	d.Stages[0].TaskMayAdd = []contract.OptionAllowed{"web"}
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": []byte(encoded(t, d))})
	e := f.engine(epoch, nil)
	h := f.handler(e)
	s := intake(t, "implicit-web")
	s["work_type"], s["repos"] = "research.web", []object{}
	r := request(t, h, "/v1/tasks", token, s, 201, "")
	want(t, r["submit_sha256"], any(string(digest(encoded(t, s)))))
	want(t, r["work_type"].(object)["name"], any("research"))
	replay := request(t, h, "/v1/tasks", token, s, 200, "")
	want(t, replay["task_id"], r["task_id"])
	s["options"] = object{"web": true}
	request(t, h, "/v1/tasks", token, s, 409, "idempotency_conflict")
	must(t, e.Schedule(t.Context()))
	want(t, scalar[int](t, f.peer, `SELECT count(*) FROM outbox o, json_each(o.payload_json,'$.job.spec.agent.permissions') p
		WHERE o.task_id=? AND o.kind='start_job' AND json_extract(o.payload_json,'$.job.workspace_kind')='dir' AND p.value='web'`, r["task_id"]), 1)
}
