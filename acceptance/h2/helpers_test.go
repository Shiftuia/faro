package h2_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/store"
	"modernc.org/sqlite"
)

const (
	wholeSecond = "2026-11-26T10:00:00Z"
	at          = "2026-11-26T10:00:00.000000000Z"
	nextNS      = "2026-11-26T10:00:00.000000001Z"
	halfSecond  = "2026-11-26T10:00:00.500000000Z"
	afterHalf   = "2026-11-26T10:00:00.500000001Z"
)

var hash = strings.Repeat("a", 64)

func uuid(n int) string { return fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n) }

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

func repoFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../..", path))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readJSON[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func jsonBytes(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func schema(t *testing.T, file string) map[string]any {
	t.Helper()
	name := file + ".v1.json"
	if file == "work-type" {
		name = "work-type.v2.json"
	}
	return readJSON[map[string]any](t, repoFile(t, "contracts/"+name))
}

func field(doc any, keys ...string) any {
	for _, key := range keys {
		obj, ok := doc.(map[string]any)
		if !ok {
			return nil
		}
		doc = obj[key]
	}
	return doc
}

func instance(t *testing.T, file string) json.RawMessage {
	t.Helper()
	example := readJSON[struct{ Instance json.RawMessage }](t, repoFile(t, "contracts/examples/"+file+".json"))
	if len(example.Instance) == 0 {
		t.Fatalf("missing instance in %s", file)
	}
	return example.Instance
}

func hasNamedSQL(t *testing.T, file, name string) bool {
	t.Helper()
	return strings.Contains(string(repoFile(t, "db/queries/"+file+".sql")), "-- name: "+name+" ")
}

// SQL is executed directly because the generated store belongs to step 5.
func namedSQL(t *testing.T, file, name string) (statement, mode string) {
	t.Helper()
	source := string(repoFile(t, "db/queries/"+file+".sql"))
	for _, block := range strings.Split("\n"+source, "\n-- name: ")[1:] {
		header, body, _ := strings.Cut(block, "\n")
		parts := strings.Fields(header)
		if len(parts) != 2 || parts[0] != name {
			continue
		}
		var result strings.Builder
		for line := range strings.SplitSeq(body, "\n") {
			line, _, _ = strings.Cut(line, "--")
			for {
				before, arg, ok := strings.Cut(line, "sqlc.")
				result.WriteString(before)
				if !ok {
					break
				}
				fn, arg, _ := strings.Cut(arg, "(")
				param, rest, closed := strings.Cut(arg, ")")
				if !closed || (fn != "arg" && fn != "narg") {
					t.Fatalf("%s has invalid sqlc argument in %q", name, line)
				}
				result.WriteString(":" + strings.Trim(strings.TrimSpace(param), "'\""))
				line = rest
			}
			result.WriteByte('\n')
		}
		return strings.TrimSpace(result.String()), parts[1]
	}
	t.Fatalf("%s is missing from %s.sql", name, file)
	return "", ""
}

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	execSQL(t, db, "PRAGMA foreign_keys = ON")
	return db
}

func database(t *testing.T) *sql.DB {
	t.Helper()
	db := openDB(t, ":memory:")
	// Every shipped migration, so a query that reads a later column (InsightUsage's
	// stage_runs.faro_version) probes the schema it runs against.
	if err := store.MigrateUp(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	shipped.SeedVocabulary(t, db)
	return db
}

func execSQL(t *testing.T, db *sql.DB, statement string, args ...any) int64 {
	t.Helper()
	result, err := db.ExecContext(t.Context(), statement, args...)
	if err != nil {
		t.Fatalf("execute SQL: %v\n%s", err, statement)
	}
	count, err := result.RowsAffected()
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func expectConstraint(t *testing.T, db *sql.DB, code int, statement string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), statement, args...)
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code() != code {
		t.Errorf("expected SQLite constraint %d from %s, got %v", code, statement, err)
	}
}

const (
	checkConstraint  = 275
	uniqueConstraint = 2067
)

