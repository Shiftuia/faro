package acceptance_test

// DDL and query checks that replace checks 6 and 7 of scripts/validate_contracts.py: the migration loads into an
// empty SQLite database, every enum-like `IN (...)` list carries an `-- enum:` marker equal to its schema enum, JSON
// columns name their schema, Down drops everything, and every query compiles against the schema. SQL text is
// scanned with strings functions only (NFR-19).

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

const migrationRel = "db/migrations/0001_init.sql"

// goosePart returns the Up or Down part of a goose migration without its `-- +goose` lines.
func goosePart(t *testing.T, text string, up bool) string {
	t.Helper()
	before, after, found := strings.Cut(text, "-- +goose Down")
	if !found {
		t.Fatalf("%s has no -- +goose Down", migrationRel)
	}
	body := before
	if !up {
		body = after
	}
	var out []string
	for line := range strings.SplitSeq(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "-- +goose") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func openMemDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1) // one connection, so every statement sees the same in-memory database
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// loadMigration returns an in-memory database with the Up part applied.
func loadMigration(t *testing.T) (*sql.DB, string) {
	t.Helper()
	up := goosePart(t, string(readRepoFile(t, migrationRel)), true)
	db := openMemDB(t)
	if _, err := db.Exec(up); err != nil {
		t.Fatalf("%s Up does not load into SQLite: %v", migrationRel, err)
	}
	return db, up
}

