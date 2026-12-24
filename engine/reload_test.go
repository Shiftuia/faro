package engine

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
)

const (
	reloadAccount = "primary-account"
	reloadRun     = "0193a1b2-c3d4-7e5f-8a9b-000000000200"
	reloadSkills  = contract.GitSHA("1111111111111111111111111111111111111111")
	reloadNew     = contract.GitSHA("2222222222222222222222222222222222222222")
	reloadRev     = contract.GitSHA("3333333333333333333333333333333333333333")
)

// reloadConfig is the shipped example configuration with exactly the named accounts, so the one
// queued research task can be admitted under it.
func reloadConfig(t *testing.T, accounts ...string) contract.Config {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "contracts", "examples", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Instance contract.Config `json:"instance"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	cfg := doc.Instance
	base := cfg.Routing.Accounts[0]
	cfg.Routing.Accounts = nil
	for _, id := range accounts {
		a := base
		a.ID = contract.Key(id)
		cfg.Routing.Accounts = append(cfg.Routing.Accounts, a)
	}
	return cfg
}

// waitingRun turns the fixture's queued task into one with a waiting execute run: pinned to
// reloadAccount as a backoff retry leaves it, or unpinned as a first attempt is.
func waitingRun(t *testing.T, db *sql.DB, pinned bool) {
	t.Helper()
	route, attempt, retry := "NULL, NULL, NULL, NULL, NULL", 1, "NULL"
	if pinned {
		route = "'subscription', 'm', 'high', 'routing_table', '" + reloadAccount + "'"
		attempt, retry = 2, "'"+historyTS+"'"
	}
	for _, q := range []string{
		`INSERT INTO ref_event_kinds(value, origin, added_seq) VALUES ('stage_run.created', 'fixture', 1)`,
		`INSERT INTO ref_stage_kinds(value, origin, added_seq) VALUES ('execute', 'fixture', 1)`,
		`INSERT INTO ref_clis(value, origin, added_seq) VALUES ('subscription', 'fixture', 1)`,
		`INSERT INTO ref_efforts(value, origin, added_seq) VALUES ('high', 'fixture', 1)`,
		`UPDATE tasks SET state='running', current_stage='execute', role='research' WHERE id='` + historyTask + `'`,
		`INSERT INTO events(id, ts, kind, task_id, actor_kind, actor_id, payload_json)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000201', '` + historyTS + `', 'stage_run.created', '` + historyTask + `', 'system', 'engine',
 '{"stage":"execute","kind":"execute","attempt":` + strconv.Itoa(attempt) + `,"inputs":{}}')`,
		`INSERT INTO stage_runs(id, task_id, stage, kind, attempt, created_seq, state, created_at, retry_after, role,
 resolved_cli, resolved_model, resolved_effort, route_source, account_id)
 VALUES ('` + reloadRun + `', '` + historyTask + `', 'execute', 'execute', ` + strconv.Itoa(attempt) + `,
 (SELECT seq FROM events WHERE id='0193a1b2-c3d4-7e5f-8a9b-000000000201'), 'waiting', '` + historyTS + `', ` + retry + `, 'research', ` + route + `)`,
	} {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func reloadEngine(t *testing.T, cfg contract.Config, run *bool) *Engine {
	t.Helper()
	db := historyDB(t, storedDeclaration(t, withRemovedFields))
	if run != nil {
		waitingRun(t, db, *run)
	}
	now := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
	e := New(db, cfg, researchRoles(reloadSkills), func() time.Time { return now }, nil)
	if err := e.ApplyConfig(t.Context(), reloadRev, nil); err != nil {
		t.Fatal(err)
	}
	return e
}

func ptr[T any](v T) *T { return &v }

func (e *Engine) count(t *testing.T, query string) (n int) {
	t.Helper()
	if err := e.db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *Engine) startJobs(t *testing.T) string {
	t.Helper()
	var payload string
	if err := e.db.QueryRowContext(t.Context(), `SELECT payload_json FROM outbox WHERE kind='start_job'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func skillsStamp(c contract.GitSHA) string { return `"agent_skills_commit":"` + string(c) + `"` }

func TestReloadRoutesToAnAddedAccountAndStampsNewJobsWithTheCommitThePortNames(t *testing.T) {
	// config.v1 needs an account; the one before the reload takes no work.
	before := reloadConfig(t, "retired")
	before.Routing.Accounts[0].Enabled = false
	e := reloadEngine(t, before, nil)
	e.roles.(*fakeRoles).push(reloadNew)
	if _, err := e.Reload(t.Context(), reloadConfig(t, "spare"), pricing.Catalog{}, mcp.Registry{}, reloadRev, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	job := e.startJobs(t)
	if !strings.Contains(job, `"account_id":"spare"`) || !strings.Contains(job, skillsStamp(reloadNew)) {
		t.Errorf("the first job after the reload is not on the new account and commit: %.400s", job)
	}
	var recorded string
	if err := e.db.QueryRowContext(t.Context(), `SELECT payload_json FROM events WHERE kind='config.applied' ORDER BY seq DESC LIMIT 1`).Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recorded, skillsStamp(reloadNew)) {
		t.Errorf("config.applied does not record the commit the port named: %.400s", recorded)
	}
}

func TestReloadLeavesAJobAlreadyStartedWithItsCommit(t *testing.T) {
	e := reloadEngine(t, reloadConfig(t, reloadAccount), nil)
	if err := e.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.roles.(*fakeRoles).push(reloadNew)
	if _, err := e.Reload(t.Context(), reloadConfig(t, "spare"), pricing.Catalog{}, mcp.Registry{}, reloadRev, nil); err != nil {
		t.Fatal(err)
	}
	if job := e.startJobs(t); !strings.Contains(job, skillsStamp(reloadSkills)) || !strings.Contains(job, `"account_id":"`+reloadAccount+`"`) {
		t.Errorf("a job admitted before the reload changed: %.400s", job)
	}
}

func TestReloadThatTheWorkInFlightCannotRunUnderChangesNothing(t *testing.T) {
	for _, c := range []struct {
		name string
		trim bool
	}{
		{"a waiting run pinned to a removed account", false},
		{"a waiting run pinned to a removed account during a cache trim", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := reloadEngine(t, reloadConfig(t, reloadAccount), ptr(true))
			e.cacheTrim.Store(c.trim)
			applied := e.count(t, `SELECT count(*) FROM events WHERE kind='config.applied'`)
			_, err := e.Reload(t.Context(), reloadConfig(t, "spare"), pricing.Catalog{}, mcp.Registry{}, reloadRev, nil)
			if err == nil || !strings.Contains(err.Error(), "does not fit the work in flight") {
				t.Fatalf("Reload = %v, want the refusal naming the work in flight", err)
			}
			if got := e.count(t, `SELECT count(*) FROM events WHERE kind='config.applied'`); got != applied {
				t.Errorf("a refused reload recorded config.applied: %d -> %d", applied, got)
			}
			if len(e.Config().Routing.Accounts) != 1 {
				t.Errorf("a refused reload changed what is in force: %+v", e.Config().Routing.Accounts)
			}
		})
	}
}
