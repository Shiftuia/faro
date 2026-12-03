package step5_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
	_ "modernc.org/sqlite"
)

const (
	at       = "2026-11-26T00:00:00.000000000Z"
	half     = "2026-11-26T00:00:00.500000000Z"
	after    = "2026-11-26T00:00:00.500000001Z"
	wireHalf = "2026-11-26T00:00:00.5Z"
)

func id(n int) string { return fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n) }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	check(t, err)
	return b
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	check(t, os.MkdirAll(filepath.Dir(path), 0700))
	check(t, os.WriteFile(path, []byte(contents), 0600))
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func exec(t *testing.T, db executor, stmt string, args ...any) sql.Result {
	t.Helper()
	r, err := db.ExecContext(t.Context(), stmt, args...)
	if err != nil {
		t.Fatalf("%s: %v", stmt, err)
	}
	return r
}

func connect(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(1000)")
	check(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func database(t *testing.T) (reader, writer *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "faro.db")
	reader, writer = connect(t, path), connect(t, path)
	exec(t, writer, "PRAGMA journal_mode=WAL")
	check(t, store.MigrateUp(t.Context(), writer))
	shipped.SeedVocabulary(t, writer)
	return reader, writer
}

func writeTx(t *testing.T, db *sql.DB, f func(*sql.Tx)) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	check(t, err)
	defer func() { _ = tx.Rollback() }()
	f(tx)
	check(t, tx.Commit())
}

func event(t *testing.T, db executor, n int, kind, ts, payload string) int64 {
	t.Helper()
	r := exec(t, db, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json)
		VALUES(?,?,?,'system','engine',?)`, id(n), ts, kind, payload)
	seq, err := r.LastInsertId()
	check(t, err)
	return seq
}

func seedWorkType(t *testing.T, db executor) {
	t.Helper()
	event(t, db, 1, "config.applied", at, "{}")
	exec(t, db, `INSERT INTO work_types(sha256,name,version,declaration_json,applied_event_id)
		VALUES(?, 'research', 1, ?, ?)`, strings.Repeat("a", 64), string(shipped.WorkType(t, "research")), id(1))
}

func task(t *testing.T, db executor, n int, state string, role *contract.Key, repos ...contract.TaskRepo) {
	t.Helper()
	var doc struct{ Instance contract.TaskSpec }
	check(t, json.Unmarshal(readFile(t, "../../contracts/examples/task-spec.research.json"), &doc))
	spec := doc.Instance
	spec.IdempotencyKey = contract.IdempotencyKey(id(n))
	spec.Role = role
	spec.Repos = append([]contract.TaskRepo{}, repos...)
	b, err := json.Marshal(spec)
	check(t, err)
	var primary, closed, outcome, reason any
	for _, repo := range repos {
		if repo.Kind == "primary" {
			primary = repo.RepoID
		}
	}
	if state == "cancelled" || state == "done" {
		closed, outcome, reason = at, "cancelled", `{"code":"cancelled"}`
		if state == "done" {
			outcome, reason = "delivered", `{"code":"delivered"}`
		}
	}
	exec(t, db, `INSERT INTO tasks(id,seq,source_kind,source_id,idempotency_key,submit_sha256,spec_json,
		title,work_type_sha256,priority_class,tier,role,primary_repo,state,enqueued_at,enqueue_seq,
		created_at,updated_at,closed_at,outcome_code,outcome_json)
		VALUES(?,?,'human','reviewer',?,?,?,?,?,'p2','S',?,?,?,?,?,?,?,?,?,?)`, id(n), n, id(n), strings.Repeat("b", 64),
		string(b), spec.Title, strings.Repeat("a", 64), role, primary, state, at, n, at, at, closed, outcome, reason)
}

func run(t *testing.T, db executor, n, owner int, state string, account, ended any) {
	t.Helper()
	var cli, model, effort, source, failure any
	if account != nil {
		cli, model, effort, source = "subscription", "opus", "high", "routing_table"
	}
	if state == "failed" {
		failure = "limit"
	}
	exec(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,state,created_seq,created_at,
		resolved_cli,resolved_model,resolved_effort,route_source,account_id,ended_at,failure_class)
		VALUES(?,?,'execute','execute',(SELECT coalesce(max(attempt),0)+1 FROM stage_runs WHERE task_id=? AND stage='execute'),?,?,?,?,?,?,?,?,?,?)`, id(n), id(owner), id(owner), state, n, at, cli, model, effort, source, account, ended, failure)
}

func gate(t *testing.T, db executor, n, owner int, kind, state string, deadline any) int64 {
	t.Helper()
	seq := event(t, db, n+1000, "gate.opened", at, "{}")
	var closed any
	if state == "cancelled" {
		closed = at
	}
	exec(t, db, `INSERT INTO gates(id,task_id,kind,state,question,options_json,default_option,deadline,
		allowed_actors_json,context_json,opened_event_id,opened_at,closed_at)
		VALUES(?,?,?,?,'Continue?','[]','cancel',?,'["maintainer"]','{}',?,?,?)`, id(n), id(owner), kind, state, deadline, id(n+1000), at, closed)
	return seq
}

func command(t *testing.T, db executor, n int, due string) {
	t.Helper()
	exec(t, db, `INSERT INTO outbox(id,kind,caused_by_event,payload_json,state,created_at,not_before)
		VALUES(?,'send_notification',?,'{}','pending',?,?)`, id(n), id(1), at, due)
}
