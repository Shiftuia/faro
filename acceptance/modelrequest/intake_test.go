package modelrequest_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// AC-1: a request is stored with the task as the client sent it, and it is part of the submission: the same key
// with another model is an idempotency conflict, the same spec a replay.
func TestAModelRequestIsStoredWithTheTask(t *testing.T) {
	f := newFixture(t)
	s := spec("stored", model(geminiID, "high"))
	task := f.created(s)
	want(t, "stored model", scalar[string](t, f.peer, "SELECT json_extract(spec_json,'$.model') FROM tasks WHERE id=?", task),
		`{"effort":"high","id":"`+geminiID+`"}`)
	f.submit(studioToken, s, http.StatusOK)
	refused(t, f.submit(studioToken, spec("stored", model(sonnetID, "high")), http.StatusConflict), "idempotency_conflict", "")
	refused(t, f.submit(studioToken, spec("stored", nil), http.StatusConflict), "idempotency_conflict", "")
}

// AC-1: an id that is not a canonical catalog id, an alias included, is refused with a detail at /model/id naming
// the ids a client may choose, and nothing is stored.
func TestAnUnknownModelIsRefusedNamingTheChoosableIDs(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"gpt-7", "opus", "gemini-3.1-pro-high"} {
		key := "unknown-" + id
		msg := refused(t, f.submit(studioToken, spec(key, model(id, "")), http.StatusUnprocessableEntity), "unknown_model", "/model/id")
		for _, c := range choosable {
			if !strings.Contains(msg, c) {
				t.Errorf("unknown %s: the message %q does not name the choosable %s", id, msg, c)
			}
		}
		for _, never := range []string{haikuID, gptID} {
			if strings.Contains(msg, never) {
				t.Errorf("unknown %s: the message %q names %s, which no enabled account serves", id, msg, never)
			}
		}
		f.nothingRecorded(key)
	}
}

// AC-2: a catalog model no configured account can ever serve for the task is refused at intake: GPT-5's only
// candidate is on a disabled account, Haiku has no routing candidate (a role default is not one), and gpt-oss's
// only candidate carries data_use a task without a repo may not use.
func TestAModelNoEnabledAccountCanServeIsRefused(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{gptID, haikuID, ossID} {
		key := "unroutable-" + id
		msg := refused(t, f.submit(studioToken, spec(key, model(id, "")), http.StatusUnprocessableEntity), "model_unroutable", "")
		if !strings.Contains(msg, id) || !strings.Contains(msg, "execute") {
			t.Errorf("%s: the message %q does not name the model and the stage", id, msg)
		}
		f.nothingRecorded(key)
	}
	critic := spec("unroutable-critic", model(haikuID, ""))
	critic["role"] = "critic"
	refused(t, f.submit(studioToken, critic, http.StatusUnprocessableEntity), "model_unroutable", "")
}

// AC-1: a work type none of whose stages sets model_override takes no model at all, before the id is judged, so a
// request can never move dev.repo's or research's stages onto one model.
func TestAWorkTypeWithoutModelOverrideRefusesAModel(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{geminiID, "gpt-7"} {
		s := shipped.Instance[object](t, "task-spec.research")
		key := "research-" + id
		s["idempotency_key"], s["repos"], s["model"] = key, []any{}, model(id, "")
		refused(t, f.submit(ownerToken, s, http.StatusUnprocessableEntity), "option_not_allowed", "/model")
		f.nothingRecorded(key)
	}
}

// AC-1: the request's effort is a known effort and the request names nothing but id and effort.
func TestAMalformedModelRequestIsSchemaInvalid(t *testing.T) {
	f := newFixture(t)
	refused(t, f.submit(studioToken, spec("effort", model(geminiID, "turbo")), http.StatusUnprocessableEntity),
		"schema_invalid", "/model/effort")
	f.nothingRecorded("effort")

	extra := model(geminiID, "")
	extra["cli"] = "agy"
	reply := f.submit(studioToken, spec("member", extra), http.StatusUnprocessableEntity)
	want(t, "error code", reply["code"], any("schema_invalid"))
	found := false
	for _, d := range reply["details"].([]any) {
		found = found || strings.HasPrefix(d.(object)["path"].(string), "/model")
	}
	if !found {
		t.Fatalf("no detail of %v is under /model", reply["details"])
	}
	f.nothingRecorded("member")
}

// AC-1: release judges a backlog task's request against the configuration in force then, as intake does: a model
// whose only account was disabled meanwhile is refused and the task stays in the backlog until it is routable again.
func TestReleaseRechecksTheModelRequest(t *testing.T) {
	f := newFixture(t)
	s := spec("backlog", model(geminiID, ""))
	s["release"] = false
	task := f.created(s)
	want(t, "state", scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "backlog")
	release := func(key string, status int) object {
		return f.post("/v1/tasks/"+string(task)+"/release", studioToken,
			object{"schema": "faro.task-release.v1", "idempotency_key": key}, status)
	}

	f.reload(func(cfg *contract.Config) { accountEnabled(cfg, "google-main", false) })
	refused(t, release("release-refused", http.StatusUnprocessableEntity), "model_unroutable", "")
	want(t, "state after the refusal", scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "backlog")

	f.reload(func(cfg *contract.Config) { accountEnabled(cfg, "google-main", true) })
	release("release-ok", http.StatusOK)
	want(t, "state after the release", scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "queued")
}
