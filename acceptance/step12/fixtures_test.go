package step12_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

const (
	epoch    = "2026-11-26T00:00:00.000000000Z"
	minute   = "2026-11-26T00:01:00.000000000Z"
	gateTime = "2026-11-26T00:30:00.000000000Z"
	token    = "local-step12-operator"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want[T comparable](t *testing.T, got, expected T) {
	t.Helper()
	if got != expected {
		t.Fatalf("got %v, want %v", got, expected)
	}
}

func id(n int) string { return fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n) }
func instant(s string) time.Time {
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return v
}

func file(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	must(t, e)
	return b
}

func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }

func encoded(t *testing.T, v any) string {
	t.Helper()
	b, e := json.Marshal(v)
	must(t, e)
	return string(b)
}

type sqlWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func write(t *testing.T, db sqlWriter, q string, args ...any) sql.Result {
	t.Helper()
	r, e := db.ExecContext(t.Context(), q, args...)
	if e != nil {
		t.Fatalf("%s: %v", q, e)
	}
	return r
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	must(t, db.QueryRowContext(t.Context(), q, args...).Scan(&v))
	return v
}

func pool(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, e := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)")
	must(t, e)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type fixture struct {
	db, peer *sql.DB
	// reader is a query-only pool: a handler that writes through it fails.
	reader *sql.DB
	cfg    contract.Config
	decl   worktype.Declaration
	// path is the database file; types are the pinned declarations by name.
	path  string
	types map[contract.Key]worktype.Declaration
}

func digest(s string) contract.SHA256 {
	return contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(s))))
}

func setup(t *testing.T) *fixture {
	t.Helper()
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	return setupWithDeclarations(t, cfg, map[string][]byte{
		"research.json": shipped.WorkType(t, "research"),
	})
}

func setupWithDeclarations(t *testing.T, cfg contract.Config, files map[string][]byte) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "faro.db")
	f := &fixture{db: pool(t, path), peer: pool(t, path), cfg: cfg, path: path, types: map[contract.Key]worktype.Declaration{}}
	f.reader = queryOnly(t, path)
	write(t, f.db, "PRAGMA journal_mode=WAL")
	must(t, store.MigrateUp(t.Context(), f.db))
	shipped.SeedVocabulary(t, f.db)
	f.cfg.WorkTypesDir = contract.AbsPath(filepath.Join(t.TempDir(), "declarations"))
	must(t, os.Mkdir(string(f.cfg.WorkTypesDir), 0700))
	files = shipped.WithSchemas(t, files)
	shipped.WriteWorkTypes(t, string(f.cfg.WorkTypesDir), files)
	ds, e := worktype.Load(files)
	must(t, e)
	var refs []contract.WorkTypeRef
	for _, d := range ds {
		refs = append(refs, d.Ref)
		f.types[d.Ref.Name] = d
		if d.Ref.Name == "research" {
			f.decl = d
		}
	}
	f.cfg.Clients[0].TokenSHA256 = digest(token)
	f.cfg.Clients[0].Actor = contract.Actor{Kind: "human", ID: "reviewer"}
	f.cfg.Routing.Accounts[0].MaxConcurrent = 1
	payload := example[contract.EventRecord](t, "event.config-applied").Payload
	payload["work_types"] = refs
	payload["config"] = f.cfg
	payload["config_sha256"] = digest(encoded(t, f.cfg))
	write(t, f.db, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'config.applied','system','engine',?)", id(1), epoch, encoded(t, payload))
	for _, d := range ds {
		f.pin(t, f.db, d)
	}
	return f
}

func (f *fixture) pin(t *testing.T, db sqlWriter, d worktype.Declaration) {
	t.Helper()
	write(t, db, "INSERT INTO work_types VALUES(?,?,?,?,?)", d.Ref.SHA256, d.Ref.Name, d.Ref.Version, encoded(t, d.Decl), id(1))
}

