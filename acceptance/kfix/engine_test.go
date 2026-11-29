package kfix_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

const (
	epoch  = "2026-11-26T00:00:00.000000000Z"
	minute = "2026-11-26T00:01:00.000000000Z"
	bearer = "local-kfix-operator"
)

type object = map[string]any

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	must(t, db.QueryRowContext(t.Context(), q, args...).Scan(&v))
	return v
}

func example[T any](t *testing.T, name string) T {
	t.Helper()
	return readJSON[T](t, instance(t, name))
}

func pool(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)")
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type engineFixture struct {
	db, peer *sql.DB
	cfg      contract.Config
}

func newEngineFixture(t *testing.T) *engineFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "faro.db")
	f := &engineFixture{db: pool(t, path), peer: pool(t, path), cfg: example[contract.Config](t, "config.example")}
	exec(t, f.db, "PRAGMA journal_mode=WAL")
	must(t, store.MigrateUp(t.Context(), f.db))
	f.cfg.WorkTypesDir = contract.AbsPath(filepath.Join(t.TempDir(), "declarations"))
	must(t, os.Mkdir(string(f.cfg.WorkTypesDir), 0o700))
	files := map[string][]byte{"research.json": repoFile(t, "config/work-types/research.json")}
	for name, raw := range files {
		must(t, os.WriteFile(filepath.Join(string(f.cfg.WorkTypesDir), name), raw, 0o600))
	}
	decls, err := worktype.Load(files)
	must(t, err)
	f.cfg.Clients[0].TokenSHA256 = digestOf(bearer)
	f.cfg.Routing.Accounts[0].MaxConcurrent = 1
	payload := example[contract.EventRecord](t, "event.config-applied").Payload
	payload["work_types"] = []contract.WorkTypeRef{decls[0].Ref}
	payload["config"] = f.cfg
	payload["config_sha256"] = digestOf(string(jsonBytes(t, f.cfg)))
	exec(t, f.db, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'config.applied','system','engine',?)",
		uuid(1), epoch, string(jsonBytes(t, payload)))
	d := decls[0]
	exec(t, f.db, "INSERT INTO work_types VALUES(?,?,?,?,?)", d.Ref.SHA256, d.Ref.Name, d.Ref.Version, string(jsonBytes(t, d.Decl)), uuid(1))
	return f
}

func (f *engineFixture) engine(now string) *engine.Engine {
	ts, err := time.Parse(time.RFC3339Nano, now)
	if err != nil {
		panic(err)
	}
	sha := contract.GitSHA(strings.Repeat("a", 40))
	return engine.New(f.db, f.cfg, sha, func() time.Time { return ts }, nil)
}

