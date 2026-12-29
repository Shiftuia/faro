package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/ui"
	"github.com/Shiftuia/faro/worktype"
	"modernc.org/sqlite"
)

// The seeded history, sized on a long-lived host: a task's seq is its submit event's seq, so a six-digit seq
// measures the event log, not the task count.
const (
	benchTasks       = 6000
	benchRuns        = 15000
	benchInvocations = 25000
	benchEvents      = 115000
	benchBacklog     = 300
	benchRunning     = 10
	benchSpecBytes   = 15000
	benchToken       = "bench"
	benchStamp       = "2006-01-02T15:04:05.000000000Z"
)

var (
	benchNow      = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	benchHash     = strings.Repeat("b", 64)
	benchAccounts = []string{"primary-account", "second", "third", "fourth", "fifth", "idle"}
)

// BenchmarkScreenReads reports, for every read of the owner's screen and task page, the latency percentiles, the
// answer's size and the database pages it reads. It is not part of the check: run it with a small -benchtime.
func BenchmarkScreenReads(b *testing.B) {
	f := seedBench(b)
	reads := api.NewReadHandlerWith(f.reader, f.cfg, api.ReadDeps{Now: func() time.Time { return benchNow }, Host: benchHost})
	screen := ui.New(reads)
	for _, c := range []struct {
		name, path string
		h          http.Handler
	}{
		{"queue", "/v1/queue", reads},
		{"quota", "/v1/quota", reads},
		{"health", "/v1/health", reads},
		{"running", "/v1/tasks?state=running&limit=100", reads},
		{"blocked", "/v1/tasks?state=blocked&limit=100", reads},
		{"done", "/v1/tasks?state=done&limit=100", reads},
		{"cancelled", "/v1/tasks?state=cancelled&limit=100", reads},
		{"backlog", "/v1/tasks?state=backlog&limit=500", reads},
		{"all", "/v1/tasks", reads},
		// A word every brief has, and one only a single title has: the text filter's best and worst case.
		{"text-common", "/v1/tasks?text=brief+line", reads},
		{"text-rare", "/v1/tasks?text=task+17", reads},
		{"nodes", "/v1/nodes", reads},
		{"task", "/v1/tasks/" + f.task, reads},
		{"ui-live", "/ui/live", screen},
	} {
		b.Run(c.name, func(b *testing.B) { f.measure(b, c.h, c.path) })
	}
}

type benchFixture struct {
	reader *sql.DB
	cfg    contract.Config
	// task is a finished task with several runs, the one a task page reads.
	task string
}

func (f benchFixture) measure(b *testing.B, h http.Handler, path string) {
	var took []time.Duration
	var size, pages int
	for b.Loop() {
		f.pages(b)
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+benchToken)
		rec := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(rec, req)
		took = append(took, time.Since(start))
		pages, size = f.pages(b), rec.Body.Len()
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "a format this page does not know") {
			b.Fatalf("GET %s: %d %.600s", path, rec.Code, rec.Body.String())
		}
	}
	slices.Sort(took)
	ms := func(percent int) float64 {
		return float64(took[(len(took)*percent+99)/100-1].Microseconds()) / 1000
	}
	b.ReportMetric(ms(50), "p50-ms")
	b.ReportMetric(ms(95), "p95-ms")
	b.ReportMetric(float64(size), "bytes")
	b.ReportMetric(float64(pages), "pages")
	b.ReportMetric(0, "ns/op")
}

// pages returns and resets the reader's page accesses, hits and misses both.
func (f benchFixture) pages(tb testing.TB) int {
	tb.Helper()
	conn, err := f.reader.Conn(tb.Context())
	benchMust(tb, err)
	defer func() { _ = conn.Close() }()
	total := 0
	benchMust(tb, conn.Raw(func(raw any) error {
		for _, op := range []sqlite.DBStatusOp{sqlite.DBStatusCacheHit, sqlite.DBStatusCacheMiss} {
			n, _, err := raw.(sqlite.DBStatus).Status(op, true)
			if err != nil {
				return err
			}
			total += n
		}
		return nil
	}))
	return total
}

func benchMust(tb testing.TB, err error) {
	tb.Helper()
	if err != nil {
		tb.Fatal(err)
	}
}

func benchJSON(tb testing.TB, v any) string {
	tb.Helper()
	raw, err := json.Marshal(v)
	benchMust(tb, err)
	return string(raw)
}

// benchExample decodes a contract example's instance.
func benchExample[T any](tb testing.TB, name string) T {
	tb.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", name+".json"))
	benchMust(tb, err)
	var doc struct{ Instance T }
	benchMust(tb, json.Unmarshal(raw, &doc))
	return doc.Instance
}

