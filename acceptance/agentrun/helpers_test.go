package agentrun_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

type object = map[string]any

const (
	epoch = "2026-12-01T00:00:00.000000000Z"
	// The clients: the owner with every permission, two client services with submit and read, and one that may
	// submit but not read.
	ownerToken   = "agentrun-owner"
	clientAToken = "agentrun-client-a"
	clientBToken = "agentrun-client-b"
	writerToken  = "agentrun-writer-only"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want[T comparable](t testing.TB, what string, got, expected T) {
	t.Helper()
	if got != expected {
		t.Fatalf("%s = %v, want %v", what, got, expected)
	}
}

func instant(s string) time.Time {
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return v
}

func stamp(at time.Time) contract.Timestamp {
	return contract.Timestamp(at.UTC().Format("2006-01-02T15:04:05.000000000Z"))
}

func encoded(t testing.TB, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return raw
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func example[T any](t testing.TB, name string) T { return shipped.Instance[T](t, name) }

func hexOf(id contract.UUID) string { return strings.ReplaceAll(string(id), "-", "") }

// fixture is one database with agent.run and research applied through the writer, its write and read handlers
// over one fake clock, and the run root intake stores input files under.
type fixture struct {
	t        *testing.T
	db, peer *sql.DB
	dbPath   string
	cfg      contract.Config
	runRoot  string
	now      time.Time
	broker   *brokertest.Fake
	roles    *skillstest.Roles
	e        *engine.Engine
	write    http.Handler
	read     http.Handler
	step     int
	// vaultFile is the secret file of newMCPFixture's vault entry.
	vaultFile string
}

func client(name, token string, may ...contract.ConfigClientsElemMayElem) contract.ConfigClientsElem {
	sum := sha256.Sum256([]byte(token))
	return contract.ConfigClientsElem{Name: contract.Key(name), TokenSHA256: contract.SHA256(hex.EncodeToString(sum[:])),
		Actor: contract.Actor{Kind: "external", ID: name}, May: may}
}

// agentRunConfig is the example config on the fake broker with the four clients and its server roots under dir.
func agentRunConfig(t *testing.T, dir string) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal(encoded(t, example[contract.Config](t, "config.example")), &doc))
	doc["broker"] = "fake"
	delete(doc, "hostres")
	var cfg contract.Config
	must(t, json.Unmarshal(encoded(t, doc), &cfg))
	cfg.Server.RunRoot = contract.AbsPath(filepath.Join(dir, "runs"))
	cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(dir, "workspaces"))
	cfg.Server.TempRoot = contract.AbsPath(filepath.Join(dir, "tmp"))
	for _, root := range []contract.AbsPath{cfg.Server.RunRoot, cfg.Server.WorkspaceRoot, cfg.Server.TempRoot} {
		must(t, os.MkdirAll(string(root), 0o700))
	}
	read, submit := contract.ConfigClientsElemMayElemRead, contract.ConfigClientsElemMayElemSubmit
	cfg.Clients = []contract.ConfigClientsElem{
		client("owner", ownerToken, read, submit, contract.ConfigClientsElemMayElemAnswerGates, contract.ConfigClientsElemMayElemControl),
		client("client-a", clientAToken, read, submit),
		client("client-b", clientBToken, read, submit),
		client("writer-only", writerToken, submit),
	}
	cfg.Clients[0].Actor = contract.Actor{Kind: "human", ID: "reviewer"}
	cfg.Routing.Accounts[0].MaxConcurrent = 1
	cfg.Limits.ClientFailureAlertAfter = 5
	cfg.Roles.RwAllowed = append(cfg.Roles.RwAllowed, agentRoleIDs...)
	return cfg
}

func newFixture(t *testing.T) *fixture { return newFixtureWith(t, "held", func(*contract.Config) {}) }

// fixtureCommit is the agent-skills commit the fixture's port names until a test pushes another.
var fixtureCommit = skillstest.Commit40('a')

