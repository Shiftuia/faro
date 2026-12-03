package step12_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
)

// The operator's maintenance trigger over the write and read handlers, with no
// dispatcher running: what it queues, when it returns the open command instead,
// and who may ask.

const (
	schemaMaintenance = "faro/api-read.v1#/$defs/maintenance_command"
	hqToken           = "local-step12-hq"
)

// postMaintenance sends one trigger and returns the status and the decoded body;
// it never fails the test, so concurrent callers may use it.
func postMaintenance(h http.Handler, authorization, kind string) (int, []byte) {
	body := `{"schema":"faro.api.v1.maintenance_request","kind":"` + kind + `"}`
	r := httptest.NewRequest(http.MethodPost, "/v1/maintenance", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

// requestMaintenance expects status and a maintenance command document.
func requestMaintenance(t *testing.T, h http.Handler, kind string, status int) object {
	t.Helper()
	code, body := postMaintenance(h, "Bearer "+token, kind)
	if code != status {
		t.Fatalf("POST /v1/maintenance %s: got %d %s, want %d", kind, code, body, status)
	}
	if _, err := decode.Decode(schemaMaintenance, body); err != nil {
		t.Fatalf("POST /v1/maintenance %s: %v\n%s", kind, err, body)
	}
	return numbers(t, body).(object)
}

// operatorCommands lists every run_maintenance row as "id kind trigger state cause".
func operatorCommands(t *testing.T, f *fixture) string {
	t.Helper()
	return strings.Join(rowsOf(t, f.peer, `SELECT id||' '||json_extract(payload_json,'$.kind')||' '||
		json_extract(payload_json,'$.trigger')||' '||state||' '||caused_by_event FROM outbox
		WHERE kind='run_maintenance' ORDER BY seq`), "\n")
}

// finishMaintenance claims the command's first attempt and records its success,
// as the daemon's maintenance loop does.
func finishMaintenance(t *testing.T, e *engine.Engine, id string, result object) {
	t.Helper()
	claimed, err := e.ClaimCommandAttempt(t.Context(), id, 0, minute)
	must(t, err)
	want(t, claimed, int64(1))
	var payload contract.EventRecordPayload
	must(t, json.Unmarshal([]byte(encoded(t, object{"command_id": id, "kind": "run_maintenance", "ok": true,
		"result": result, "error": nil})), &payload))
	cause, kind, attempt := contract.UUID(id), contract.EventRecordCausationKindCommand, 1
	must(t, e.Submit(t.Context(), contract.EventRecord{Schema: "faro.event.v1", Kind: contract.EventKindCommandFinished,
		Ts: minute, Actor: contract.Actor{Kind: contract.ActorKindSystem, ID: "engine"}, CausationID: &cause,
		CausationKind: &kind, CausationAttempt: &attempt, Payload: payload}))
}

// TestTriggerReusesTheOpenCommand: a maintenance trigger queues one
// run_maintenance with trigger operator, caused by the config.applied in force;
// while it is open, pending or dispatched, a trigger of that kind returns it,
// even two at once; once its command.finished closes it, the next trigger queues
// a new one. A command an older binary scheduled is never returned.
func TestTriggerReusesTheOpenCommand(t *testing.T) {
	f := setup(t)
	f.maint(t, 80, "pending", 0) // gc, trigger schedule
	e := f.engine(at(minute))
	w, r := f.writes(e), f.reads(at(minute))

	first := requestMaintenance(t, w, "gc", http.StatusCreated)
	gc := first["command_id"].(string)
	want(t, encoded(t, first), encoded(t, object{"schema": "faro.api.v1.maintenance_command", "command_id": gc,
		"kind": "gc", "state": "pending", "created_at": minute, "finished": nil}))
	want(t, encoded(t, requestMaintenance(t, w, "gc", http.StatusOK)), encoded(t, first))
	want(t, encoded(t, read(t, r, "/v1/maintenance/"+gc, schemaMaintenance)), encoded(t, first))

	var wg sync.WaitGroup
	codes, bodies := make([]int, 2), make([][]byte, 2)
	for i := range codes {
		wg.Go(func() { codes[i], bodies[i] = postMaintenance(w, "Bearer "+token, "backup") })
	}
	wg.Wait()
	if codes[0]+codes[1] != http.StatusCreated+http.StatusOK {
		t.Fatalf("two backup triggers at once answered %v, want one 201 and one 200\n%s\n%s", codes, bodies[0], bodies[1])
	}
	backup := numbers(t, bodies[0]).(object)["command_id"].(string)
	want(t, numbers(t, bodies[1]).(object)["command_id"].(string), backup)
	want(t, operatorCommands(t, f), strings.Join([]string{
		id(80) + " gc schedule pending " + id(1),
		gc + " gc operator pending " + id(1),
		backup + " backup operator pending " + id(1),
	}, "\n"))

	claimed, err := e.ClaimCommandAttempt(t.Context(), backup, 0, minute)
	must(t, err)
	want(t, claimed, int64(1))
	want(t, requestMaintenance(t, w, "backup", http.StatusOK)["state"], any("dispatched"))

	gcResult := object{"kind": "gc", "backup": nil, "gc": object{"cli_logs_removed": 1, "run_dirs_trimmed": 0,
		"workspaces_removed": 2, "temp_dirs_removed": 3, "bytes_freed": 4096}}
	finishMaintenance(t, e, gc, gcResult)
	done := read(t, r, "/v1/maintenance/"+gc, schemaMaintenance)
	want(t, done["state"], any("done"))
	want(t, encoded(t, done["finished"]), encoded(t, object{"command_id": gc, "kind": "run_maintenance", "ok": true,
		"result": gcResult, "error": nil}))
	next := requestMaintenance(t, w, "gc", http.StatusCreated)["command_id"].(string)
	if next == gc || next == id(80) {
		t.Fatalf("a gc trigger after the last one finished returned %s, want a new command", next)
	}
	want(t, strings.Count(operatorCommands(t, f), " gc operator "), 2)
}

// TestTriggerNeedsControl: only a caller with control may trigger maintenance;
// a read-only client such as HQ's is forbidden and nothing is queued. Reading a
// command needs read, and any id that is not a run_maintenance command is
// not_found.
func TestTriggerNeedsControl(t *testing.T) {
	f := setup(t)
	f.cfg.Clients = append(f.cfg.Clients, contract.ConfigClientsElem{Name: "hq", TokenSHA256: digest(hqToken),
		Actor: contract.Actor{Kind: contract.ActorKindExternal, ID: "hq"},
		May:   []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemRead}})
	w, r := f.writes(f.engine(at(minute))), f.reads(at(minute))

	for _, c := range []struct {
		name, authorization, kind string
		status                    int
		code                      string
	}{
		{"read-only client", "Bearer " + hqToken, "backup", http.StatusForbidden, "forbidden"},
		{"no credential", "", "backup", http.StatusUnauthorized, "unauthenticated"},
		{"unknown credential", "Bearer local-step12-unknown", "gc", http.StatusUnauthorized, "unauthenticated"},
		{"unknown kind", "Bearer " + token, "vacuum", http.StatusUnprocessableEntity, "schema_invalid"},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, body := postMaintenance(w, c.authorization, c.kind)
			if code != c.status {
				t.Fatalf("got %d %s, want %d", code, body, c.status)
			}
			if _, err := decode.Decode(schemaErrorBody, body); err != nil {
				t.Fatalf("error body does not decode: %v\n%s", err, body)
			}
			want(t, numbers(t, body).(object)["code"], any(c.code))
		})
	}
	want(t, total(t, f, "outbox"), 0)

	gc := requestMaintenance(t, w, "gc", http.StatusCreated)["command_id"].(string)
	readOK(t, get(t, r, "/v1/maintenance/"+gc, hqToken), "/v1/maintenance/"+gc, schemaMaintenance)
	refuse(t, r, "/v1/maintenance/"+gc, "", http.StatusUnauthorized, "unauthenticated")
	write(t, f.db, `INSERT INTO outbox(id,kind,state,attempts,caused_by_event,payload_json,created_at)
 VALUES(?,'send_notification','pending',0,?,'{"notification_id":"`+id(91)+`","target":"faro-gates","template":"gate_opened","about_event_id":"`+id(1)+`"}',?)`,
		id(90), id(1), epoch)
	for _, other := range []string{id(90), id(99), "not-a-uuid"} {
		refuse(t, r, "/v1/maintenance/"+other, "Bearer "+token, http.StatusNotFound, "not_found")
	}
}
