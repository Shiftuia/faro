package store

import (
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"

	"modernc.org/sqlite"
)

// RetainedBrokerRuns must stay a single-table stage_runs reference read so
// lease ownership checks never join tasks, outbox or events and never load
// unrelated observation or payload columns.
func TestRetainedBrokerRunsQueryReadsOnlyStageRunReferences(t *testing.T) {
	migration, err := os.ReadFile("../db/migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, ok := strings.Cut(string(migration), "-- +goose Down")
	if !ok {
		t.Fatal("missing goose Down marker in 0001_init.sql")
	}
	queue, err := os.ReadFile("../db/queries/queue.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(queue), "-- name: RetainedBrokerRuns :many\n")
	if !ok {
		t.Fatal("missing RetainedBrokerRuns query in db/queries/queue.sql")
	}
	stmt, _, _ := strings.Cut(body, "\n-- name:")
	stmt = strings.ReplaceAll(stmt, "sqlc.arg(generation)", "?")

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close sqlite: %v", err)
		}
	}()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close conn: %v", err)
		}
	}()
	if _, err := conn.ExecContext(t.Context(), up); err != nil {
		t.Fatal(err)
	}

	var selects int
	readTables := map[string]bool{}
	readColumns := map[string]bool{}
	if err := conn.Raw(func(raw any) error {
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(
			func(action sqlite.AuthorizerActionCode, table, column, dbName, _ string) sqlite.AuthorizerReturnCode {
				if action == sqlite.AuthSelect {
					selects++
				} else if action == sqlite.AuthRead && (dbName == "main" || dbName == "") {
					readTables[table] = true
					readColumns[table+"."+column] = true
				}
				return sqlite.AuthorizerOK
			})
	}); err != nil {
		t.Fatal(err)
	}

	ps, err := conn.PrepareContext(t.Context(), stmt)
	if err != nil {
		t.Fatalf("prepare RetainedBrokerRuns query: %v", err)
	}
	defer func() {
		if err := ps.Close(); err != nil {
			t.Errorf("close stmt: %v", err)
		}
	}()
	// Count SELECT authorizations during a single prepare; modernc/sqlite may
	// re-prepare internally when executing the statement.
	if selects != 1 {
		t.Errorf("RetainedBrokerRuns prepare authorized %d SELECTs, want 1", selects)
	}
	rows, err := ps.QueryContext(t.Context(), int64(1))
	if err != nil {
		t.Fatalf("execute RetainedBrokerRuns query: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close rows: %v", err)
		}
	}()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	wantCols := []string{"id", "broker_ref"}
	if !slices.Equal(cols, wantCols) {
		t.Errorf("RetainedBrokerRuns columns = %v, want %v", cols, wantCols)
	}
	for table := range readTables {
		if table != "stage_runs" {
			t.Errorf("RetainedBrokerRuns read unexpected table %q; only stage_runs is allowed", table)
		}
	}
	allowedCols := map[string]bool{
		"stage_runs.id":                true,
		"stage_runs.broker_ref":        true,
		"stage_runs.broker_generation": true,
		"stage_runs.created_seq":       true,
	}
	for col := range readColumns {
		if !allowedCols[col] {
			t.Errorf("RetainedBrokerRuns read unexpected column %q", col)
		}
	}
}
