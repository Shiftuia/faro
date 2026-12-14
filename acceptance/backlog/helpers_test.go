package backlog_test

import (
	"bytes"
	"context"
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

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/cli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

type object = map[string]any

const (
	epoch     = "2026-11-26T00:00:00.000000000Z"
	minute    = "2026-11-26T00:01:00.000000000Z"
	token     = "local-backlog-operator"
	readToken = "local-backlog-reader"

	schemaTaskList = "faro/api-read.v1#/$defs/task_list"
	schemaTask     = "faro/api-read.v1#/$defs/task_detail"
	schemaAccepted = "faro/api-write.v1#/$defs/accepted"
	schemaIntake   = "faro/api-write.v1#/$defs/intake_response"
	schemaError    = "faro/api-write.v1#/$defs/error"

	day = 24 * time.Hour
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

// plus is epoch advanced by d, in the stored form.
func plus(d time.Duration) string {
	return instant(epoch).Add(d).Format("2006-01-02T15:04:05.000000000Z")
}

func at(s string) func() time.Time { return func() time.Time { return instant(s) } }

func encoded(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return string(b)
}

func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }

func digest(s string) contract.SHA256 {
	return contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(s))))
}

type sqlWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func write(t *testing.T, db sqlWriter, q string, args ...any) sql.Result {
	t.Helper()
	r, err := db.ExecContext(t.Context(), q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return r
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	must(t, db.QueryRowContext(t.Context(), q, args...).Scan(&v))
	return v
}

func pool(t *testing.T, path, pragmas string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)"+pragmas)
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// fixture is a migrated database with the given declarations applied, the
// writer's pool, an independent peer and a query-only pool for the reads.
type fixture struct {
	db, peer, reader *sql.DB
	cfg              contract.Config
	types            map[contract.Key]worktype.Declaration
}

// setup applies research alone; setupWith applies the given declaration files.
func setup(t *testing.T) *fixture { return setupWith(t, shipped.WorkTypes(t)) }

func setupWith(t *testing.T, files map[string][]byte) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "faro.db")
	f := &fixture{db: pool(t, path, ""), peer: pool(t, path, ""), reader: pool(t, path, "&_pragma=query_only(1)")}
	write(t, f.db, "PRAGMA journal_mode=WAL")
	must(t, store.MigrateUp(t.Context(), f.db))
	shipped.SeedVocabulary(t, f.db)
	cfg := example[contract.Config](t, "config.example")
	var doc object
	must(t, json.Unmarshal([]byte(encoded(t, cfg)), &doc))
	doc["gates"].(object)["allowed_actors"] = object{"decision": []string{"reviewer"}, "failure": []string{"reviewer"}}
	must(t, json.Unmarshal([]byte(encoded(t, doc)), &f.cfg))
	f.cfg.WorkTypesDir = contract.AbsPath(filepath.Join(t.TempDir(), "declarations"))
	must(t, os.Mkdir(string(f.cfg.WorkTypesDir), 0o700))
	shipped.WriteWorkTypes(t, string(f.cfg.WorkTypesDir), shipped.WithSchemas(t, files))
	f.cfg.Clients[0].TokenSHA256 = digest(token)
	f.cfg.Clients[0].Actor = contract.Actor{Kind: "human", ID: "reviewer"}
	reader := f.cfg.Clients[0]
	reader.Name, reader.TokenSHA256 = "reader", digest(readToken)
	reader.May = []contract.ConfigClientsElemMayElem{contract.ConfigClientsElemMayElemRead}
	f.cfg.Clients = append(f.cfg.Clients, reader)
	f.cfg.Routing.Accounts[0].MaxConcurrent = 1
	f.types = map[contract.Key]worktype.Declaration{}
	f.apply(t, 1, files)
	return f
}