func readRows(t *testing.T, db *sql.DB, stmt string, args ...any) []map[string]any {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), stmt, args...)
	if err != nil {
		t.Fatalf("query SQL: %v\n%s", err, stmt)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var result []map[string]any
	for rows.Next() {
		record := make(map[string]any, len(columns))
		values, dest := make([]any, len(columns)), make([]any, len(columns))
		for i := range dest {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for i, name := range columns {
			record[name] = values[i]
		}
		result = append(result, record)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func oneRow(t *testing.T, rows []map[string]any) map[string]any {
	t.Helper()
	if len(rows) != 1 {
		t.Fatalf("want one SQL row, got %v", rows)
	}
	return rows[0]
}

func column(t *testing.T, rows []map[string]any, name string) []any {
	t.Helper()
	var values []any
	for _, row := range rows {
		value, exists := row[name]
		if !exists {
			t.Fatalf("missing result column %q in %v", name, row)
		}
		values = append(values, value)
	}
	return values
}

func eventRow(t *testing.T, db *sql.DB, id int, kind, ts, payload string) string {
	t.Helper()
	execSQL(t, db, `INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json)
		VALUES (?, ?, ?, 'system', 'acceptance', ?)`, uuid(id), ts, kind, payload)
	return uuid(id)
}

func taskRow(t *testing.T, db *sql.DB) string {
	t.Helper()
	event := eventRow(t, db, 1, "config.applied", at, "{}")
	execSQL(t, db, `INSERT INTO work_types (sha256, name, version, declaration_json, applied_event_id)
		VALUES (?, 'research', 1, '{}', ?)`, hash, event)
	execSQL(t, db, `INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json,
		title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at)
		VALUES (?, 1, 'human', 'acceptance', 'submit', ?, '{}', 'Research', ?, 'p2', 'S', 'running', ?, 1, ?, ?)`,
		uuid(2), hash, hash, at, at, at)
	return uuid(2)
}

func runRow(t *testing.T, db *sql.DB, id int, taskID, state string, endedAt any) string {
	t.Helper()
	var failure any
	if state == "failed" {
		failure = "protocol_error"
	}
	execSQL(t, db, `INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, ended_at, failure_class)
		VALUES (?, ?, 'execute', 'execute', ?, ?, ?, ?, ?, ?)`, uuid(id), taskID, id, state, id, at, endedAt, failure)
	return uuid(id)
}

func commandRow(t *testing.T, db *sql.DB, id int, kind, state string, runID any, attempts int, due any, payload string) string {
	t.Helper()
	execSQL(t, db, insertCommand, uuid(id), kind, runID, uuid(1), payload, state, attempts, at, due)
	return uuid(id)
}

const insertCommand = `INSERT INTO outbox (id, kind, stage_run_id, caused_by_event, payload_json, state, attempts, created_at, not_before)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`

func invocationRow(t *testing.T, db *sql.DB, run string, n int, cost any) {
	t.Helper()
	execSQL(t, db, insertInvocation, run, n, at, cost, hash, hash, uuid(1))
}

const insertInvocation = `INSERT INTO invocations (stage_run_id, n, kind, started_at, terminal_event,
	input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, usage_partial,
	stdout_sha256, stdout_bytes, stderr_sha256, stderr_bytes, event_id)
	VALUES (?, ?, 'initial', ?, 1, 0, 0, 0, 0, ?, 0, ?, 0, ?, 0, ?)`

func switchRow(t *testing.T, db *sql.DB, id int, expiry, superseded any) string {
	t.Helper()
	event := eventRow(t, db, id+100, "switch.set", at, "{}")
	execSQL(t, db, `INSERT INTO switches (id, kind, value_int, cause, actor_kind, actor_id, reason, created_at,
		expires_at, superseded_at, set_event_id)
		VALUES (?, 'pause', 1, 'operator', 'human', 'acceptance', 'Pause', ?, ?, ?, ?)`, uuid(id), at, expiry, superseded, event)
	return uuid(id)
}

func canonical(t *testing.T, wire string) string {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, wire)
	if err != nil {
		t.Fatal(err)
	}
	return ts.UTC().Format("2006-01-02T15:04:05.000000000Z")
}