func benchHost(context.Context) (api.HostFacts, error) {
	health := contract.HealthBrokerHealthOk
	sum := contract.SHA256(strings.Repeat("a", 64))
	since := contract.Timestamp(benchNow.Format(benchStamp))
	return api.HostFacts{
		Revision: contract.GitSHA(strings.Repeat("a", 40)),
		Broker:   contract.HealthBroker{Reachable: true, Compatible: true, Health: &health, Since: since},
		Runners:  []contract.HealthRunnersElem{},
		Config: contract.HealthConfig{LiveSHA256: sum, LastRead: contract.HealthConfigLastRead{
			SHA256: &sum, At: since, Outcome: contract.HealthConfigLastReadOutcomeStarted, RestartFields: []string{},
		}},
	}, nil
}

func benchConfig(tb testing.TB) contract.Config {
	tb.Helper()
	cfg := benchExample[contract.Config](tb, "config.example")
	cfg.Clients[0].TokenSHA256 = contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(benchToken))))
	cfg.Nodes = []contract.NodeRow{{ID: "mini", Ssh: "mini", CPUTokens: 8, MemMiB: 18432}}
	base := cfg.Routing.Accounts[0]
	cfg.Routing.Accounts = nil
	for _, a := range benchAccounts {
		base.ID = contract.Key(a)
		cfg.Routing.Accounts = append(cfg.Routing.Accounts, base)
	}
	return cfg
}

// benchSeeder writes the history in one transaction, with ids counted up so two runs seed the same database.
type benchSeeder struct {
	tb                       testing.TB
	tx                       *sql.Tx
	seq, runs, invs, command int
	research                 contract.WorkTypeRef
	spec                     contract.TaskSpec
	configEvent, imported    string
}

func seedBench(tb testing.TB) benchFixture {
	tb.Helper()
	ctx := tb.Context()
	path := filepath.Join(tb.TempDir(), "faro.db")
	db, err := store.OpenWriter(ctx, path)
	benchMust(tb, err)
	tb.Cleanup(func() { _ = db.Close() })
	benchMust(tb, store.MigrateUp(ctx, db))
	cfg := benchConfig(tb)
	tx, err := db.BeginTx(ctx, nil)
	benchMust(tb, err)
	defer func() { _ = tx.Rollback() }()

	s := &benchSeeder{tb: tb, tx: tx}
	s.vocabulary()
	s.declarations(cfg)
	s.spec = benchExample[contract.TaskSpec](tb, "task-spec.research")
	s.spec.BriefMD = strings.Repeat("a brief line ", benchSpecBytes/13)
	s.imported = benchJSON(tb, benchExample[map[string]any](tb, "event.broker-event-imported")["payload"])
	f := benchFixture{cfg: cfg}
	for i := range benchTasks {
		if id := s.task(i); benchState(i) == "done" {
			f.task = id
		}
	}
	s.quota()
	benchMust(tb, tx.Commit())

	f.reader, err = store.OpenReader(ctx, path)
	benchMust(tb, err)
	// One connection, so the page counters see every read.
	f.reader.SetMaxOpenConns(1)
	tb.Cleanup(func() { _ = f.reader.Close() })
	tb.Logf("rows: events %d, tasks %d, stage_runs %d, invocations %d", s.seq, benchTasks, s.runs, s.invs)
	return f
}

func (s *benchSeeder) exec(q string, args ...any) {
	s.tb.Helper()
	if _, err := s.tx.ExecContext(s.tb.Context(), q, args...); err != nil {
		s.tb.Fatalf("seed %.80s: %v", q, err)
	}
}

// benchID is a fixed UUIDv7-shaped id of the n-th row of a class.
func benchID(class, n int) string { return fmt.Sprintf("%08x-0000-7000-8000-%012x", class, n) }

const (
	benchTaskID = iota + 1
	benchEventID
	benchRunID
	benchCommandID
	benchGateID
)

func (s *benchSeeder) vocabulary() {
	for table, values := range map[string][]string{
		"ref_event_kinds": {"config.applied", "task.submitted", "stage_run.created", "stage_run.capacity_observed",
			"command.finished", "event.rejected", "broker.event_imported"},
		"ref_stage_kinds": {"execute"}, "ref_clis": {"subscription"}, "ref_efforts": {"high"},
		"ref_failure_classes": {"transient"}, "ref_outcome_codes": {"delivered", "cancelled"},
	} {
		for _, v := range values {
			s.exec("INSERT INTO "+table+" VALUES (?, 'fixture', 1)", v)
		}
	}
	schemas, err := filepath.Glob(filepath.Join("..", "..", "config", "work-types", "schemas", "*.json"))
	benchMust(s.tb, err)
	for _, file := range schemas {
		raw, err := os.ReadFile(file)
		benchMust(s.tb, err)
		canonical, err := worktype.CanonicalJSON(raw)
		benchMust(s.tb, err)
		s.exec("INSERT INTO result_schemas VALUES (?, ?, ?, 'fixture', 1)",
			"faro/"+strings.TrimSuffix(filepath.Base(file), ".json"), fmt.Sprintf("%x", sha256.Sum256(canonical)), string(raw))
	}
	s.exec("INSERT INTO result_routing_keys VALUES ('faro/result.research.v2', 'done')")
}