// agentRunRoles are the roles agent-skills holds for the fixture: research's, and the agent-run role and a client
// role ("critic") bound to agent.run, each with the ceiling agent.run v3's stage needs (agentRole).
func agentRunRoles() map[string]contract.RoleBridge {
	return skillstest.With(skillstest.Research(), map[string]contract.RoleBridge{
		"agent-run": agentRole(), "critic": agentRole(),
	})
}

// agentRole is a role bridge serving agent.run whose ceiling holds what its v3 stage declares, rw and web, beside ro.
func agentRole() contract.RoleBridge {
	return skillstest.Bridge([]contract.Permission{contract.PermissionRo, contract.PermissionRw, contract.PermissionWeb}, "agent.run")
}

// agentRoleIDs are the agent.run roles the suite's fixtures use; config's roles.rw_allowed lists them, as an rw
// ceiling needs.
var agentRoleIDs = []contract.Key{"agent-run", "critic", "designer", "illustrator", "gemini-critic"}

// withAgentSink adds the agent sink, which takes every template: the chat takes no per-event notification
// (task 15686), so a notification is counted on the agent sink.
func withAgentSink(cfg *contract.Config) {
	cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: "agent", URL: "http://127.0.0.1:9/hooks/faro",
		SecretFile: "/run/faro/webhook.secret"}
}

// newFixtureWith builds the fixture on a fake broker answering status, after edit changes the config, with
// agentRunRoles at fixtureCommit.
func newFixtureWith(t *testing.T, status string, edit func(*contract.Config)) *fixture {
	t.Helper()
	return newFixtureOn(t, status, skillstest.New(fixtureCommit, agentRunRoles()), edit)
}

// newFixtureOn is newFixtureWith whose engine reads its roles and agent-skills commit from roles.
func newFixtureOn(t *testing.T, status string, roles *skillstest.Roles, edit func(*contract.Config)) *fixture {
	t.Helper()
	return newFixtureDeclared(t, status, roles, edit, func(map[string][]byte) {})
}

// newFixtureDeclared is newFixtureOn on the shipped declarations as declare changes their files.
func newFixtureDeclared(
	t *testing.T, status string, roles *skillstest.Roles, edit func(*contract.Config), declare func(files map[string][]byte),
) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, dbPath: filepath.Join(dir, "faro.db"), now: instant(epoch), roles: roles}
	f.cfg = agentRunConfig(t, dir)
	edit(&f.cfg)
	f.runRoot = string(f.cfg.Server.RunRoot)
	f.db, f.peer = pool(t, f.dbPath), pool(t, f.dbPath)
	_, err := f.db.ExecContext(t.Context(), "PRAGMA journal_mode=WAL")
	must(t, err)
	must(t, store.MigrateUp(t.Context(), f.db))
	f.broker = brokertest.NewFake(broker.Status(status))
	clock := func() time.Time { return f.now }
	f.e = engine.NewWithBroker(f.db, f.cfg, f.roles, clock, nil, f.broker)
	files := shipped.Schemas(t)
	files["schemas/result.agent-run.v1.json"] = shipped.Read(t, "config/work-types/schemas/result.agent-run.v1.json")
	files["agent.run.json"] = shipped.WorkType(t, "agent.run")
	files["research.json"] = shipped.WorkType(t, "research")
	declare(files)
	decls, err := worktype.Load(files)
	must(t, err)
	var bodies []engine.WorkTypeBody
	for _, d := range decls {
		bodies = append(bodies, engine.WorkTypeBody{Ref: d.Ref, JSON: files[string(d.Ref.Name)+".json"], Schemas: d.Schemas})
	}
	must(t, f.e.ApplyConfig(t.Context(), contract.GitSHA(strings.Repeat("a", 40)), bodies))
	f.write = api.NewWriteHandler(f.e, f.cfg)
	f.read = api.NewReadHandlerWith(f.db, f.cfg, api.ReadDeps{Now: clock})
	return f
}

func pool(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func scalar[T any](t testing.TB, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	must(t, db.QueryRowContext(t.Context(), q, args...).Scan(&v))
	return v
}

// count is the number of rows q selects.
func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	return scalar[int](f.t, f.peer, "SELECT count(*) FROM ("+q+")", args...)
}

