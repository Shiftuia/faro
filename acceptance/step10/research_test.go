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
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
)

const fixtureCredential = "step10-acceptance-fixture"

// Intake and every stage of the shipped research declaration are offline: no alias implies web, and every agent
// stage is granted read-only access alone.
func TestResearchDeclaresNoWeb(t *testing.T) {
	t.Parallel()
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": shipped.WorkType(t, "research")}))
	must(t, err)
	research := decls[0].Decl
	if research.Version <= 1 {
		t.Error("offline declaration must advance the pinned research version")
	}
	for _, alias := range research.Intake.Aliases {
		if alias.Name == "research.web" {
			t.Errorf("research still exposes a web alias: %+v", alias)
		}
	}
	for _, stage := range research.Stages {
		if stage.Agent != nil && !slices.Equal(stage.Agent.Permissions, []contract.Permission{contract.PermissionRo}) {
			t.Errorf("research stage %q is granted %v, want read-only alone", stage.ID, stage.Agent.Permissions)
		}
	}
}

// The API rejects the retired web alias, and the web option of a work type none of whose stages declares web,
// without writing a task.
func TestResearchIntakeRefusesWeb(t *testing.T) {
	t.Parallel()
	db, handler := researchIntake(t)
	for _, test := range []struct{ name, workType, code string }{
		{"alias", "research.web", "unknown_work_type"},
		{"option", "research", "option_not_allowed"},
	} {
		// In the test itself, not a parallel subtest: the count below must follow every refused intake.
		spec := example[map[string]any](t, "task-spec.research")
		spec["work_type"], spec["repos"] = test.workType, []any{}
		spec["idempotency_key"] = "step10:" + test.name
		if test.name == "option" {
			spec["options"] = map[string]bool{"web": true}
		}
		reply := postTask(t, handler, spec)
		if reply.Code != http.StatusUnprocessableEntity || !strings.Contains(reply.Body.String(), `"code":"`+test.code+`"`) {
			t.Errorf("%s: web intake returned %d %s, expected 422 %s", test.name, reply.Code, reply.Body, test.code)
		}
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

// A task role replacing an overridable stage's role must hold every permission the stage declares in its ceiling:
// the permission is never narrowed to what the role allows. Intake refuses it and stores nothing.
func TestRoleOverrideOutsideCeilingIsRefusedAtIntake(t *testing.T) {
	t.Parallel()
	db, handler := researchIntakeWith(t, func(*contract.Config) {})
	spec := example[map[string]any](t, "task-spec.research")
	spec["role"], spec["idempotency_key"] = "writer", "step10:writer"
	reply := postTask(t, handler, spec)
	if reply.Code != http.StatusUnprocessableEntity || !strings.Contains(reply.Body.String(), `"code":"role_incompatible"`) {
		t.Fatalf("override by a role without ro returned %d %s, expected 422 role_incompatible", reply.Code, reply.Body)
	}
	var tasks int
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM tasks").Scan(&tasks))
	if tasks != 0 {
		t.Errorf("refused override persisted %d tasks", tasks)
	}
	spec["role"], spec["idempotency_key"] = "research", "step10:research"
	if reply := postTask(t, handler, spec); reply.Code != http.StatusCreated {
		t.Errorf("override by the stage's own role returned %d %s", reply.Code, reply.Body)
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
	return researchIntakeWith(t, func(*contract.Config) {})
}

// researchIntakeWith is researchIntake over the example config after edit changes it.
func researchIntakeWith(t *testing.T, edit func(*contract.Config)) (*sql.DB, http.Handler) {
	t.Helper()
	return researchIntakeOf(t, shipped.WorkType(t, "research"), edit)
}

// A stage may declare web like any permission within its role's ceiling: a copy of research whose execute stage
// declares ro and web loads with both, and a task asking for web is stored.
func TestAStageMayDeclareWeb(t *testing.T) {
	t.Parallel()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "research"), &d))
	for _, s := range d["stages"].([]any) {
		if agent, ok := s.(map[string]any)["agent"].(map[string]any); ok {
			agent["permissions"] = []any{"ro", "web"}
		}
	}
	raw, err := json.Marshal(d)
	must(t, err)
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": raw}))
	must(t, err)
	for _, stage := range decls[0].Decl.Stages {
		if stage.Agent != nil && !slices.Equal(stage.Agent.Permissions, []contract.Permission{contract.PermissionRo, contract.PermissionWeb}) {
			t.Errorf("stage %q loads with %v, want ro and web", stage.ID, stage.Agent.Permissions)
		}
	}
	_, handler := researchIntakeOf(t, raw, func(*contract.Config) {})
	spec := example[map[string]any](t, "task-spec.research")
	spec["options"], spec["idempotency_key"] = map[string]bool{"web": true}, "step10:web-stage"
	if reply := postTask(t, handler, spec); reply.Code != http.StatusCreated {
		t.Errorf("a task asking for web on a work type with a web stage returned %d %s, want 201", reply.Code, reply.Body)
	}
}

// researchIntakeOf is the write API over the example config, after edit changes it, with the research declaration
// raw applied.
func researchIntakeOf(t *testing.T, raw []byte, edit func(*contract.Config)) (*sql.DB, http.Handler) {
	t.Helper()
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	edit(&cfg)
	cfg.Clients[0].TokenSHA256 = contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(fixtureCredential))))
	cfg.Clients[0].May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemSubmit}
	writer := engine.New(db, cfg, suiteRoles(), fixtureClock, nil)
	applyResearch(t, writer, raw)
	return db, api.NewWriteHandler(writer, cfg)
}

func fixtureClock() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }

// suiteRoles is the agent-skills port the suite's writers read: research (with web in its ceiling), writer (rw
// alone, for research), dev and test-author (ro and rw, for the dev probe) and agent-run.
func suiteRoles() *skillstest.Roles {
	return skillstest.New(skillstest.Commit40('a'), map[string]contract.RoleBridge{
		"research":    skillstest.Bridge([]contract.Permission{contract.PermissionRo, contract.PermissionWeb}, "research"),
		"writer":      skillstest.Bridge([]contract.Permission{contract.PermissionRw}, "research"),
		"dev":         skillstest.RW(devProbe),
		"test-author": skillstest.RW(devProbe),
		"agent-run":   skillstest.RO("agent.run"),
	})
}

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
