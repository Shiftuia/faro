package step12_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
	"modernc.org/sqlite"
)

type object = map[string]any

// Schema keys of the documents the read API serves.
const (
	schemaTaskList  = "faro/api-read.v1#/$defs/task_list"
	schemaTask      = "faro/api-read.v1#/$defs/task_detail"
	schemaQueue     = "faro/api-read.v1#/$defs/queue"
	schemaEvents    = "faro/api-read.v1#/$defs/events_page"
	schemaInsight   = "faro/api-read.v1#/$defs/insight"
	schemaHealth    = "faro/api-read.v1#/$defs/health"
	schemaStageRun  = "faro/stage-run.v1"
	schemaErrorBody = "faro/api-write.v1#/$defs/error"
)

func withGateActors(t *testing.T, cfg contract.Config, decision, failure []string) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal([]byte(encoded(t, cfg)), &doc))
	doc["gates"].(object)["allowed_actors"] = object{"decision": decision, "failure": failure}
	var out contract.Config
	must(t, json.Unmarshal([]byte(encoded(t, doc)), &out))
	return out
}

func brokerConfig(t *testing.T, cfg contract.Config, kind string) contract.Config {
	t.Helper()
	var doc object
	must(t, json.Unmarshal([]byte(encoded(t, cfg)), &doc))
	doc["broker"] = kind
	delete(doc, "hostres")
	var out contract.Config
	must(t, json.Unmarshal([]byte(encoded(t, doc)), &out))
	return out
}

func (f *fixture) brokerEngine(now func() time.Time, b broker.Broker) *engine.Engine {
	return engine.NewWithBroker(f.db, f.cfg, suiteRoles(), now, nil, b)
}

func (f *fixture) engine(now func() time.Time) *engine.Engine {
	return engine.New(f.db, f.cfg, suiteRoles(), now, nil)
}

func (f *fixture) writes(e *engine.Engine) http.Handler { return api.NewWriteHandler(e, f.cfg) }

// reads serves the read API on the independent peer connection, with an
// injected clock, the suite's roles and the host facts of hostFacts unless mod replaces them.
func (f *fixture) reads(now func() time.Time, mod ...func(*api.ReadDeps)) http.Handler {
	deps := api.ReadDeps{Now: now, Host: hostFacts, Roles: suiteRoles()}
	for _, m := range mod {
		m(&deps)
	}
	return api.NewReadHandlerWith(f.reader, f.cfg, deps)
}

func hostFacts(context.Context) (api.HostFacts, error) {
	version := "2.1.322"
	health := contract.HealthBrokerHealthOk
	return api.HostFacts{
		Revision: commitSHA(),
		Broker:   contract.HealthBroker{Reachable: true, Compatible: true, Health: &health, Since: epoch},
		Runners:  []contract.HealthRunnersElem{{CLI: "subscription", Version: &version, FixtureTested: true}},
		Disk:     contract.HealthDisk{RunRootFreeMiB: 1234},
		// The daemon measures its own lag; the read API passes it through.
		EngineLagMs: 7,
		// Task 22491: the configuration in force against the file last read is the daemon's own fact too.
		Config: configFacts(),
	}, nil
}

// configFacts is a daemon's config block after a reload that left a restart-only field as it runs.
func configFacts() contract.HealthConfig {
	read := contract.SHA256(strings.Repeat("b", 64))
	return contract.HealthConfig{
		LiveSHA256: contract.SHA256(strings.Repeat("a", 64)),
		LastRead: contract.HealthConfigLastRead{
			SHA256: &read, At: epoch, Outcome: contract.HealthConfigLastReadOutcomeNeedsRestart,
			RestartFields: []string{"server.unix_socket"},
		},
	}
}

func intake(t *testing.T, key string) object {
	t.Helper()
	s := example[object](t, "task-spec.research")
	s["idempotency_key"] = key
	return s
}

func cancelBody(key string) object {
	return object{"schema": "faro.task-cancel.v1", "reason": "operator request", "idempotency_key": key}
}