// resultSchema is a client's schema: a title and a list of tags.
func resultSchema() object {
	return object{
		"type": "object", "additionalProperties": false, "required": []any{"title", "tags"},
		"properties": object{
			"title": object{"type": "string", "x-faro-text": "line", "maxLength": 200},
			"tags":  object{"type": "array", "maxItems": 10, "items": object{"type": "string", "x-faro-text": "key"}},
		},
	}
}

// spec is an agent.run task spec of key with the client's schema and no files.
func spec(key string) object {
	return object{
		"schema": "faro.task-spec.v1", "idempotency_key": key, "title": "Name the cover frame",
		"brief_md": "Give the frame a title and up to ten tags.", "work_type": "agent.run",
		"acceptance": []any{}, "repos": []any{}, "priority_class": "p2", "tier": "S",
		"result_schema": resultSchema(),
	}
}

// file is one input file as a client sends it.
type file struct {
	name    string
	content []byte
}

func (f file) entry() object {
	return object{"name": f.name, "size_bytes": len(f.content), "sha256": digest(f.content)}
}

// withFiles is s with a manifest naming files.
func withFiles(s object, files ...file) object {
	entries := make([]any, 0, len(files))
	for _, f := range files {
		entries = append(entries, f.entry())
	}
	s["inputs"] = entries
	return s
}

// part is one multipart part: its form name, filename (none for the spec) and bytes.
type part struct {
	field, filename string
	body            io.Reader
}

func specPart(t testing.TB, s object) part {
	return part{field: "spec", body: bytes.NewReader(encoded(t, s))}
}

func inputPart(f file) part {
	return part{field: "input", filename: f.name, body: bytes.NewReader(f.content)}
}

// multipartBody streams parts as a multipart/form-data body: nothing is buffered beyond the copy buffer, so a
// generated part is never held whole.
func multipartBody(parts ...part) (io.Reader, string) {
	pr, pw := io.Pipe()
	w := multipart.NewWriter(pw)
	go func() {
		for _, p := range parts {
			h := textproto.MIMEHeader{}
			disposition := fmt.Sprintf(`form-data; name=%q`, p.field)
			if p.filename != "" {
				disposition += fmt.Sprintf(`; filename=%q`, p.filename)
				h.Set("Content-Type", "application/octet-stream")
			} else {
				h.Set("Content-Type", "application/json")
			}
			h.Set("Content-Disposition", disposition)
			dst, err := w.CreatePart(h)
			if err == nil {
				_, err = io.Copy(dst, p.body)
			}
			if err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		pw.CloseWithError(w.Close())
	}()
	return pr, w.FormDataContentType()
}

// submit posts s with files as multipart (JSON when there are none) under token, expecting status.
func (f *fixture) submit(token string, s object, status int, files ...file) object {
	f.t.Helper()
	if len(files) == 0 {
		return f.post("/v1/tasks", token, "application/json", bytes.NewReader(encoded(f.t, s)), status)
	}
	parts := []part{specPart(f.t, withFiles(s, files...))}
	for _, file := range files {
		parts = append(parts, inputPart(file))
	}
	body, contentType := multipartBody(parts...)
	return f.post("/v1/tasks", token, contentType, body, status)
}

// created submits s, expecting 201, and returns the new task.
func (f *fixture) created(token string, s object, files ...file) contract.UUID {
	f.t.Helper()
	return contract.UUID(f.submit(token, s, http.StatusCreated, files...)["task_id"].(string))
}

// post sends a write and checks its status and its answer's schema.
func (f *fixture) post(path, token, contentType string, body io.Reader, status int) object {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), http.MethodPost, path, body)
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.write.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("POST %s: %d %s, want %d", path, w.Code, w.Body, status)
	}
	schema := "faro/api-write.v1#/$defs/accepted"
	switch {
	case status >= 400:
		schema = "faro/api-write.v1#/$defs/error"
	case path == "/v1/tasks":
		schema = "faro/api-write.v1#/$defs/intake_response"
	}
	_, err := decode.Decode(schema, w.Body.Bytes())
	must(f.t, err)
	var reply object
	must(f.t, json.Unmarshal(w.Body.Bytes(), &reply))
	return reply
}

