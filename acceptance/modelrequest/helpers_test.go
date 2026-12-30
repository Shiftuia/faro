package modelrequest_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

type object = map[string]any

const (
	epoch = "2026-12-01T00:00:00.000000000Z"
	// The clients: the owner with every permission, the video studio with submit and read, and one that may
	// submit but not read.
	ownerToken  = "modelrequest-owner"
	studioToken = "modelrequest-studio"
	writerToken = "modelrequest-writer-only"
)

// The catalog's canonical ids. Opus, Sonnet and Gemini have a candidate on an enabled account; GPT-5's only
// candidate is on a disabled account; Haiku has no routing candidate (only a role default names it); gpt-oss's
// only candidate carries data_use, which a task without a repo may not use.
const (
	opusID   = "claude-opus-5-5"
	sonnetID = "claude-sonnet-5-5"
	haikuID  = "claude-haiku-5-5"
	gptID    = "gpt-5"
	ossID    = "gpt-oss-120b"
	geminiID = "gemini-3.1-pro-preview"
)

// choosable are the ids GET /v1/models lists for the fixture's config, in catalog order.
var choosable = []string{opusID, sonnetID, ossID, geminiID}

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

func hexOf(id contract.UUID) string { return strings.ReplaceAll(string(id), "-", "") }

// catalogDoc is the fixture's model catalog: each model's CLI spellings are its aliases.
func catalogDoc() contract.ModelCatalog {
	model := func(id, provider, family, label string, aliases ...contract.Key) contract.CatalogModel {
		return contract.CatalogModel{ID: contract.Key(id), Provider: contract.Key(provider), Family: contract.Key(family),
			Label: label, Aliases: aliases}
	}
	return contract.ModelCatalog{Models: []contract.CatalogModel{
		model(opusID, "anthropic", "claude", "Claude Opus 5.5", "opus"),
		model(sonnetID, "anthropic", "claude", "Claude Sonnet 5.5", "sonnet"),
		model(haikuID, "anthropic", "claude", "Claude Haiku 5.5", "haiku"),
		model(gptID, "openai", "gpt", "GPT-5", "gpt-5-codex"),
		model(ossID, "openai", "gpt", "gpt-oss 120B", "gpt-oss-120b-medium"),
		model(geminiID, "google", "gemini", "Gemini 3.1 Pro", "gemini-3.1-pro-high", "gemini-3-pro"),
	}, Prices: []contract.CatalogPrice{}}
}

func catalog(t testing.TB) pricing.Catalog {
	t.Helper()
	c, err := pricing.New(catalogDoc())
	must(t, err)
	return c
}

func account(id, cli string, enabled bool) contract.Account {
	return contract.Account{ID: contract.Key(id), CLI: contract.CLI(cli), MaxConcurrent: 1, Enabled: enabled,
		TokenFile: contract.AbsPath("/home/owner/.config/faro/accounts/" + id + ".token")}
}

func candidate(cli, model, effort string) contract.Candidate {
	return contract.Candidate{CLI: contract.CLI(cli), Model: contract.Key(model), Effort: contract.Effort(effort)}
}

// withRouting is the fixture's routing: agent.run's own row puts Opus before Gemini (as the CLIs spell them), the
// */*/* row Sonnet, GPT-5 on the disabled codex account, Gemini without effort and gpt-oss under retained data.
func withRouting(cfg *contract.Config) {
	cfg.Routing.Accounts = []contract.Account{
		account("claude-main", "subscription", true), account("google-main", "agy", true), account("openai-main", "codex", false),
		account("open-main", "opencode", true),
	}
	retains := contract.DataUseRetains
	oss := candidate("opencode", "gpt-oss-120b-medium", "medium")
	oss.DataUse = &retains
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{
		{WorkType: "agent.run", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
			candidate("subscription", "opus", "high"), candidate("agy", "gemini-3.1-pro-high", "none"),
		}},
		{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
			candidate("subscription", "sonnet", "medium"), candidate("codex", "gpt-5-codex", "high"),
			candidate("agy", "gemini-3-pro", "none"), oss,
		}},
	}
}