func post(t *testing.T, h http.Handler, path string, body object, status int) object {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(encoded(t, body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("POST %s: got %d %s, want %d", path, w.Code, w.Body, status)
	}
	var reply object
	must(t, json.Unmarshal(w.Body.Bytes(), &reply))
	return reply
}

func submit(t *testing.T, h http.Handler, key string) contract.UUID {
	t.Helper()
	return contract.UUID(post(t, h, "/v1/tasks", intake(t, key), http.StatusCreated)["task_id"].(string))
}

func cancel(t *testing.T, h http.Handler, task contract.UUID, key string) {
	t.Helper()
	post(t, h, "/v1/tasks/"+string(task)+"/cancel", cancelBody(key), http.StatusOK)
}

func getAs(t *testing.T, h http.Handler, path, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func get(t *testing.T, h http.Handler, path, cred string) *httptest.ResponseRecorder {
	t.Helper()
	if cred == "" {
		return getAs(t, h, path, "")
	}
	return getAs(t, h, path, "Bearer "+cred)
}

// numbers decodes one JSON document keeping every number's text.
func numbers(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	must(t, dec.Decode(&v))
	if dec.More() {
		t.Fatalf("trailing data after the document: %s", raw)
	}
	return v
}

// canon is one JSON document in a form that compares equal for equal values.
func canon(t *testing.T, raw []byte) string {
	t.Helper()
	return encoded(t, numbers(t, raw))
}

// read expects 200 and a body that decodes against schema.
func read(t *testing.T, h http.Handler, path, schema string) object {
	t.Helper()
	return readOK(t, get(t, h, path, token), path, schema)
}

func readOK(t *testing.T, w *httptest.ResponseRecorder, path, schema string) object {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: got %d %s", path, w.Code, w.Body)
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("GET %s: content type %q", path, got)
	}
	_, err := decode.Decode(schema, w.Body.Bytes())
	if err != nil {
		t.Fatalf("GET %s: body does not decode as %s: %v\n%s", path, schema, err, w.Body)
	}
	return numbers(t, w.Body.Bytes()).(object)
}

// refuse expects a typed error reply.
func refuse(t *testing.T, h http.Handler, path, authorization string, status int, code string) {
	t.Helper()
	wantReadError(t, getAs(t, h, path, authorization), path, status, code)
}

func wantReadError(t *testing.T, w *httptest.ResponseRecorder, path string, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("GET %s: got %d %s, want %d %s", path, w.Code, w.Body, status, code)
	}
	_, err := decode.Decode(schemaErrorBody, w.Body.Bytes())
	if err != nil {
		t.Fatalf("GET %s: error body does not decode: %v\n%s", path, err, w.Body)
	}
	want(t, numbers(t, w.Body.Bytes()).(object)["code"], any(code))
}

func list(t *testing.T, v any) []any {
	t.Helper()
	l, ok := v.([]any)
	if !ok {
		t.Fatalf("%v is not a list", v)
	}
	return l
}

func integer(t *testing.T, v any) int {
	t.Helper()
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("%v is not a number", v)
	}
	i, err := n.Int64()
	must(t, err)
	return int(i)
}

// wantCost compares an exact decimal; "" means null.
func wantCost(t *testing.T, got any, expected string) {
	t.Helper()
	if expected == "" {
		if got != nil {
			t.Fatalf("cost_usd = %v, want null", got)
		}
		return
	}
	n, ok := got.(json.Number)
	if !ok {
		t.Fatalf("cost_usd = %v, want %s", got, expected)
	}
	g, ok1 := new(big.Rat).SetString(string(n))
	w, ok2 := new(big.Rat).SetString(expected)
	if !ok1 || !ok2 || g.Cmp(w) != 0 {
		t.Fatalf("cost_usd = %s, want exactly %s", n, expected)
	}
}

func rowsOf(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), q, args...)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		must(t, rows.Scan(&s))
		out = append(out, s)
	}
	must(t, rows.Err())
	return out
}

func total(t *testing.T, f *fixture, table string) int {
	t.Helper()
	return scalar[int](t, f.peer, "SELECT count(*) FROM "+table)
}