// refused checks an error answer's code and, unless prefix is empty, that some detail's path starts with it.
func refused(t testing.TB, reply object, code, prefix string) {
	t.Helper()
	want(t, "error code", reply["code"], any(code))
	if prefix == "" {
		return
	}
	for _, d := range reply["details"].([]any) {
		if strings.HasPrefix(d.(object)["path"].(string), prefix) {
			return
		}
	}
	t.Fatalf("no detail of %v is at %s", reply["details"], prefix)
}

func (f *fixture) cancel(token string, task contract.UUID, key string, status int) object {
	f.t.Helper()
	body := encoded(f.t, object{"schema": "faro.task-cancel.v1", "reason": "The client no longer needs it.", "idempotency_key": key})
	return f.post("/v1/tasks/"+string(task)+"/cancel", token, "application/json", bytes.NewReader(body), status)
}

// result reads a task's result under token, expecting status; a 200 answer must decode as task_result.
func (f *fixture) result(token, task string, status int) object {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), http.MethodGet, "/v1/tasks/"+task+"/result", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.read.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("GET result of %s: %d %s, want %d", task, w.Code, w.Body, status)
	}
	schema := "faro/api-read.v1#/$defs/task_result"
	if status != http.StatusOK {
		schema = "faro/api-write.v1#/$defs/error"
	}
	_, err := decode.DecodeReadAnswer(schema, w.Body.Bytes())
	if status != http.StatusOK {
		_, err = decode.Decode(schema, w.Body.Bytes())
	}
	must(f.t, err)
	var reply object
	must(f.t, json.Unmarshal(w.Body.Bytes(), &reply))
	return reply
}

// state is the task's state and outcome code.
func (f *fixture) state(task contract.UUID) string {
	f.t.Helper()
	return scalar[string](f.t, f.peer, "SELECT state||'/'||COALESCE(outcome_code,'-') FROM tasks WHERE id=?", task)
}

// notifications counts the send_notification rows queued for a task.
func (f *fixture) notifications(task contract.UUID) int {
	f.t.Helper()
	return f.count("SELECT 1 FROM outbox WHERE kind='send_notification' AND task_id=?", task)
}

// storedFiles lists every regular file under the run root, relative to it.
func (f *fixture) storedFiles() []string {
	f.t.Helper()
	var out []string
	must(f.t, filepath.WalkDir(f.runRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			rel, err := filepath.Rel(f.runRoot, path)
			if err != nil {
				return err
			}
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	}))
	return out
}

// nothingRecorded checks that a refused intake under key left no task, submission or file.
func (f *fixture) nothingRecorded(key string) {
	f.t.Helper()
	want(f.t, "tasks of the refused key", f.count("SELECT 1 FROM tasks WHERE idempotency_key=?", key), 0)
	want(f.t, "submissions", f.count("SELECT 1 FROM events WHERE kind='task.submitted'"), 0)
	if files := f.storedFiles(); len(files) != 0 {
		f.t.Fatalf("a refused intake left %v under the run root", files)
	}
}

// run is a claimed and started execute run: its run, start command and session.
type run struct {
	task, id, cmd contract.UUID
	session       string
}