// apply records a config.applied event, id(n), whose declarations are files,
// pinning each one not pinned yet: the "current config" intake and release read.
func (f *fixture) apply(t *testing.T, n int, files map[string][]byte) map[contract.Key]worktype.Declaration {
	t.Helper()
	ds, err := worktype.Load(shipped.WithSchemas(t, files))
	must(t, err)
	refs := []contract.WorkTypeRef{}
	applied := map[contract.Key]worktype.Declaration{}
	for _, d := range ds {
		refs = append(refs, d.Ref)
		applied[d.Ref.Name] = d
	}
	payload := example[contract.EventRecord](t, "event.config-applied").Payload
	payload["work_types"], payload["config"], payload["config_sha256"] = refs, f.cfg, digest(encoded(t, f.cfg))
	write(t, f.db, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'config.applied','system','engine',?)",
		id(n), epoch, encoded(t, payload))
	for _, d := range ds {
		write(t, f.db, "INSERT INTO work_types VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING",
			d.Ref.SHA256, d.Ref.Name, d.Ref.Version, encoded(t, d.Decl), id(n))
		if _, seen := f.types[d.Ref.Name]; !seen {
			f.types[d.Ref.Name] = d
		}
	}
	return applied
}

func (f *fixture) engine(now func() time.Time) *engine.Engine {
	return engine.New(f.db, f.cfg, skillstest.Pinned(skillstest.Commit40('a')), now, nil)
}

func (f *fixture) writes(e *engine.Engine) http.Handler { return api.NewWriteHandler(e, f.cfg) }

func (f *fixture) reads(now func() time.Time) http.Handler {
	return api.NewReadHandlerWith(f.reader, f.cfg, api.ReadDeps{Now: now, Host: hostFacts})
}

func hostFacts(context.Context) (api.HostFacts, error) {
	version := "2.1.322"
	health := contract.HealthBrokerHealthOk
	read := contract.SHA256(strings.Repeat("d", 64))
	return api.HostFacts{
		Revision: contract.GitSHA(strings.Repeat("a", 40)),
		Broker:   contract.HealthBroker{Reachable: true, Compatible: true, Health: &health, Since: epoch},
		Runners:  []contract.HealthRunnersElem{{CLI: "subscription", Version: &version, FixtureTested: true}},
		Disk:     contract.HealthDisk{RunRootFreeMiB: 1234},
		Config: contract.HealthConfig{
			LiveSHA256: contract.SHA256(strings.Repeat("c", 64)),
			LastRead: contract.HealthConfigLastRead{
				SHA256: &read, At: epoch, Outcome: contract.HealthConfigLastReadOutcomeStarted, RestartFields: []string{},
			},
		},
	}, nil
}

// both serves reads on GET and writes otherwise, as the daemon's one listener does.
type both struct{ reads, writes http.Handler }

func (b both) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		b.reads.ServeHTTP(w, r)
		return
	}
	b.writes.ServeHTTP(w, r)
}

func send(t *testing.T, h http.Handler, method, path, tok string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		reader = strings.NewReader(encoded(t, body))
	} else {
		reader = strings.NewReader("")
	}
	r := httptest.NewRequestWithContext(t.Context(), method, path, reader)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// post expects status and returns the decoded answer.
func post(t *testing.T, h http.Handler, path string, body object, status int) object {
	t.Helper()
	w := send(t, h, http.MethodPost, path, token, body)
	if w.Code != status {
		t.Fatalf("POST %s: got %d %s, want %d", path, w.Code, w.Body, status)
	}
	return numbers(t, w.Body.Bytes()).(object)
}

// accepted expects a 200 accepted answer.
func accepted(t *testing.T, h http.Handler, path string, body object) object {
	t.Helper()
	w := send(t, h, http.MethodPost, path, token, body)
	if w.Code != http.StatusOK {
		t.Fatalf("POST %s: got %d %s, want 200", path, w.Code, w.Body)
	}
	_, err := decode.Decode(schemaAccepted, w.Body.Bytes())
	must(t, err)
	return numbers(t, w.Body.Bytes()).(object)
}

// refused expects a typed error answer with status and code.
func refused(t *testing.T, w *httptest.ResponseRecorder, what string, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("%s: got %d %s, want %d %s", what, w.Code, w.Body, status, code)
	}
	_, err := decode.Decode(schemaError, w.Body.Bytes())
	if err != nil {
		t.Fatalf("%s: error body does not decode: %v\n%s", what, err, w.Body)
	}
	want(t, numbers(t, w.Body.Bytes()).(object)["code"], any(code))
}

func numbers(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	must(t, dec.Decode(&v))
	return v
}

func canon(t *testing.T, raw []byte) string { return encoded(t, numbers(t, raw)) }