func (f *fixture) task(t *testing.T, db sqlWriter, n int, state, stage, priority string, role *contract.Key, ref contract.WorkTypeRef) {
	t.Helper()
	s := example[contract.TaskSpec](t, "task-spec.research")
	s.IdempotencyKey = contract.IdempotencyKey(id(n))
	s.Role = role
	s.PriorityClass = contract.PriorityClass(priority)
	raw := encoded(t, s)
	p := map[string]any{"spec": s, "work_type": ref, "submit_sha256": digest(raw)}
	res := write(t, db, `INSERT INTO events(id,ts,kind,task_id,actor_kind,actor_id,idempotency_key,payload_json)
 VALUES(?,?,'task.submitted',?,'human','reviewer',?,?)`, id(n+1000), epoch, id(n), id(n), encoded(t, p))
	seq, e := res.LastInsertId()
	must(t, e)
	write(t, db, `INSERT INTO tasks(id,seq,source_kind,source_id,idempotency_key,submit_sha256,spec_json,title,
 work_type_sha256,priority_class,tier,role,primary_repo,state,current_stage,enqueued_at,enqueue_seq,created_at,updated_at)
 VALUES(?,?,'human','reviewer',?,?,?,?,?,?,'S',?,'hostres',?,NULLIF(?,''),?,?,?,?)`,
		id(n), seq, id(n), digest(raw), raw, s.Title, ref.SHA256, priority, role, state, stage, epoch, seq, epoch, epoch)
}

func created(t *testing.T, db sqlWriter, owner, run int, stage string, attempt int, retry *contract.Timestamp) int64 {
	t.Helper()
	return createdAs(t, db, owner, run, stage, stage, attempt, retry)
}

// createdAs records a run's stage_run.created for a stage whose id is not its kind.
func createdAs(t *testing.T, db sqlWriter, owner, run int, stage, kind string, attempt int, retry *contract.Timestamp) int64 {
	t.Helper()
	p := contract.EventPayloadStageRunCreated{Stage: contract.Key(stage), Kind: contract.StageKind(kind), Attempt: attempt, RetryAfter: retry}
	if retry != nil {
		failure := contract.FailureClassTransient
		p.Inputs.PreviousFailure = &failure
	}
	r := write(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'stage_run.created',?,?,'system','engine','event',?,?)`, id(run+2000), epoch, id(owner), id(run), id(owner+1000), encoded(t, p))
	seq, e := r.LastInsertId()
	must(t, e)
	return seq
}

// checkStarted stores the start_job that admitted check run of task owner on the host: every check past waiting has one.
func checkStarted(t *testing.T, db sqlWriter, owner, run int, stage string) {
	t.Helper()
	payload := example[contract.CommandRecord](t, "command.start-job").Payload
	job := payload["job"].(object)
	job["stage_run_id"], job["task_id"], job["stage"], job["kind"], job["placement"] = id(run), id(owner), stage, "check", "host"
	job["timeouts"].(object)["grant_wait_s"] = 0
	job["spec"] = object{"type": "check", "agent": nil, "deliver": nil,
		"check": object{"image": "repo-toolchain", "env": []any{}, "timeout_s": nil, "output_bytes": nil}}
	write(t, db, `INSERT INTO outbox(id,kind,task_id,stage_run_id,state,attempts,caused_by_event,payload_json,created_at,dispatched_at,done_at)
 VALUES(?,'start_job',?,?,'done',1,?,?,?,?,?)`, id(run+3000), id(owner), id(run), id(run+2000), encoded(t, payload), epoch, epoch, epoch)
}

func (f *fixture) waiting(t *testing.T, db sqlWriter, n int, mode, priority string) {
	t.Helper()
	stage := "execute"
	if mode == "vault" {
		stage = "deliver"
	}
	f.task(t, db, n, "running", stage, priority, nil, f.decl.Ref)
	attempt := 1
	var retry *contract.Timestamp
	var role any
	if stage == "execute" {
		role = "research"
	}
	if mode == "retry" || mode == "vault" {
		final := "failed"
		var failure, result, schema, routing any = "transient", nil, nil, nil
		if mode == "vault" {
			final = "succeeded"
			failure = nil
			result = encoded(t, shipped.ResearchDone[map[string]any](t))
			schema = "faro/result.research.v2"
			routing = "done"
		} else {
			attempt = 2
			due := contract.Timestamp(minute)
			retry = &due
		}
		write(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,ended_at,failure_class,result_json,result_schema,routing_key,
    role,resolved_cli,resolved_model,resolved_effort,route_source,account_id)
    VALUES(?,?,'execute','execute',1,?,?,?,?,?,?,?,?,'research','subscription','pinned-model','high','routing_table','primary-account')`,
			id(n+100), id(n), created(t, db, n, n+100, "execute", 1, nil), final, epoch, epoch, failure, result, schema, routing)
	}
	write(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,retry_after,role)
 VALUES(?,?,?,?,?,?,'waiting',?,?,?)`, id(n+200), id(n), stage, stage, attempt, created(t, db, n, n+200, stage, attempt, retry), epoch, retry, role)
}

func (f *fixture) failureGate(t *testing.T, n int) {
	t.Helper()
	f.waiting(t, f.db, n, "retry", "p2")
	write(t, f.db, "DELETE FROM stage_runs WHERE id=?", id(n+200))
	write(t, f.db, "UPDATE tasks SET state='blocked' WHERE id=?", id(n))
	g := example[contract.GateRecord](t, "gate.failure")
	g.ID = contract.UUID(id(n + 300))
	g.TaskID = contract.UUID(id(n))
	rid := contract.UUID(id(n + 100))
	g.StageRunID = &rid
	g.Context.StageRunID = &rid
	write(t, f.db, "UPDATE stage_runs SET failure_class=?, failure_signature=? WHERE id=?", g.Context.FailureClass, g.Context.FailureSignature, rid)
	opened := id(n + 400)
	actors := []string{f.cfg.Clients[0].Actor.ID}
	payload := map[string]any{"gate_id": g.ID, "kind": g.Kind, "options": g.Options, "context": g.Context, "allowed_actors": actors, "deadline": gateTime, "default_option": g.DefaultOption, "question": g.Question}
	write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'gate.opened',?,?,'system','engine','event',?,?)`, opened, epoch, id(n), rid, id(n+1000), encoded(t, payload))
	write(t, f.db, `INSERT INTO gates(id,task_id,stage_run_id,kind,state,question,options_json,default_option,deadline,allowed_actors_json,context_json,opened_event_id,opened_at)
 VALUES(?,?,?,'failure','open',?,?,'cancel',?,?,?,?,?)`, g.ID, id(n), rid, g.Question, encoded(t, g.Options), gateTime, encoded(t, actors), encoded(t, g.Context), opened, epoch)
}