// Join the intake, claim, and admission through their durable identities.
func claimedJob(t *testing.T, f *fixture, task contract.UUID) (run, cmd contract.UUID, session string) {
	t.Helper()
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM events claim JOIN events created ON created.causation_id=claim.id JOIN stage_runs r ON created.stage_run_id=r.id
		JOIN events admit ON admit.stage_run_id=r.id JOIN outbox o ON o.caused_by_event=admit.id
		WHERE claim.kind='task.claimed' AND claim.task_id=? AND created.kind='stage_run.created'
		AND r.stage='execute' AND r.state='starting' AND admit.kind='stage_run.admitted' AND o.kind='start_job'`, task).Scan(&run, &cmd, &session))
	return run, cmd, session
}

func startedReport(t *testing.T, f *fixture, taskID, runID, commandID contract.UUID, session string) contract.EventRecord {
	t.Helper()
	r := example[contract.EventRecord](t, "event.stage-run-started")
	r.Ts = epoch
	r.TaskID, r.StageRunID, r.CausationID = &taskID, &runID, &commandID
	hexRun := strings.ReplaceAll(string(runID), "-", "")
	r.Payload["unit"] = "faro-R" + hexRun + ".service"
	r.Payload["run_dir"] = "runs/" + hexRun
	r.Payload["temp_dir"] = "/var/tmp/faro/t" + hexRun // stage_runs.temp_dir is unique: one per run, like run_dir
	r.Payload["workspace_path"] = string(f.cfg.Server.WorkspaceRoot) + "/" + hexRun
	r.Payload["session_id"] = session
	ref := scalar[sql.NullString](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", runID)
	if ref.Valid {
		r.Payload["broker_ref"] = json.RawMessage(ref.String)
	}
	return r
}

// limitEnd is a failed end report whose limit failure resets at resetsAt.
func limitEnd(t *testing.T, task, run, cmd contract.UUID, session, resetsAt string) contract.EventRecord {
	t.Helper()
	r := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	r.TaskID, r.StageRunID, r.CausationID = &task, &run, &cmd
	r.Ts = minute
	r.Payload["running_s"] = 60
	i := r.Payload["invocations"].([]any)[0].(object)
	i["session_id"], i["started_at"], i["ended_at"] = session, epoch, minute
	for _, stream := range []string{"stdout", "stderr"} {
		i[stream].(object)["path"] = "runs/" + strings.ReplaceAll(string(run), "-", "") + "/inv-1." + stream
	}
	r.Payload["transcript"] = nil
	r.Payload["state"], r.Payload["result"] = "failed", nil
	failure := example[contract.EventRecord](t, "event.stage-run-ended-failed-limit").Payload["failure"].(object)
	failure["resets_at"] = resetsAt
	r.Payload["failure"] = failure
	return r
}

func operatorSwitch(t *testing.T, db sqlWriter, n int, kind string, value int, ts string, expires any) {
	t.Helper()
	p := object{"kind": kind, "value": value, "cause": "operator", "reason": "capacity change", "expires_at": expires, "expires_set_seq": nil, "switch_id": id(n)}
	write(t, db, `INSERT INTO events(id,kind,ts,actor_kind,actor_id,idempotency_key,payload_json) VALUES(?,'switch.set',?,'human','reviewer',?,?)`, id(n+1000), ts, id(n), encoded(t, p))
	write(t, db, "UPDATE switches SET superseded_at=? WHERE kind=? AND superseded_at IS NULL", ts, kind)
	write(t, db, `INSERT INTO switches(id,kind,value_int,cause,actor_kind,actor_id,reason,created_at,expires_at,set_event_id)
 VALUES(?,?,?,'operator','human','reviewer','capacity change',?,?,?)`, id(n), kind, value, ts, expires, id(n+1000))
}

// invSeed is one stored invocation; cost is a string or nil, reasoning an int or nil.
type invSeed struct {
	cost      any
	reasoning any
	partial   bool
	// model is the model the CLI reported, a string or nil; started is its
	// start where it is not epoch.
	model   any
	started string
}

// runSeed is one stored stage run with its invocations. A terminal run gets a
// route and, when it succeeded, a typed result.
type runSeed struct {
	n, task, attempt int
	stage, state     string
	failure          string
	runningS         int
	ended            string
	retry            *contract.Timestamp
	invs             []invSeed
	// routed gives a live run its resolved route; terminal runs always have one.
	routed  bool
	started string
	// kind is the stage's kind where it differs from its id.
	kind string
	// cli, model and account replace the route's subscription, pinned-model
	// and primary-account where set.
	cli, model, account string
}

func (f *fixture) seedRun(t *testing.T, s runSeed) {
	t.Helper()
	kind := s.kind
	if kind == "" {
		kind = s.stage
	}
	seq := createdAs(t, f.db, s.task, s.n, s.stage, kind, s.attempt, s.retry)
	terminal := s.ended != ""
	var failure, signature, result, schema, routing, cause, cli, model, effort, source, account any
	switch s.state {
	case "failed":
		failure, signature = s.failure, strings.Repeat("b", 64)
	case "stopped":
		cause = "cancel"
	case "succeeded":
		if kind == "deliver" {
			result, schema, routing = encoded(t, example[map[string]any](t, "delivery.delivered")), "faro/delivery.v2", "delivered"
		} else {
			result, schema, routing = encoded(t, shipped.ResearchDone[map[string]any](t)), "faro/result.research.v2", "done"
		}
	}
	if terminal || s.routed {
		cli, model, effort, source, account = "subscription", "pinned-model", "high", "routing_table", "primary-account"
		if s.cli != "" {
			cli = s.cli
		}
		if s.model != "" {
			model = s.model
		}
		if s.account != "" {
			account = s.account
		}
	}
	var started any
	if s.started != "" {
		started = s.started
	}
	var retry any
	if s.retry != nil {
		retry = string(*s.retry)
	}
	var ended any
	if terminal {
		ended = s.ended
	}
	write(t, f.db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,retry_after,started_at,ended_at,failure_class,failure_signature,
 stop_cause,result_json,result_schema,routing_key,resolved_cli,resolved_model,resolved_effort,route_source,account_id,running_s)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id(s.n), id(s.task), s.stage, kind, s.attempt, seq, s.state, epoch, retry, started, ended, failure, signature,
		cause, result, schema, routing, cli, model, effort, source, account, s.runningS)
	if kind == "check" && !terminal && s.state != "waiting" {
		checkStarted(t, f.db, s.task, s.n, s.stage)
	}
	hash := strings.Repeat("a", 64)
	for i, inv := range s.invs {
		kind := "initial"
		if i > 0 {
			kind = "repair"
		}
		started := epoch
		if inv.started != "" {
			started = inv.started
		}
		write(t, f.db, `INSERT INTO invocations(stage_run_id,n,kind,started_at,ended_at,terminal_event,model_reported,input_tokens,output_tokens,
 cache_read_tokens,cache_write_tokens,reasoning_tokens,cost_usd,usage_partial,stdout_sha256,stdout_bytes,stderr_sha256,stderr_bytes,event_id)
 VALUES(?,?,?,?,?,1,?,10,5,2,1,?,?,?,?,0,?,0,?)`,
			id(s.n), i+1, kind, started, started, inv.model, inv.reasoning, inv.cost, inv.partial, hash, hash, id(1))
	}
}

// costTask seeds a running task whose failed attempts carry the given
// invocations, followed by one waiting retry. It returns the run ids in attempt order.
func (f *fixture) costTask(t *testing.T, n int, runningS []int, runs ...[]invSeed) (contract.UUID, []contract.UUID) {
	t.Helper()
	f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
	var ids []contract.UUID
	for i, invs := range runs {
		f.seedRun(t, runSeed{n: n*10 + i, task: n, attempt: i + 1, stage: "execute", state: "failed", failure: "transient",
			runningS: runningS[i], ended: epoch, invs: invs})
		ids = append(ids, contract.UUID(id(n*10+i)))
	}
	last := n*10 + len(runs)
	next := runSeed{n: last, task: n, attempt: len(runs) + 1, stage: "execute", state: "waiting"}
	if len(runs) > 0 {
		due := contract.Timestamp(minute)
		next.retry = &due
	}
	f.seedRun(t, next)
	return contract.UUID(id(n)), append(ids, contract.UUID(id(last)))
}

func costs(values ...any) []invSeed {
	var out []invSeed
	for _, v := range values {
		out = append(out, invSeed{cost: v})
	}
	return out
}

func find(t *testing.T, items any, key, value string) object {
	t.Helper()
	for _, it := range list(t, items) {
		if o := it.(object); o[key] == any(value) {
			return o
		}
	}
	t.Fatalf("no item with %s=%s in %v", key, value, items)
	return nil
}

func at(s string) func() time.Time { return func() time.Time { return instant(s) } }

// plus returns epoch advanced by d in the stored form.
func plus(d time.Duration) string {
	return instant(epoch).Add(d).Format("2006-01-02T15:04:05.000000000Z")
}

func capacity(t *testing.T, f *fixture, run contract.UUID) string {
	t.Helper()
	return scalar[string](t, f.peer, "SELECT COALESCE(broker_status,'-') FROM stage_runs WHERE id=?", run)
}

// seedTask inserts a task with one terminal run per attempt.
func (f *fixture) finished(t *testing.T, n int, stage, state, failure string, runningS int, ended string, invs ...invSeed) {
	t.Helper()
	f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
	f.seedRun(t, runSeed{n: n * 10, task: n, attempt: 1, stage: stage, state: state, failure: failure,
		runningS: runningS, ended: ended, invs: invs})
}

// countBegins counts the transactions begun on the pool's connection.
func countBegins(t *testing.T, db *sql.DB) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	conn, err := db.Conn(t.Context())
	must(t, err)
	defer func() { _ = conn.Close() }()
	must(t, conn.Raw(func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, arg1, _, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthTransaction && strings.EqualFold(arg1, "BEGIN") {
				n.Add(1)
			}
			return sqlite.AuthorizerOK
		})
	}))
	return &n
}