// accountEnabled sets the enabled flag of the account id.
func accountEnabled(cfg *contract.Config, id string, enabled bool) {
	for i := range cfg.Routing.Accounts {
		if cfg.Routing.Accounts[i].ID == contract.Key(id) {
			cfg.Routing.Accounts[i].Enabled = enabled
		}
	}
}

func client(name, token string, may ...contract.ConfigClientsElemMayElem) contract.ConfigClientsElem {
	sum := sha256.Sum256([]byte(token))
	return contract.ConfigClientsElem{Name: contract.Key(name), TokenSHA256: contract.SHA256(hex.EncodeToString(sum[:])),
		Actor: contract.Actor{Kind: "external", ID: name}, May: may}
}

// baseConfig is the example config on the fake broker with the fixture's clients, routing and server roots under dir.
func baseConfig(t *testing.T, dir string) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal(encoded(t, shipped.Instance[contract.Config](t, "config.example")), &doc))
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
		client("video-studio", studioToken, read, submit),
		client("writer-only", writerToken, submit),
	}
	cfg.Clients[0].Actor = contract.Actor{Kind: "human", ID: "reviewer"}
	cfg.Limits.ClientFailureAlertAfter = 5
	cfg.Roles.RwAllowed = append(cfg.Roles.RwAllowed, "agent-run", "critic")
	withRouting(&cfg)
	return cfg
}

// roles are agent-skills' roles: research's, agent-run with no default model and critic whose default is Haiku.
func roles() *skillstest.Roles {
	ceiling := []contract.Permission{contract.PermissionRo, contract.PermissionRw, contract.PermissionWeb}
	critic := skillstest.Bridge(ceiling, "agent.run")
	haiku := candidate("subscription", "haiku", "low")
	critic.DefaultModel = &haiku
	return skillstest.New(skillstest.Commit40('a'), skillstest.With(skillstest.Research(), map[string]contract.RoleBridge{
		"agent-run": skillstest.Bridge(ceiling, "agent.run"), "critic": critic,
	}))
}

// fixture is one database with agent.run and research applied through the writer, the catalog handed to it with
// the configuration, and its write and read handlers over one fake clock.
type fixture struct {
	t        *testing.T
	db, peer *sql.DB
	cfg      contract.Config
	models   pricing.Catalog
	bodies   []engine.WorkTypeBody
	now      time.Time
	e        *engine.Engine
	write    http.Handler
	read     http.Handler
	step     int
}

var revision = contract.GitSHA(strings.Repeat("a", 40))

func newFixture(t *testing.T) *fixture { return newFixtureWith(t, func(*contract.Config) {}) }

// newFixtureWith builds the fixture after edit changes the config; the engine takes the catalog with the
// configuration, as serve hands both over at start.
func newFixtureWith(t *testing.T, edit func(*contract.Config)) *fixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "faro.db")
	f := &fixture{t: t, now: instant(epoch), models: catalog(t)}
	f.cfg = baseConfig(t, dir)
	edit(&f.cfg)
	f.db, f.peer = pool(t, path), pool(t, path)
	_, err := f.db.ExecContext(t.Context(), "PRAGMA journal_mode=WAL")
	must(t, err)
	must(t, store.MigrateUp(t.Context(), f.db))
	clock := func() time.Time { return f.now }
	f.e = engine.NewWithBroker(f.db, f.cfg, roles(), clock, nil, brokertest.NewFake(broker.Status("held")))
	files := shipped.Schemas(t)
	files["schemas/result.agent-run.v1.json"] = shipped.Read(t, "config/work-types/schemas/result.agent-run.v1.json")
	files["agent.run.json"] = shipped.WorkType(t, "agent.run")
	files["research.json"] = shipped.WorkType(t, "research")
	decls, err := worktype.Load(files)
	must(t, err)
	for _, d := range decls {
		f.bodies = append(f.bodies, engine.WorkTypeBody{Ref: d.Ref, JSON: files[string(d.Ref.Name)+".json"], Schemas: d.Schemas})
	}
	must(t, f.e.ApplyConfig(t.Context(), revision, f.bodies))
	f.reloadWith(f.cfg, f.models)
	f.write = api.NewWriteHandler(f.e, f.cfg)
	f.read = api.NewReadHandlerWith(f.db, f.cfg, api.ReadDeps{Now: clock, Roles: roles(), Config: f.e.Config, Catalog: f.e.Catalog})
	return f
}

