package step12_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
)

// AC-1, AC-2: /ui/ shows an open owner.action task with "action needed · waiting on you",
// /ui/work-types renders its human stage box as "you" with no cpu, and `faro task list --work-type owner.action`
// lists the open owner action.
func TestUINowWorkTypesAndCLIForOwnerAction(t *testing.T) {
	cfg := routedConfig(t, withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"}))
	f := setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
	shipped.SeedAllResultSchemas(t, f.db)

	writes := api.NewWriteHandler(f.engine(at(minute)), f.cfg)
	body := encoded(t, object{
		"schema":          "faro.task-spec.v1",
		"idempotency_key": "ui-oa-1",
		"title":           "Connect Facebook page",
		"brief_md":        "Grant page permissions in Meta Business Suite.",
		"work_type":       "owner.action",
		"acceptance":      []any{},
		"repos":           []any{},
		"priority_class":  "p2",
		"tier":            "S",
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/tasks", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	writes.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/tasks: %d %s", rec.Code, rec.Body)
	}

	screenBody := page(t, f.screen(at(minute)), "/ui/", http.StatusOK)
	shows(t, visible(byID(t, screenBody, "now")), "Connect Facebook page", "action needed · waiting on you")

	wtBody := page(t, f.screen(at(minute)), workTypesPage, http.StatusOK)
	oaBlock := pipelineNamed(t, wtBody, "owner.action")
	boxes := stageBoxes(t, oaBlock)
	want(t, len(boxes), 1)
	boxText := visible(boxes[0])
	shows(t, boxText, "act", "you")
	hides(t, boxText, "cpu")

	l := &loopback{h: f.reads(at(minute))}
	status, out, errOut := run(t, l, token, "task", "list", "--work-type", "owner.action")
	want(t, status, 0)
	want(t, errOut, "")
	shows(t, out, "owner.action", "blocked", "Connect Facebook page")
}