func queryStrings(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// inList is one `col IN ('a', 'b')` of the DDL.
type inList struct {
	column string
	values []string
	marker string // the `-- enum:` marker on the line of the closing parenthesis, "" if none
	line   int
}

func isIdentByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// inLists finds every ` IN (` whose items are all quoted string literals, with the identifier before it and the
// marker after its closing parenthesis (the same scan as validate_contracts.py).
func inLists(text string) []inList {
	var out []inList
	from := 0
	for {
		k := strings.Index(text[from:], " IN (")
		if k < 0 {
			return out
		}
		k += from
		start := k + len(" IN (")
		end := strings.IndexByte(text[start:], ')')
		if end < 0 {
			return out
		}
		end += start
		from = end
		var vals []string
		literals := true
		for raw := range strings.SplitSeq(strings.ReplaceAll(text[start:end], "\n", " "), ",") {
			v := strings.TrimSpace(raw)
			if len(v) < 2 || v[0] != '\'' || v[len(v)-1] != '\'' {
				literals = false
				break
			}
			vals = append(vals, v[1:len(v)-1])
		}
		if !literals || len(vals) == 0 {
			continue
		}
		lineEnd := strings.IndexByte(text[end:], '\n')
		rest := text[end:]
		if lineEnd >= 0 {
			rest = text[end : end+lineEnd]
		}
		marker := ""
		if _, m, ok := strings.Cut(rest, "-- enum:"); ok {
			if f := strings.Fields(m); len(f) > 0 {
				marker = f[0]
			}
		}
		j := k
		for j > 0 && (text[j-1] == ' ' || text[j-1] == '\t' || text[j-1] == '\n') {
			j--
		}
		i := j
		for i > 0 && isIdentByte(text[i-1]) {
			i--
		}
		out = append(out, inList{text[i:j], vals, marker, strings.Count(text[:k], "\n") + 1})
	}
}

// markerEnum resolves an `-- enum:` marker ("common.v1.json#/$defs/task_state") to its enum values without null,
// following $refs.
func markerEnum(schemas map[string]any, marker string) ([]string, error) {
	file, ptr, _ := strings.Cut(marker, "#")
	doc, ok := schemas[file]
	if !ok {
		return nil, fmt.Errorf("no schema file %s", file)
	}
	node, err := getPointer(doc, ptr)
	if err != nil {
		return nil, err
	}
	for range 8 {
		m := object(node)
		if m == nil {
			return nil, fmt.Errorf("%s is not a schema object", marker)
		}
		if list, ok := m["enum"].([]any); ok {
			var out []string
			for _, v := range list {
				if s, isString := v.(string); isString {
					out = append(out, s)
				}
			}
			return out, nil
		}
		ref, isString := m["$ref"].(string)
		if !isString {
			return nil, fmt.Errorf("%s has no enum", marker)
		}
		if strings.HasPrefix(ref, "#") {
			ref = file + ref
		}
		file, ptr, _ = strings.Cut(ref, "#")
		if node, err = getPointer(schemas[file], ptr); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%s: $ref chain too long", marker)
}

// TestMigrationLoadsAndMatchesTheContract: 0001_init.sql Up loads into an empty SQLite database; every enum-like
// IN list carries an `-- enum:` marker ("local" or a schema pointer) and a schema marker's values equal the schema
// enum; every `*_json TEXT` column has json_valid and a `schema:` comment; a column checked against a schema enum in
// one table is checked in every table that has it; integrity and foreign-key checks pass.
// Spec: validate_contracts.py check 6; ADR-0003 §10 (DDL mirrors); NFR-3; brief f3-01a ("DDL markers and enums
// equal the contract enums").
func TestMigrationLoadsAndMatchesTheContract(t *testing.T) {
	db, up := loadMigration(t)
	schemas := loadSchemas(t)
	tables := queryStrings(t, db, "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	want := []string{"alerts", "events", "gates", "hostres_cursor", "invocations", "outbox", "stage_runs", "switches", "tasks", "work_types"}
	if !slices.Equal(tables, want) {
		t.Errorf("tables = %v, want the 10 Ф3 tables %v (docs/ARCHITECTURE.md §3)", tables, want)
	}
	lists := inLists(up)
	if len(lists) < 20 {
		t.Fatalf("found only %d IN lists; the scan is broken", len(lists))
	}
	enumCols := map[string]bool{}
	for _, l := range lists {
		switch l.marker {
		case "":
			t.Errorf("0001:%d: IN list on %s without an `-- enum:` marker", l.line, l.column)
		case "local":
		default:
			enumCols[l.column] = true
			want, err := markerEnum(schemas, l.marker)
			if err != nil {
				t.Errorf("0001:%d: marker %s does not resolve: %v", l.line, l.marker, err)
				continue
			}
			got := slices.Sorted(slices.Values(l.values))
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("0001:%d: %s IN %v differs from %s %v", l.line, l.column, got, l.marker, want)
			}
		}
	}
	jsonCols := 0
	for line := range strings.SplitSeq(up, "\n") {
		if strings.Contains(line, "_json ") && strings.Contains(line, " TEXT") {
			jsonCols++
			if !strings.Contains(line, "schema:") || !strings.Contains(line, "json_valid") {
				t.Errorf("0001: JSON column without a `schema:` comment or json_valid: %s", strings.TrimSpace(line))
			}
		}
	}
	if jsonCols == 0 {
		t.Error("no JSON columns found; the scan is broken")
	}
	for _, table := range tables {
		ddl := queryStrings(t, db, "SELECT sql FROM sqlite_master WHERE name = ?", table)[0]
		for _, col := range queryStrings(t, db, "SELECT name FROM pragma_table_info(?)", table) {
			if enumCols[col] && !strings.Contains(ddl, col+" IN (") {
				t.Errorf("%s.%s is an enum column elsewhere but has no CHECK here", table, col)
			}
		}
	}
	if got := queryStrings(t, db, "PRAGMA integrity_check"); !slices.Equal(got, []string{"ok"}) {
		t.Errorf("integrity_check: %v", got)
	}
	rows, err := db.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Error("foreign_key_check reports violations")
	}
	_ = rows.Close()
}

// TestMigrationDownDropsEverything: Up then Down leaves no table or index. Spec: validate_contracts.py check 6.
func TestMigrationDownDropsEverything(t *testing.T) {
	db, _ := loadMigration(t)
	if _, err := db.Exec(goosePart(t, string(readRepoFile(t, migrationRel)), false)); err != nil {
		t.Fatalf("Down fails: %v", err)
	}
	if left := queryStrings(t, db, "SELECT name FROM sqlite_master WHERE type IN ('table', 'index') AND name NOT LIKE 'sqlite_%'"); len(left) > 0 {
		t.Errorf("Down leaves %v", left)
	}
}

// sqlcParams replaces every `sqlc.<fn>(name)` with the named parameter `:name`.
func sqlcParams(body string) (string, []string) {
	var b strings.Builder
	var names []string
	for {
		j := strings.Index(body, "sqlc.")
		if j < 0 {
			b.WriteString(body)
			return b.String(), names
		}
		a := strings.IndexByte(body[j:], '(')
		c := strings.IndexByte(body[j:], ')')
		if a < 0 || c < a {
			b.WriteString(body)
			return b.String(), names
		}
		name := body[j+a+1 : j+c]
		b.WriteString(body[:j] + ":" + name)
		names = append(names, name)
		body = body[j+c+1:]
	}
}

// TestQueriesCompile: every `-- name: X :kind` query of db/queries/*.sql has a sqlc kind of :one, :many, :exec or
// :execrows and compiles (EXPLAIN) against the migrated schema. Spec: validate_contracts.py check 7; ADR-0001 §3.
func TestQueriesCompile(t *testing.T) {
	db, _ := loadMigration(t)
	files, err := filepath.Glob(filepath.Join(repoRoot, "db", "queries", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no db/queries/*.sql (%v)", err)
	}
	n := 0
	for _, p := range files {
		text, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		blocks := strings.Split(string(text), "\n-- name: ")
		for _, b := range blocks[1:] {
			header, body, _ := strings.Cut(b, "\n")
			f := strings.Fields(header)
			if len(f) < 2 {
				t.Errorf("%s: bad header %q", filepath.Base(p), header)
				continue
			}
			if !slices.Contains([]string{":one", ":many", ":exec", ":execrows"}, f[1]) {
				t.Errorf("%s: %s: bad sqlc kind %s", filepath.Base(p), f[0], f[1])
			}
			q, names := sqlcParams(body)
			var args []any
			seen := map[string]bool{}
			for _, name := range names {
				if !seen[name] {
					seen[name] = true
					args = append(args, sql.Named(name, nil))
				}
			}
			stmt := strings.TrimSuffix(strings.TrimSpace(q), ";")
			rows, err := db.Query("EXPLAIN "+stmt, args...)
			if err != nil {
				t.Errorf("%s: %s does not compile: %v", filepath.Base(p), f[0], err)
				continue
			}
			_ = rows.Close()
			n++
		}
	}
	if n < 35 {
		t.Errorf("only %d queries compiled; docs/ARCHITECTURE.md §3 requires at least 35", n)
	}
}