// reload applies the config as edit changes it, with the fixture's catalog, as a SIGHUP does.
func (f *fixture) reload(edit func(*contract.Config)) {
	f.t.Helper()
	var next contract.Config
	must(f.t, json.Unmarshal(encoded(f.t, f.cfg), &next))
	edit(&next)
	f.reloadWith(next, f.models)
}

func (f *fixture) reloadWith(cfg contract.Config, models pricing.Catalog) {
	f.t.Helper()
	_, err := f.e.Reload(f.t.Context(), cfg, models, mcp.Registry{}, revision, f.bodies)
	must(f.t, err)
	f.cfg, f.models = cfg, models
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

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	return scalar[int](f.t, f.peer, "SELECT count(*) FROM ("+q+")", args...)
}

func resultSchema() object {
	return object{
		"type": "object", "additionalProperties": false, "required": []any{"script"},
		"properties": object{"script": object{"type": "string", "x-faro-text": "line", "maxLength": 2000}},
	}
}

// spec is an agent.run task spec of key, with model as its request unless model is nil.
func spec(key string, model object) object {
	s := object{
		"schema": "faro.task-spec.v1", "idempotency_key": key, "title": "Write the episode script",
		"brief_md": "Write the narration script from the outline.", "work_type": "agent.run",
		"acceptance": []any{}, "repos": []any{}, "priority_class": "p2", "tier": "S",
		"result_schema": resultSchema(),
	}
	if model != nil {
		s["model"] = model
	}
	return s
}

// model is a model request of id, with effort when it is not empty.
func model(id, effort string) object {
	m := object{"id": id}
	if effort != "" {
		m["effort"] = effort
	}
	return m
}

// post sends a write and checks its status and its answer's schema.
func (f *fixture) post(path, token string, body any, status int) object {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), http.MethodPost, path, bytes.NewReader(encoded(f.t, body)))
	r.Header.Set("Content-Type", "application/json")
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

func (f *fixture) submit(token string, s object, status int) object {
	f.t.Helper()
	return f.post("/v1/tasks", token, s, status)
}

func (f *fixture) created(s object) contract.UUID {
	f.t.Helper()
	return contract.UUID(f.submit(studioToken, s, http.StatusCreated)["task_id"].(string))
}

// refused checks an error answer's code and returns the message of its detail at path ("" for the error's own).
func refused(t testing.TB, reply object, code, path string) string {
	t.Helper()
	want(t, "error code", reply["code"], any(code))
	if path == "" {
		return reply["message"].(string)
	}
	details, _ := reply["details"].([]any)
	for _, d := range details {
		if d := d.(object); d["path"] == path {
			return d["message"].(string)
		}
	}
	t.Fatalf("no detail of %v is at %s", reply["details"], path)
	return ""
}

// nothingRecorded checks that a refused intake under key left no task.
func (f *fixture) nothingRecorded(key string) {
	f.t.Helper()
	want(f.t, "tasks of the refused key", f.count("SELECT 1 FROM tasks WHERE idempotency_key=?", key), 0)
}