// declarations applies every shipped work type, as the daemon's config.applied does.
func (s *benchSeeder) declarations(cfg contract.Config) {
	root := os.DirFS(filepath.Join("..", "..", "config", "work-types"))
	files := map[string][]byte{}
	benchMust(s.tb, fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files[path], err = fs.ReadFile(root, path)
		return err
	}))
	decls, err := worktype.Load(files)
	benchMust(s.tb, err)
	var refs []contract.WorkTypeRef
	for _, d := range decls {
		refs = append(refs, d.Ref)
		if d.Ref.Name == "research" {
			s.research = d.Ref
		}
	}
	applied := benchExample[map[string]any](s.tb, "event.config-applied")["payload"].(map[string]any)
	applied["work_types"], applied["config"] = refs, cfg
	s.configEvent, _ = s.event("config.applied", nil, nil, nil, "", benchJSON(s.tb, applied))
	for _, d := range decls {
		s.exec("INSERT INTO work_types VALUES (?, ?, ?, ?, ?)", d.Ref.SHA256, d.Ref.Name, d.Ref.Version,
			benchJSON(s.tb, d.Decl), s.configEvent)
	}
}

// benchTime spreads the log over the last 60 days.
func benchTime(seq int) string {
	age := time.Duration(benchEvents-seq) * (60 * 24 * time.Hour / benchEvents)
	return benchNow.Add(-max(age, time.Second)).Format(benchStamp)
}

func (s *benchSeeder) event(kind string, task, run, causation any, causationKind, payload string) (string, int) {
	s.seq++
	id := benchID(benchEventID, s.seq)
	var ck, attempt any
	if causationKind != "" {
		ck = causationKind
	}
	if causationKind == "command" {
		attempt = 1
	}
	s.exec(`INSERT INTO events (seq, id, ts, kind, task_id, stage_run_id, actor_kind, actor_id, causation_id, causation_kind,
		causation_attempt, payload_json) VALUES (?, ?, ?, ?, ?, ?, 'system', 'faro', ?, ?, ?, ?)`,
		s.seq, id, benchTime(s.seq), kind, task, run, causation, ck, attempt, payload)
	return id, s.seq
}

func (s *benchSeeder) finished(kind string) {
	s.command++
	cmd := benchID(benchCommandID, s.command)
	res := "null"
	if kind == "run_maintenance" {
		res = `{"kind":"gc"}`
	}
	s.event("command.finished", nil, nil, cmd, "command",
		fmt.Sprintf(`{"command_id":%q,"kind":%q,"ok":true,"error":null,"result":%s}`, cmd, kind, res))
}

// benchState is a task's state by position: the held tasks are spread over the history, the active ones are the
// newest.
func benchState(i int) string {
	switch {
	case i >= benchTasks-benchRunning:
		return "running"
	case i >= benchTasks-benchRunning-20:
		return "queued"
	case i%(benchTasks/benchBacklog) == 7:
		return "backlog"
	case i%400 == 11:
		return "blocked"
	case i%9 == 3:
		return "cancelled"
	}
	return "done"
}