// read expects 200 and a body that decodes against schema.
func read(t *testing.T, h http.Handler, path, schema string) object {
	t.Helper()
	w := send(t, h, http.MethodGet, path, token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: got %d %s", path, w.Code, w.Body)
	}
	if _, err := decode.Decode(schema, w.Body.Bytes()); err != nil {
		t.Fatalf("GET %s: body does not decode as %s: %v\n%s", path, schema, err, w.Body)
	}
	return numbers(t, w.Body.Bytes()).(object)
}

// items lists the summaries of one task_list page.
func items(t *testing.T, page object) []object {
	t.Helper()
	var out []object
	for _, it := range page["items"].([]any) {
		out = append(out, it.(object))
	}
	return out
}

// ids lists the task ids of one task_list page in its order.
func ids(t *testing.T, page object) []string {
	t.Helper()
	var out []string
	for _, it := range items(t, page) {
		out = append(out, it["id"].(string))
	}
	return out
}

func strs(v any) []string {
	out := []string{}
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

// spec is the shipped research intake under key, edited by edit.
func spec(t *testing.T, key string, edit func(object)) object {
	t.Helper()
	s := example[object](t, "task-spec.research")
	s["idempotency_key"] = key
	if edit != nil {
		edit(s)
	}
	return s
}

func held(s object) { s["release"] = false }

// intake posts a spec and returns the new task's id.
func intake(t *testing.T, h http.Handler, s object) string {
	t.Helper()
	w := send(t, h, http.MethodPost, "/v1/tasks", token, s)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /v1/tasks: got %d %s, want 201", w.Code, w.Body)
	}
	_, err := decode.Decode(schemaIntake, w.Body.Bytes())
	must(t, err)
	return numbers(t, w.Body.Bytes()).(object)["task_id"].(string)
}

func key(s string) object { return object{"idempotency_key": s} }

func with(base object, schema string, extra object) object {
	out := object{"schema": schema}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func releaseBody(k string) object { return with(key(k), "faro.task-release.v1", nil) }
func archiveBody(k string) object { return with(key(k), "faro.task-archive.v1", nil) }
func cancelBody(k string) object {
	return with(key(k), "faro.task-cancel.v1", object{"reason": "operator request"})
}
func pauseBody(k string, value int) object {
	return with(key(k), "faro.switch-set.v1", object{"kind": "pause", "value": value, "reason": "maintenance", "expires_at": nil})
}
func priorityBody(k, class string) object {
	return with(key(k), "faro.task-priority.v1", object{"priority_class": class})
}
func labelsBody(k string, add, remove []string) object {
	return with(key(k), "faro.task-labels.v1", object{"add": add, "remove": remove})
}

// stateOf is a task's stored state.
func (f *fixture) stateOf(t *testing.T, task string) string {
	t.Helper()
	return scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task)
}

// changes lists a task's task.state_changed payloads as from>to:cause, in seq order.
func (f *fixture) changes(t *testing.T, task string) []string {
	t.Helper()
	rows, err := f.peer.QueryContext(t.Context(),
		"SELECT payload_json FROM events WHERE kind='task.state_changed' AND task_id=? ORDER BY seq", task)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var raw string
		must(t, rows.Scan(&raw))
		var p struct {
			From  *string `json:"from"`
			To    string  `json:"to"`
			Cause string  `json:"cause"`
		}
		must(t, json.Unmarshal([]byte(raw), &p))
		from := "null"
		if p.From != nil {
			from = *p.From
		}
		out = append(out, from+">"+p.To+":"+p.Cause)
	}
	must(t, rows.Err())
	return out
}

// loopback carries the CLI's requests to a handler in this process and records them.
type loopback struct {
	h    http.Handler
	seen []*http.Request
}

func (l *loopback) RoundTrip(r *http.Request) (*http.Response, error) {
	l.seen = append(l.seen, r)
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, r)
	return w.Result(), nil
}

// run calls the CLI entry point and returns its exit status and both streams.
func run(t *testing.T, l *loopback, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	status := cli.Run(t.Context(), args, cli.Env{
		Stdout: &out, Stderr: &errOut, Base: "http://faro.invalid:8740", Token: token, Transport: l,
	})
	return status, out.String(), errOut.String()
}

// ok runs a command that must succeed silently on stderr and returns stdout.
func ok(t *testing.T, l *loopback, args ...string) string {
	t.Helper()
	status, out, errOut := run(t, l, args...)
	if status != 0 || errOut != "" {
		t.Fatalf("faro %q: exit %d, stderr %q", args, status, errOut)
	}
	return out
}