func commitSHA() contract.GitSHA { return contract.GitSHA(strings.Repeat("a", 40)) }

// suiteRoles is the agent-skills port every engine and read of the suite takes its roles from, at commitSHA: a
// role for every role the shipped declarations name, test-author with a default model.
func suiteRoles() *skillstest.Roles {
	rw := []contract.Permission{contract.PermissionRw}
	tests := skillstest.Bridge(rw, "dev.repo")
	tests.DefaultModel = &contract.Candidate{CLI: "subscription", Model: "tests-model", Effort: "high"}
	return skillstest.New(string(commitSHA()), map[string]contract.RoleBridge{
		"research":    skillstest.RO("research"),
		"agent-run":   skillstest.Bridge([]contract.Permission{contract.PermissionRo, contract.PermissionRw, contract.PermissionWeb}, "agent.run"),
		"test-author": tests,
		"dev":         skillstest.Bridge(rw, "dev.repo", "dev.repo-lite"),
		"reviewer":    skillstest.RO("dev.repo"),
	})
}

func queryOnly(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, e := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)&_pragma=query_only(1)")
	must(t, e)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (f *fixture) maint(t *testing.T, n int, state string, attempts int) {
	t.Helper()
	write(t, f.db, `INSERT INTO outbox(id,kind,state,attempts,caused_by_event,payload_json,created_at,dispatched_at)
 VALUES(?,'run_maintenance',?,?,?,'{"kind":"gc","trigger":"operator"}',?,CASE WHEN ?='dispatched' THEN ? END)`, id(n), state, attempts, id(1), epoch, state, epoch)
}