// task writes the i-th task with its runs and its share of the rest of the log, and returns its id.
func (s *benchSeeder) task(i int) string {
	id, state := benchID(benchTaskID, i+1), benchState(i)
	s.spec.IdempotencyKey = contract.IdempotencyKey(id)
	submitted, seq := s.event("task.submitted", id, nil, nil, "",
		benchJSON(s.tb, map[string]any{"spec": s.spec, "work_type": s.research, "submit_sha256": benchHash}))
	at := benchTime(seq)
	var outcome, outcomeJSON, closed, archived, stage any
	switch state {
	case "done":
		outcome, outcomeJSON, closed = "delivered", `{"code":"delivered","delivery_ref":null,"reason":null}`, at
		if i%5 < 3 {
			archived = at
		}
	case "cancelled":
		outcome, outcomeJSON, closed = "cancelled", `{"code":"cancelled","delivery_ref":null,"reason":null}`, at
		// All but a handful are archived: fewer than a page is left to list.
		if i%90 != 3 {
			archived = at
		}
	case "running", "blocked":
		stage = "execute"
	}
	s.exec(`INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title,
		work_type_sha256, priority_class, tier, primary_repo, state, outcome_code, outcome_json, current_stage,
		enqueued_at, enqueue_seq, created_at, updated_at, closed_at, archived_at)
		VALUES (?, ?, 'human', 'reviewer', ?, ?, ?, ?, ?, 'p2', 'S', 'hostres', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, seq, id, benchHash, benchJSON(s.tb, s.spec), fmt.Sprintf("task %d", i+1), s.research.SHA256, state, outcome,
		outcomeJSON, stage, at, seq, at, at, closed, archived)
	if state != "queued" && state != "backlog" {
		// Every task that ran has two or three attempts.
		n := min(benchRuns/(benchTasks-benchBacklog-20)+i%2, benchRuns-s.runs)
		for a := range n {
			s.run(id, submitted, state, at, a+1, a == n-1)
		}
	}
	if state == "blocked" {
		s.gate(i, id, at)
	}
	s.rest(i, id)
	return id
}

func (s *benchSeeder) run(task, submitted, taskState, at string, attempt int, last bool) {
	s.runs++
	run := benchID(benchRunID, s.runs)
	// The idle account stopped early: every one of its windowed runs is older than the others' many.
	account := benchAccounts[s.runs%(len(benchAccounts)-1)]
	if s.runs <= 300 {
		account = "idle"
	}
	_, created := s.event("stage_run.created", task, run, submitted, "event",
		fmt.Sprintf(`{"stage":"execute","kind":"execute","attempt":%d,"retry_after":null,"inputs":{}}`, attempt))
	state, ended, failure, signature, result, schema, routing := "failed", any(at), any("transient"), any(benchHash), any(nil), any(nil), any(nil)
	switch {
	case last && taskState == "running":
		state, ended, failure, signature = "running", nil, nil, nil
	case last && taskState == "done":
		state, failure, signature = "succeeded", nil, nil
		result, schema, routing = `{"status":"done","summary":"done"}`, "faro/result.research.v2", "done"
	}
	var windows any
	if ended != nil && s.runs%5 != 4 {
		windows = `[{"window":"five_hour","status":"allowed","resets_at":"2026-12-29T13:00:00.000000000Z"}]`
	}
	s.exec(`INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, started_at, ended_at,
		failure_class, failure_signature, result_json, result_schema, routing_key, resolved_cli, resolved_model,
		resolved_effort, route_source, account_id, role, running_s, limit_windows_json)
		VALUES (?, ?, 'execute', 'execute', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'subscription', 'primary-model', 'high',
		'routing_table', ?, 'research', 120, ?)`,
		run, task, attempt, state, created, at, at, ended, failure, signature, result, schema, routing, account, windows)
	for n := 1; n <= 2 && s.invs < benchInvocations && ended != nil; n++ {
		s.invs++
		kind := "initial"
		if n > 1 {
			kind = "repair"
		}
		s.exec(`INSERT INTO invocations (stage_run_id, n, kind, started_at, ended_at, terminal_event, input_tokens,
			output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, usage_partial, stdout_sha256, stdout_bytes,
			stderr_sha256, stderr_bytes, event_id) VALUES (?, ?, ?, ?, ?, 1, 1000, 500, 200, 100, '0.5', 0, ?, 0, ?, 0, ?)`,
			run, n, kind, at, at, benchHash, benchHash, submitted)
	}
	s.finished("start_job")
}

func (s *benchSeeder) gate(i int, task, at string) {
	opened, _ := s.event("task.submitted", nil, nil, nil, "", "{}")
	s.exec(`INSERT INTO gates (id, task_id, kind, state, question, options_json, default_option, allowed_actors_json,
		context_json, opened_event_id, opened_at) VALUES (?, ?, 'decision', 'open', 'which way?',
		'[{"id":"cancel","label":"Cancel"}]', 'cancel', '["reviewer"]', '{}', ?, ?)`, benchID(benchGateID, i+1), task, opened, at)
}

// rest writes the task's share of the log that no run of it wrote, in fixed proportions.
func (s *benchSeeder) rest(i int, task string) {
	if i%2 == 0 {
		s.finished("send_notification")
		s.event("broker.event_imported", nil, nil, nil, "", s.imported)
	}
	if i%4 == 0 {
		s.finished("run_maintenance")
	}
	if i%10 == 0 {
		s.event("event.rejected", nil, nil, s.configEvent, "event",
			`{"rejected_kind":"command.finished","reason_code":"schema_invalid","detail":null}`)
	}
	for s.seq < (i+1)*benchEvents/benchTasks {
		s.event("stage_run.capacity_observed", task, nil, nil, "", `{}`)
	}
}

func (s *benchSeeder) quota() {
	for _, a := range benchAccounts {
		for _, w := range []string{"five_hour", "seven_day"} {
			s.exec(`INSERT INTO quota_windows (account_id, pool, window_name, status, used_pct, observed_at, source)
				VALUES (?, 'default', ?, 'allowed', 10, ?, 'probe')`, a, w, benchNow.Add(-time.Minute).Format(benchStamp))
		}
	}
}