// claim schedules, claims the task's pending start job, reconciles its capacity and, when the broker holds it,
// reports the run started, two minutes on per run.
func (f *fixture) claim(task contract.UUID) run {
	f.t.Helper()
	f.step++
	f.now = instant(epoch).Add(time.Duration(f.step) * 2 * time.Minute)
	must(f.t, f.e.Schedule(f.t.Context()))
	r := run{task: task}
	must(f.t, f.peer.QueryRowContext(f.t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM stage_runs r JOIN outbox o ON o.stage_run_id=r.id
		WHERE r.task_id=? AND r.stage='execute' AND o.kind='start_job' AND o.state='pending'`, task).Scan(&r.id, &r.cmd, &r.session))
	_, err := f.e.ClaimCommandAttempt(f.t.Context(), string(r.cmd), 0, string(stamp(f.now)))
	must(f.t, err)
	must(f.t, f.e.ReconcileCapacity(f.t.Context()))
	if scalar[string](f.t, f.peer, "SELECT COALESCE(broker_status,'-') FROM stage_runs WHERE id=?", r.id) != "held" {
		return r
	}
	start := example[contract.EventRecord](f.t, "event.stage-run-started")
	start.Ts, start.TaskID, start.StageRunID, start.CausationID = stamp(f.now), &task, &r.id, &r.cmd
	start.Payload["unit"] = "faro-R" + hexOf(r.id) + ".service"
	start.Payload["run_dir"] = "runs/" + hexOf(r.id)
	start.Payload["workspace_path"] = string(f.cfg.Server.WorkspaceRoot) + "/" + hexOf(r.id)
	start.Payload["session_id"] = r.session
	start.Payload["temp_dir"] = string(f.cfg.Server.TempRoot) + "/t" + hexOf(r.id)[:8]
	if ref := scalar[sql.NullString](f.t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", r.id); ref.Valid {
		start.Payload["broker_ref"] = json.RawMessage(ref.String)
	}
	must(f.t, f.e.Submit(f.t.Context(), start))
	want(f.t, "run state after start", scalar[string](f.t, f.peer, "SELECT state FROM stage_runs WHERE id=?", r.id), "running")
	return r
}

// ended is r's stage_run.ended of state with result or failure, one minute after its start.
func (f *fixture) ended(r run, state string, result, failure object) contract.EventRecord {
	f.t.Helper()
	f.now = f.now.Add(time.Minute)
	e := example[contract.EventRecord](f.t, "event.stage-run-ended-succeeded")
	e.TaskID, e.StageRunID, e.CausationID, e.Ts = &r.task, &r.id, &r.cmd, stamp(f.now)
	e.Payload["state"], e.Payload["result"], e.Payload["running_s"], e.Payload["transcript"] = state, result, 60, nil
	if failure != nil {
		e.Payload["failure"] = failure
	}
	i := e.Payload["invocations"].([]any)[0].(object)
	i["session_id"], i["started_at"], i["ended_at"] = r.session, string(stamp(f.now.Add(-time.Minute))), string(stamp(f.now))
	for _, stream := range []string{"stdout", "stderr"} {
		i[stream].(object)["path"] = "runs/" + hexOf(r.id) + "/inv-1." + stream
	}
	return e
}

// finish reports r ended with the envelope of status (done or declined) and output, and reconciles capacity.
func (f *fixture) finish(r run, body object) {
	f.t.Helper()
	res := object{"schema": "faro/result.agent-run.v1", "routing_key": body["status"], "body": body, "tree_sha": nil}
	must(f.t, f.e.Submit(f.t.Context(), f.ended(r, "succeeded", res, nil)))
	must(f.t, f.e.ReconcileCapacity(f.t.Context()))
}

// fail reports r failed with class; violations are its validator errors, resetsAt a limit's reset.
func (f *fixture) fail(r run, class string, resetsAt *time.Time, violations ...object) {
	f.t.Helper()
	failure := object{"class": class, "signature": digest([]byte(class)), "error_code": nil, "http_status": nil,
		"resets_at": nil, "exit_code": 1, "validator_errors": []any{}}
	if resetsAt != nil {
		failure["resets_at"], failure["error_code"], failure["http_status"] = string(stamp(*resetsAt)), "rate_limit_error", 429
	}
	if len(violations) > 0 {
		failure["validator_errors"] = violations
	}
	must(f.t, f.e.Submit(f.t.Context(), f.ended(r, "failed", nil, failure)))
	must(f.t, f.e.ReconcileCapacity(f.t.Context()))
}

func done(output object) object {
	return object{"status": "done", "summary": "Named the frame.", "output": output, "declined": nil}
}

func declined(reason string) object {
	return object{"status": "declined", "summary": "Declined.", "output": nil, "declined": object{"reason": reason}}
}

func validOutput() object {
	return object{"title": "Harbour at dusk", "tags": []any{"harbour", "dusk"}}
}
