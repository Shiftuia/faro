package step6_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
)

func readJSON(t *testing.T, h http.Handler, path, schema string) object {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: got %d %s, want 200", path, w.Code, w.Body)
	}
	if schema != "" {
		_, err := decode.Decode("faro/api-read.v1#/$defs/"+schema, w.Body.Bytes())
		must(t, err)
	}
	var out object
	must(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func ownerActionSpec(key, title, brief string) object {
	return object{
		"schema":          "faro.task-spec.v1",
		"idempotency_key": key,
		"title":           title,
		"brief_md":        brief,
		"work_type":       "owner.action",
		"acceptance":      []any{},
		"repos":           []any{},
		"priority_class":  "p2",
		"tier":            "S",
	}
}

func ownerActionFixture(t *testing.T, cfg contract.Config) *fixture {
	t.Helper()
	f := setupWithDeclarations(t, cfg, map[string][]byte{
		"research.json":     shipped.WorkType(t, "research"),
		"owner.action.json": shipped.WorkType(t, "owner.action"),
	})
	write(t, f.db, "INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES ('done', 'declaration', 1) ON CONFLICT DO NOTHING")
	return f
}

func assertOwnerActionCounts(t *testing.T, reads http.Handler, open, openAll, tot int) object {
	t.Helper()
	doc := readJSON(t, reads, "/v1/work-types", "work_type_list")
	for _, raw := range doc["items"].([]any) {
		it := raw.(object)
		if it["name"] == "owner.action" {
			tasks := it["tasks"].(object)
			want(t, tasks["open"], any(float64(open)))
			want(t, tasks["open_all_revisions"], any(float64(openAll)))
			want(t, tasks["total"], any(float64(tot)))
			return it
		}
	}
	t.Fatal("owner.action not listed in /v1/work-types")
	return nil
}

// AC-1, AC-2: submitting owner.action under pause 1 opens an action gate at once (reply state blocked),
// sends one Discord post, creates no stage_runs and proposes no claim, keeps notes across discuss and
// restart with no extra notification, counts open actions on GET /v1/work-types and lists them on
// GET /v1/tasks?work_type=owner.action, and closes cleanly on done.
func TestOwnerActionEndToEndOverV1(t *testing.T) {
	cfg := withAgentSink(withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"}))
	cfg.Notify.PerKindMinIntervalS = 0
	f := ownerActionFixture(t, cfg)
	s := f.sinks(t)
	writes := f.handler(s.e)
	reads := api.NewReadHandlerWith(f.peer, f.cfg, api.ReadDeps{Now: s.clock, Roles: suiteRoles()})

	request(t, writes, "/v1/switches", token, switchBody("sw-pause-1", "pause", 1), http.StatusOK, "")
	pausedSpec := ownerActionSpec("oa-paused", "Enable GCP API", "Click Enable.")
	pausedSpec["reject_if_paused"] = true
	request(t, writes, "/v1/tasks", token, pausedSpec, http.StatusConflict, "paused")

	const brief = "Enable the Google Sheets API in GCP project prod."
	reply := request(t, writes, "/v1/tasks", token, ownerActionSpec("oa-1", "Enable Sheets API", brief), http.StatusCreated, "")
	want(t, reply["state"], any("blocked"))
	taskID := reply["task_id"].(string)

	s.pass(t, 0)
	chatMsgs := s.chat.messages()
	want(t, len(chatMsgs), 1)
	want(t, chatMsgs[0].Kind, contract.NotificationTemplateGateOpened)
	want(t, len(s.hook.messages()), 1)
	if !strings.Contains(chatMsgs[0].Title, "Enable Sheets API") ||
		!strings.Contains(chatMsgs[0].Body, brief) ||
		!strings.Contains(chatMsgs[0].Body, "discuss --reason <note>") {
		t.Fatalf("unexpected chat message: title=%q body=%q", chatMsgs[0].Title, chatMsgs[0].Body)
	}

	must(t, s.e.Schedule(t.Context()))
	want(t, total(t, f, "stage_runs"), 0)

	listItems := readJSON(t, reads, "/v1/tasks?work_type=owner.action&state=blocked", "task_list")["items"].([]any)
	want(t, len(listItems), 1)
	openGate := listItems[0].(object)["open_gate"].(object)
	want(t, openGate["kind"], any("action"))
	want(t, openGate["stage"], any("act"))
	gateID := openGate["id"].(string)

	oa := assertOwnerActionCounts(t, reads, 1, 1, 1)
	stages := oa["stages"].([]any)
	want(t, len(stages), 1)
	want(t, stages[0].(object)["kind"], any("human"))
	want(t, stages[0].(object)["capacity"], any(nil))

	request(t, writes, "/v1/gates/"+gateID+"/answer", token, object{
		"schema": "faro.gate-answer.v1", "option": "discuss", "idempotency_key": "ans-bad",
	}, http.StatusUnprocessableEntity, "schema_invalid")
	request(t, writes, "/v1/gates/"+gateID+"/answer", token, object{
		"schema": "faro.gate-answer.v1", "option": "discuss", "reason": "Waiting on billing owner", "idempotency_key": "ans-note-1",
	}, http.StatusOK, "")
	s.pass(t, time.Second)
	want(t, len(s.chat.messages()), 1)

	// Restart: note persists in task detail and open count stays 1; done closes cleanly with no end notification.
	restarted := f.sinks(t)
	restartedWrites := f.handler(restarted.e)
	restartedReads := api.NewReadHandlerWith(f.peer, f.cfg, api.ReadDeps{Now: restarted.clock, Roles: suiteRoles()})
	detail := readJSON(t, restartedReads, "/v1/tasks/"+taskID, "task_detail")
	notes := detail["gates"].([]any)[0].(object)["notes"].([]any)
	want(t, len(notes), 1)
	want(t, notes[0].(object)["reason"], any("Waiting on billing owner"))
	want(t, len(detail["stage_runs"].([]any)), 0)

	request(t, restartedWrites, "/v1/gates/"+gateID+"/answer", token, object{
		"schema": "faro.gate-answer.v1", "option": "done", "idempotency_key": "ans-done",
	}, http.StatusOK, "")
	restarted.pass(t, 2*time.Second)
	want(t, len(restarted.chat.messages()), 0)
	want(t, len(restarted.hook.messages()), 0)
	want(t, total(t, f, "stage_runs"), 0)

	closed := readJSON(t, restartedReads, "/v1/tasks/"+taskID, "task_detail")
	want(t, closed["task"].(object)["state"], any("done"))
	want(t, closed["task"].(object)["outcome"].(object)["code"], any("done"))
	assertOwnerActionCounts(t, restartedReads, 0, 0, 1)
}

// AC-2: open_all_revisions on GET /v1/work-types sums open owner.action tasks across declaration version bumps.
func TestOwnerActionOpenCountSurvivesVersionBump(t *testing.T) {
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	f := ownerActionFixture(t, cfg)
	e := f.engine(minute, nil)
	writes := f.handler(e)
	reads := api.NewReadHandlerWith(f.peer, f.cfg, api.ReadDeps{Now: func() time.Time { return instant(minute) }, Roles: suiteRoles()})

	request(t, writes, "/v1/tasks", token, ownerActionSpec("oa-v1", "Task on v1", "Do v1."), http.StatusCreated, "")

	var v2 object
	must(t, json.Unmarshal(shipped.WorkType(t, "owner.action"), &v2))
	v2["version"] = 2
	v2["summary"] = "Owner action v2."
	files := map[string][]byte{
		"research.json":     shipped.WorkType(t, "research"),
		"owner.action.json": []byte(encoded(t, v2)),
	}
	_, err := e.Reload(t.Context(), f.cfg, pricing.Catalog{}, mcp.Registry{}, commitSHA(), bodies(t, files))
	must(t, err)

	request(t, writes, "/v1/tasks", token, ownerActionSpec("oa-v2", "Task on v2", "Do v2."), http.StatusCreated, "")
	assertOwnerActionCounts(t, reads, 1, 2, 1)
}

// Releasing a backlog task whose old pin holds an unbuildable declaration re-pins to the current declaration
// and opens its action gate cleanly.
func TestReleaseFromUnbuildableOldPinRepinsToCurrentDeclaration(t *testing.T) {
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	f := ownerActionFixture(t, cfg)
	e := f.engine(minute, nil)
	writes := f.handler(e)

	spec := ownerActionSpec("oa-held", "Held action", "Verify billing alert.")
	spec["release"] = false
	reply := request(t, writes, "/v1/tasks", token, spec, http.StatusCreated, "")
	want(t, reply["state"], any("backlog"))
	taskID := reply["task_id"].(string)

	oldSHA := strings.Repeat("d", 64)
	write(t, f.db, "INSERT INTO work_types (sha256, name, version, declaration_json, applied_event_id) VALUES (?, 'owner.action', 999, '{\"broken\":true}', ?)", oldSHA, id(1))
	write(t, f.db, "UPDATE tasks SET work_type_sha256 = ? WHERE id = ?", oldSHA, taskID)

	request(t, writes, "/v1/tasks/"+taskID+"/release", token, object{
		"schema": "faro.task-release.v1", "idempotency_key": "rel-1",
	}, http.StatusOK, "")

	reads := api.NewReadHandlerWith(f.peer, f.cfg, api.ReadDeps{Now: func() time.Time { return instant(minute) }, Roles: suiteRoles()})
	detail := readJSON(t, reads, "/v1/tasks/"+taskID, "task_detail")
	want(t, detail["task"].(object)["state"], any("blocked"))
	want(t, len(detail["gates"].([]any)), 1)
	want(t, detail["gates"].([]any)[0].(object)["kind"], any("action"))
	want(t, len(detail["stage_runs"].([]any)), 0)
}