// endedRun returns an engine with one run started (through the write API and Schedule) and a terminal report
// whose single invocation carries the given cost literal, plus the wanted ids.
func (f *engineFixture) runningRun(t *testing.T) (e *engine.Engine, task, run, cmd contract.UUID, session string) {
	t.Helper()
	e = f.engine(epoch)
	spec := example[object](t, "task-spec.research")
	spec["idempotency_key"] = "kfix-intake"
	rec := postJSON(t, api.NewWriteHandler(e, f.cfg), "/v1/tasks", jsonBytes(t, spec))
	task = contract.UUID(rec["task_id"].(string))
	must(t, e.Schedule(t.Context()))
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM stage_runs r JOIN events admit ON admit.stage_run_id=r.id JOIN outbox o ON o.caused_by_event=admit.id
		WHERE r.task_id=? AND r.stage='execute' AND r.state='starting' AND admit.kind='stage_run.admitted'
		AND o.kind='start_job'`, task).Scan(&run, &cmd, &session))
	n, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	if n != 1 {
		t.Fatalf("claimed attempt %d, want 1", n)
	}
	start := example[contract.EventRecord](t, "event.stage-run-started")
	hexRun := strings.ReplaceAll(string(run), "-", "")
	start.Ts = epoch
	start.TaskID, start.StageRunID, start.CausationID = &task, &run, &cmd
	start.Payload["unit"] = "faro-R" + hexRun + ".service"
	start.Payload["run_dir"] = "runs/" + hexRun
	start.Payload["workspace_path"] = string(f.cfg.Server.WorkspaceRoot) + "/" + hexRun
	start.Payload["session_id"] = session
	start.Payload["hostres_lease"].(map[string]any)["request_id"] = string(cmd)
	must(t, e.Submit(t.Context(), start))
	if got := scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run); got != "running" {
		t.Fatalf("run state = %s, want running", got)
	}
	return e, task, run, cmd, session
}

func postJSON(t *testing.T, h http.Handler, path string, body []byte) object {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+bearer)
	r.Header.Set("X-Faro-Unix-Peer", "dima")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST %s: got %d %s", path, w.Code, w.Body)
	}
	var reply object
	must(t, json.Unmarshal(w.Body.Bytes(), &reply))
	return reply
}

func digestOf(s string) contract.SHA256 {
	return contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(s))))
}

// endedReport builds a succeeded report whose invocations carry the given cost literals (one row per literal,
// numbered from 1). Costs travel as json.Number so the literal reaches the engine unrepaired.
func endedReport(t *testing.T, task, run, cmd contract.UUID, session string, costs ...string) contract.EventRecord {
	t.Helper()
	r := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	r.TaskID, r.StageRunID, r.CausationID = &task, &run, &cmd
	r.Ts = minute
	r.Payload["running_s"] = 60
	r.Payload["transcript"] = nil
	base := r.Payload["invocations"].([]any)[0].(map[string]any)
	var invs []any
	for i, c := range costs {
		inv := object{}
		for k, v := range base {
			inv[k] = v
		}
		inv["n"] = i + 1
		inv["session_id"], inv["started_at"], inv["ended_at"] = session, epoch, minute
		usage := object{}
		for k, v := range base["usage"].(map[string]any) {
			usage[k] = v
		}
		usage["cost_usd"] = json.Number(c)
		inv["usage"] = usage
		for _, stream := range []string{"stdout", "stderr"} {
			ref := object{}
			for k, v := range base[stream].(map[string]any) {
				ref[k] = v
			}
			ref["path"] = "runs/" + strings.ReplaceAll(string(run), "-", "") + "/inv-" + string(rune('1'+i)) + "." + stream
			inv[stream] = ref
		}
		invs = append(invs, inv)
	}
	r.Payload["invocations"] = invs
	return r
}

func storedCosts(t *testing.T, f *engineFixture, run contract.UUID) string {
	t.Helper()
	return scalar[string](t, f.peer, `SELECT coalesce(group_concat(n||'='||coalesce(cost_usd,'null'), ','), '')
		FROM (SELECT n, cost_usd FROM invocations WHERE stage_run_id=? ORDER BY n)`, run)
}

func rejectedCount(t *testing.T, f *engineFixture) int {
	t.Helper()
	return scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='event.rejected' AND json_extract(payload_json,'$.reason_code')='schema_invalid'")
}

// AC-4 through Engine.Submit: the strict single-pass decode (D-105) still refuses a number literal over 32 bytes,
// so a 33-character cost is rejected as schema_invalid exactly as before. Exactly 32 characters is kept.
func TestSubmitOverLongCost(t *testing.T) {
	t.Run("33 characters", func(t *testing.T) {
		f := newEngineFixture(t)
		e, task, run, cmd, session := f.runningRun(t)
		rejected := rejectedCount(t, f)
		report := endedReport(t, task, run, cmd, session, "0.91", decimalOf(33), "0.5")
		must(t, e.Submit(t.Context(), report))
		equal(t, "schema_invalid rejections", rejectedCount(t, f)-rejected, 1)
		equal(t, "stage_run.ended events", scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='stage_run.ended' AND stage_run_id=?", run), 0)
		equal(t, "run state", scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")
		equal(t, "command state", scalar[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd), "dispatched")
		equal(t, "stored invocations", storedCosts(t, f, run), "")
	})
	t.Run("32 characters", func(t *testing.T) {
		f := newEngineFixture(t)
		e, task, run, cmd, session := f.runningRun(t)
		exact := decimalOf(32)
		must(t, e.Submit(t.Context(), endedReport(t, task, run, cmd, session, exact)))
		equal(t, "schema_invalid rejections", rejectedCount(t, f), 0)
		equal(t, "run state", scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "succeeded")
		equal(t, "stored invocations", storedCosts(t, f, run), "1="+exact)
	})
}
