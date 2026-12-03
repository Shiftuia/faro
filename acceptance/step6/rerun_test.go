package step6_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

func detail(t *testing.T, h http.Handler, task contract.UUID) object {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tasks/"+string(task), nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET task %s returned %d: %s", task, w.Code, w.Body)
	}
	_, err := decode.Decode("faro/api-read.v1#/$defs/task_detail", w.Body.Bytes())
	must(t, err)
	var body object
	must(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body["task"].(object)
}

// A rerun is a new intake naming the earlier task; an unknown one is refused,
// and the escalation links are no longer part of a task spec.
func TestRerunLinksItsEarlierTask(t *testing.T) {
	f := setup(t)
	e := f.engine(epoch, nil)
	h := f.handler(e)
	first := request(t, h, "/v1/tasks", token, intake(t, "rerun-original"), 201, "")
	original := contract.UUID(first["task_id"].(string))

	spec := intake(t, "rerun-again")
	spec["rerun_of_task_id"] = original
	rerun := request(t, h, "/v1/tasks", token, spec, 201, "")
	rerunID := contract.UUID(rerun["task_id"].(string))
	if rerunID == original {
		t.Fatalf("rerun reused task %s", rerunID)
	}
	reads := api.NewReadHandler(f.peer, f.cfg)
	task := detail(t, reads, rerunID)
	want(t, task["rerun_of_task_id"], any(string(original)))
	if _, present := task["parent_task_id"]; present {
		t.Errorf("task detail still carries parent_task_id: %v", task)
	}
	want(t, request(t, h, "/v1/tasks", token, spec, 200, "")["task_id"], rerun["task_id"])

	tasks, events := total(t, f, "tasks"), total(t, f, "events")
	unknown := intake(t, "rerun-unknown")
	unknown["rerun_of_task_id"] = id(99)
	request(t, h, "/v1/tasks", token, unknown, 404, "unknown_task")
	for _, field := range []string{"parent_task_id", "escalation"} {
		linked := intake(t, "linked-"+field)
		linked[field] = original
		if field == "escalation" {
			linked[field] = object{"reason": "follow up", "last_result": object{}}
		}
		request(t, h, "/v1/tasks", token, linked, 422, "schema_invalid")
	}
	want(t, total(t, f, "tasks"), tasks)
	want(t, total(t, f, "events"), events)
}