// get reads path under token, expecting status, and decodes a 200 answer as schema.
func (f *fixture) get(path, token, schema string, status int) object {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.read.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("GET %s: %d %s, want %d", path, w.Code, w.Body, status)
	}
	if status != http.StatusOK {
		schema = "faro/api-write.v1#/$defs/error"
	}
	_, err := decode.Decode(schema, w.Body.Bytes())
	if err != nil {
		f.t.Fatalf("GET %s: the answer does not decode as %s: %v\n%s", path, schema, err, w.Body)
	}
	var reply object
	must(f.t, json.Unmarshal(w.Body.Bytes(), &reply))
	return reply
}

// waits are the waits the task's result read reports to its client.
func (f *fixture) waits(task contract.UUID) []object {
	f.t.Helper()
	got := f.get("/v1/tasks/"+string(task)+"/result", studioToken, "faro/api-read.v1#/$defs/task_result", http.StatusOK)
	var out []object
	for _, w := range got["waits"].([]any) {
		out = append(out, w.(object))
	}
	return out
}

// waitOf is the task's wait of kind, failing when it has none.
func (f *fixture) waitOf(task contract.UUID, kind string) object {
	f.t.Helper()
	waits := f.waits(task)
	for _, w := range waits {
		if w["kind"] == kind {
			return w
		}
	}
	f.t.Fatalf("waits %v hold no %s", waits, kind)
	return nil
}

// tick moves the clock two minutes on and schedules.
func (f *fixture) tick() {
	f.t.Helper()
	f.step++
	f.now = instant(epoch).Add(time.Duration(f.step) * 2 * time.Minute)
	must(f.t, f.e.Schedule(f.t.Context()))
}

// run is a claimed and started execute run.
type run struct {
	task, id, cmd contract.UUID
	session       string
}

