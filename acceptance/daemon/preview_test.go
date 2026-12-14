package daemon_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

const devSchemaFile = "schemas/result.dev.v2.json"

var devGaps = []string{"later"}

// dev.repo-lite made a preview is applied beside research: health lists both without changing colour, the screen
// shows the preview's gaps, and intake refuses its task with those gaps, twice under one key, storing nothing.
func TestServeListsAPreviewAndRefusesItsTasks(t *testing.T) {
	f := newFixture(t)
	preview := shipped.DevPreview(t)
	var decl, research struct {
		Version int `json:"version"`
	}
	must(t, json.Unmarshal(preview, &decl))
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &research))
	shipped.WriteWorkTypes(t, filepath.Join(f.dir, "types"), map[string][]byte{
		"dev.repo-lite.json": preview,
		devSchemaFile:        shipped.AllSchemas(t)[devSchemaFile],
	})
	address := configureTCP(t, f)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	unix := unixClient(t, f.socket)

	resp, err := request(t, t.Context(), unix, http.MethodGet, "http://faro/v1/health", "", nil)
	var health struct {
		Status    string `json:"status"`
		OpenAlert []any  `json:"open_alerts"`
		WorkTypes []struct {
			Name    string   `json:"name"`
			Version int      `json:"version"`
			Status  string   `json:"status"`
			Gaps    []string `json:"gaps"`
		} `json:"work_types"`
	}
	body := response(t, resp, err, http.StatusOK)
	readDocument(t, "health", body)
	must(t, json.Unmarshal(body, &health))
	if health.Status != "green" || len(health.OpenAlert) != 0 {
		t.Errorf("health %s with %d open alerts, want green with none", health.Status, len(health.OpenAlert))
	}
	type row struct {
		Name, Status string
		Version      int
		Gaps         []string
	}
	var listed []row
	for _, w := range health.WorkTypes {
		listed = append(listed, row{w.Name, w.Status, w.Version, w.Gaps})
	}
	want := []row{{"dev.repo-lite", "preview", decl.Version, devGaps}, {"research", "active", research.Version, []string{}}}
	if !reflect.DeepEqual(listed, want) {
		t.Errorf("health work types %+v, want %+v", listed, want)
	}

	p.await(t, "configured TCP listener", func(ctx context.Context) bool {
		var dialer net.Dialer
		c, err := dialer.DialContext(ctx, "tcp", address)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	resp, err = request(t, t.Context(), &http.Client{Timeout: ioDeadline}, http.MethodGet, "http://"+address+"/ui/", readCredential, nil)
	page := string(response(t, resp, err, http.StatusOK))
	for _, text := range append([]string{"dev.repo-lite", "preview"}, devGaps...) {
		if !strings.Contains(page, text) {
			t.Errorf("the screen does not show %q", text)
		}
	}

	spec := example[map[string]any](t, "task-spec.research")
	spec["work_type"], spec["idempotency_key"] = "dev.repo-lite", "daemon:preview"
	for range 2 {
		resp, err = request(t, t.Context(), unix, http.MethodPost, unixTasks, "", jsonBytes(t, spec))
		var refusal struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details []struct {
				Path, Keyword, Message string
			} `json:"details"`
		}
		must(t, json.Unmarshal(response(t, resp, err, http.StatusConflict), &refusal))
		if refusal.Code != "work_type_preview" || !strings.Contains(refusal.Message, "dev.repo-lite") {
			t.Fatalf("refusal %+v, want work_type_preview naming dev.repo-lite", refusal)
		}
		var gaps []string
		for _, d := range refusal.Details {
			if d.Path != "/work_type" || d.Keyword != "gap" {
				t.Errorf("detail %+v, want path /work_type and keyword gap", d)
			}
			gaps = append(gaps, d.Message)
		}
		if !reflect.DeepEqual(gaps, devGaps) {
			t.Errorf("refusal gaps %v, want %v", gaps, devGaps)
		}
	}
	var tasks int
	must(t, f.openDB(t, "ro").QueryRowContext(t.Context(), "SELECT count(*) FROM tasks").Scan(&tasks))
	if tasks != 0 {
		t.Errorf("%d tasks stored after refused submissions", tasks)
	}
	p.terminate(t)
}
