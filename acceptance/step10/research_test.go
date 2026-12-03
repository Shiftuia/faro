package step10_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
)

const fixtureCredential = "step10-acceptance-fixture"

// AC-6. Intake and all stage ceilings of the shipped research declaration are offline.
func TestResearchDeclaresNoWeb(t *testing.T) {
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": shipped.WorkType(t, "research")}))
	must(t, err)
	research := decls[0].Decl
	if research.Version <= 1 {
		t.Error("offline declaration must advance the pinned research version")
	}
	if slices.Contains(research.Intake.OptionsAllowed, "web") {
		t.Error("research intake still permits the web option")
	}
	for _, alias := range research.Intake.Aliases {
		if alias.Name == "research.web" || slices.Contains(alias.ImpliesOptions, "web") {
			t.Errorf("research still exposes a web alias: %+v", alias)
		}
	}
	for _, stage := range research.Stages {
		if slices.Contains(stage.Permissions, "web") || slices.Contains(stage.TaskMayAdd, "web") {
			t.Errorf("research stage %q still allows web", stage.ID)
		}
	}
}

// AC-6. The API rejects both retired entry points without writing a task.
func TestResearchIntakeRefusesWeb(t *testing.T) {
	db, handler := researchIntake(t)
	for _, test := range []struct{ name, workType, code string }{
		{"alias", "research.web", "unknown_work_type"},
		{"option", "research", "option_not_allowed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := example[map[string]any](t, "task-spec.research")
			spec["work_type"], spec["repos"] = test.workType, []any{}
			spec["idempotency_key"] = "step10:" + test.name
			if test.name == "option" {
				spec["options"] = map[string]bool{"web": true}
			}
			reply := postTask(t, handler, spec)
			if reply.Code != http.StatusUnprocessableEntity || !strings.Contains(reply.Body.String(), `"code":"`+test.code+`"`) {
				t.Errorf("web intake returned %d %s, expected 422 %s", reply.Code, reply.Body, test.code)
			}
		})
	}
	var tasks int
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM tasks").Scan(&tasks))
	if tasks != 0 {
		t.Errorf("refused web intake persisted %d tasks", tasks)
	}
	spec := example[map[string]any](t, "task-spec.research")
	if reply := postTask(t, handler, spec); reply.Code != http.StatusCreated {
		t.Errorf("ordinary repo research returned %d %s", reply.Code, reply.Body)
	}
}

func migratedResearchDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "faro.db") + "?_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", path)
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { must(t, db.Close()) })
	_, err = db.ExecContext(t.Context(), "PRAGMA journal_mode=WAL")
	must(t, err)
	must(t, store.MigrateUp(t.Context(), db))
	return db
}

func researchIntake(t *testing.T) (*sql.DB, http.Handler) {
	t.Helper()
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	cfg.Clients[0].TokenSHA256 = contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(fixtureCredential))))
	cfg.Clients[0].May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemSubmit}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	writer := engine.New(db, cfg, rev, fixtureClock, nil)
	applyResearch(t, writer, shipped.WorkType(t, "research"))
	return db, api.NewWriteHandler(writer, cfg)
}

func fixtureClock() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }

func applyResearch(t *testing.T, writer *engine.Engine, raw []byte) {
	t.Helper()
	rev := contract.GitSHA(strings.Repeat("a", 40))
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": raw}))
	must(t, err)
	must(t, writer.ApplyConfig(t.Context(), rev, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: raw, Schemas: decls[0].Schemas}}))
}

func postTask(t *testing.T, handler http.Handler, spec map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(spec)
	must(t, err)
	req := httptest.NewRequest(http.MethodPost, "/v1/tasks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fixtureCredential)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