// claim schedules, claims the task's pending start job, reconciles its capacity and reports the run started.
func (f *fixture) claim(task contract.UUID) run {
	f.t.Helper()
	f.tick()
	r := run{task: task}
	must(f.t, f.peer.QueryRowContext(f.t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM stage_runs r JOIN outbox o ON o.stage_run_id=r.id
		WHERE r.task_id=? AND r.stage='execute' AND o.kind='start_job' AND o.state='pending'`, task).Scan(&r.id, &r.cmd, &r.session))
	_, err := f.e.ClaimCommandAttempt(f.t.Context(), string(r.cmd), 0, string(stamp(f.now)))
	must(f.t, err)
	must(f.t, f.e.ReconcileCapacity(f.t.Context()))
	start := shipped.Instance[contract.EventRecord](f.t, "event.stage-run-started")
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

// ended is r's stage_run.ended of state, one minute on.
func (f *fixture) ended(r run, state string) contract.EventRecord {
	f.t.Helper()
	f.now = f.now.Add(time.Minute)
	e := shipped.Instance[contract.EventRecord](f.t, "event.stage-run-ended-succeeded")
	e.TaskID, e.StageRunID, e.CausationID, e.Ts = &r.task, &r.id, &r.cmd, stamp(f.now)
	e.Payload["state"], e.Payload["result"], e.Payload["running_s"], e.Payload["transcript"] = state, nil, 60, nil
	i := e.Payload["invocations"].([]any)[0].(object)
	i["session_id"], i["started_at"], i["ended_at"] = r.session, string(stamp(f.now.Add(-time.Minute))), string(stamp(f.now))
	for _, stream := range []string{"stdout", "stderr"} {
		i[stream].(object)["path"] = "runs/" + hexOf(r.id) + "/inv-1." + stream
	}
	return e
}

// finish reports r succeeded with a done result, freeing its account.
func (f *fixture) finish(r run) {
	f.t.Helper()
	e := f.ended(r, "succeeded")
	body := object{"status": "done", "summary": "Wrote the script.", "output": object{"script": "Two boats at dusk."}, "declined": nil}
	e.Payload["result"] = object{"schema": "faro/result.agent-run.v1", "routing_key": "done", "body": body, "tree_sha": nil}
	must(f.t, f.e.Submit(f.t.Context(), e))
	must(f.t, f.e.ReconcileCapacity(f.t.Context()))
	want(f.t, "finished task", scalar[string](f.t, f.peer, "SELECT state FROM tasks WHERE id=?", r.task), "done")
}

// failLimit reports r failed on its account's limit, which resets at resetsAt, and reconciles capacity.
func (f *fixture) failLimit(r run, resetsAt time.Time) {
	f.t.Helper()
	e := f.ended(r, "failed")
	e.Payload["failure"] = object{"class": "limit", "signature": strings.Repeat("c", 64), "error_code": "rate_limit_error",
		"http_status": 429, "resets_at": string(stamp(resetsAt)), "exit_code": 1, "validator_errors": []any{}}
	must(f.t, f.e.Submit(f.t.Context(), e))
	must(f.t, f.e.ReconcileCapacity(f.t.Context()))
}

// jobRoute is the route the run's start job hands the runner: cli/model/effort.
func (f *fixture) jobRoute(r run) string {
	f.t.Helper()
	return scalar[string](f.t, f.peer, `SELECT json_extract(payload_json,'$.job.spec.agent.route.cli')||'/'||
		json_extract(payload_json,'$.job.spec.agent.route.model')||'/'||json_extract(payload_json,'$.job.spec.agent.route.effort')
		FROM outbox WHERE id=?`, r.cmd)
}

// route is the run's route as GET /v1/stage-runs/{id} serves it.
func (f *fixture) route(id contract.UUID) object {
	f.t.Helper()
	got := f.get("/v1/stage-runs/"+string(id), ownerToken, "faro/stage-run.v1", http.StatusOK)
	route, ok := got["route"].(object)
	if !ok {
		f.t.Fatalf("stage run %s has no route: %v", id, got["route"])
	}
	return route
}

// requireRoute checks a route's cli, model, effort, account, source and requested model ("" for none).
func requireRoute(t testing.TB, route object, cli, model, effort, accountID, source, requested string) {
	t.Helper()
	got := strings.Join([]string{route["cli"].(string), route["model"].(string), route["effort"].(string),
		route["account_id"].(string), route["source"].(string)}, "/")
	want(t, "route", got, strings.Join([]string{cli, model, effort, accountID, source}, "/"))
	r, present := route["requested_model"]
	switch {
	case requested == "" && present:
		t.Fatalf("a route without a request reports requested_model %v", r)
	case requested != "" && r != any(requested):
		t.Fatalf("requested_model = %v, want %s", r, requested)
	}
}

// admittedRoute is the route the task's newest stage_run.admitted recorded.
func (f *fixture) admittedRoute(task contract.UUID) object {
	f.t.Helper()
	raw := scalar[string](f.t, f.peer, `SELECT json_extract(payload_json,'$.route') FROM events
		WHERE kind='stage_run.admitted' AND task_id=? ORDER BY seq DESC LIMIT 1`, task)
	var route object
	must(f.t, json.Unmarshal([]byte(raw), &route))
	return route
}

// routedRuns counts the task's runs that have a route: admitted on some account.
func (f *fixture) routedRuns(task contract.UUID) int {
	f.t.Helper()
	return f.count("SELECT 1 FROM stage_runs WHERE task_id=? AND account_id IS NOT NULL", task)
}

// modelIDs are the ids of a model_list answer, in order.
func modelIDs(got object) []string {
	var out []string
	for _, m := range got["models"].([]any) {
		out = append(out, m.(object)["id"].(string))
	}
	return out
}

func requireIDs(t testing.TB, what string, got, expected []string) {
	t.Helper()
	if !slices.Equal(got, expected) {
		t.Fatalf("%s = %v, want %v", what, got, expected)
	}
}
