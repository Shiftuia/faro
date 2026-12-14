package acceptance_test

// DDL and query checks: the forward migrations load into an empty SQLite database in order, every enum-like
// `IN (...)` list of a closed set carries an `-- enum:` marker equal to its schema enum, every open vocabulary column
// carries a `-- ref:` marker and a foreign key to the reference table its schema names, JSON columns name their
// schema, and every query compiles against the schema. SQL text is scanned with strings functions only.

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

// migrationFiles are the repository paths of db/migrations/*.sql in the order they apply.
func migrationFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(repoRoot, "db", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			out = append(out, "db/migrations/"+e.Name())
		}
	}
	if len(out) == 0 {
		t.Fatal("no db/migrations/*.sql")
	}
	return out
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

// loadMigration returns an in-memory database with every migration applied in order, and their text joined.
func loadMigration(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db := openMemDB(t)
	var ups []string
	for _, rel := range migrationFiles(t) {
		up := string(readRepoFile(t, rel))
		if _, err := db.Exec(up); err != nil {
			t.Fatalf("%s does not load into SQLite: %v", rel, err)
		}
		ups = append(ups, up)
	}
	return db, strings.Join(ups, "\n")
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

// markerDef resolves a marker ("common.v1.json#/$defs/task_state") to its schema object.
func markerDef(schemas map[string]any, marker string) (map[string]any, error) {
	file, ptr, _ := strings.Cut(marker, "#")
	doc, ok := schemas[file]
	if !ok {
		return nil, fmt.Errorf("no schema file %s", file)
	}
	node, err := getPointer(doc, ptr)
	if err != nil {
		return nil, err
	}
	if m := object(node); m != nil {
		return m, nil
	}
	return nil, fmt.Errorf("%s is not a schema object", marker)
}

// refMarkers maps each column of one table's DDL that carries a `-- ref:` marker to the marker.
func refMarkers(ddl string) map[string]string {
	out := map[string]string{}
	for line := range strings.SplitSeq(ddl, "\n") {
		_, m, ok := strings.Cut(line, "-- ref:")
		fields := strings.Fields(line)
		if ok && len(fields) > 0 {
			if f := strings.Fields(m); len(f) > 0 {
				out[fields[0]] = f[0]
			}
		}
	}
	return out
}

// checksList reports a `col IN (` in ddl for exactly that column, not one whose name ends with it.
func checksList(ddl, col string) bool {
	for at := 0; ; {
		k := strings.Index(ddl[at:], col+" IN (")
		if k < 0 {
			return false
		}
		k += at
		if k == 0 || !isIdentByte(ddl[k-1]) {
			return true
		}
		at = k + 1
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

// TestMigrationLoadsAndMatchesTheContract: every migration, in order, loads into an empty SQLite database; every
// enum-like IN list carries an `-- enum:` marker ("local" or a schema pointer to a closed enum) and a schema marker's
// values equal the schema enum; every open column carries a `-- ref:` marker whose schema names its reference table
// (x-faro-ref) and a foreign key to that table, never a CHECK list; every reference table is used; every `*_json
// TEXT` column has json_valid and a `schema:` comment; a column checked against a schema enum in one table is checked
// in every table that has it unless open there; what epoch 2 deleted is gone; integrity and foreign-key checks pass.
func TestMigrationLoadsAndMatchesTheContract(t *testing.T) {
	db, up := loadMigration(t)
	schemas := loadSchemas(t)
	tables := queryStrings(t, db, "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	refTables := []string{"ref_alert_kinds", "ref_clis", "ref_efforts", "ref_event_kinds", "ref_failure_classes",
		"ref_outcome_codes", "ref_stage_kinds", "result_routing_keys", "result_schemas"}
	want := slices.Sorted(slices.Values(append([]string{"alerts", "broker_cursor", "events", "gates", "invocations",
		"outbox", "quota_observations", "quota_windows", "stage_runs", "stranded_since", "switches", "task_labels", "tasks", "work_types"}, refTables...)))
	if !slices.Equal(tables, want) {
		t.Errorf("tables = %v, want %v", tables, want)
	}
	for _, gone := range []string{"+goose", "escalated", "parent_task_id", "broker_generation", "history_gen",
		"rescan_needed", "outbox_open_scheduled_maint", "broker_history_reset", "'schedule'"} {
		if strings.Contains(up, gone) {
			t.Errorf("the migrations still mention %s", gone)
		}
	}
	usedRefs := map[string]bool{}
	for _, table := range tables {
		ddl := queryStrings(t, db, "SELECT sql FROM sqlite_master WHERE name = ?", table)[0]
		for col, marker := range refMarkers(ddl) {
			def, err := markerDef(schemas, marker)
			if err != nil {
				t.Errorf("%s.%s: ref marker %s does not resolve: %v", table, col, marker, err)
				continue
			}
			ref, _ := def["x-faro-ref"].(string)
			if ref == "" {
				t.Errorf("%s.%s: %s names no reference table (x-faro-ref)", table, col, marker)
				continue
			}
			usedRefs[ref] = true
			if !strings.Contains(ddl, "REFERENCES "+ref+" ") && !strings.Contains(ddl, "REFERENCES "+ref+"(") {
				t.Errorf("%s.%s: no foreign key to %s", table, col, ref)
			}
			if checksList(ddl, col) {
				t.Errorf("%s.%s is open but keeps a CHECK list", table, col)
			}
		}
	}
	for _, ref := range refTables {
		if !usedRefs[ref] {
			t.Errorf("no column refers to %s", ref)
		}
	}
	// The enum lists are checked on the migrated schema, not on the migration texts: a later forward
	// migration rebuilds a table to widen a list, and the superseded list in an older file must not count.
	// Partial-index lists keep their `-- enum: local` markers only in the migration text (SQLite stores no
	// comment after a statement), and no migration widens them, so those come from the text.
	schema := strings.Join(queryStrings(t, db, "SELECT sql FROM sqlite_master WHERE type = 'table' AND sql IS NOT NULL ORDER BY name"), ";\n")
	lists := inLists(schema)
	for _, l := range inLists(up) {
		if l.marker == "local" {
			lists = append(lists, l)
		}
	}
	if len(lists) < 20 {
		t.Fatalf("found only %d IN lists; the scan is broken", len(lists))
	}
	enumCols := map[string]bool{}
	for _, l := range lists {
		switch l.marker {
		case "":
			t.Errorf("Up:%d: IN list on %s without an `-- enum:` marker", l.line, l.column)
		case "local":
		default:
			enumCols[l.column] = true
			if def, err := markerDef(schemas, l.marker); err == nil && def["x-faro-ref"] != nil && def["enum"] == nil {
				t.Errorf("Up:%d: %s is open (x-faro-ref) but checked as an enum", l.line, l.marker)
				continue
			}
			want, err := markerEnum(schemas, l.marker)
			if err != nil {
				t.Errorf("Up:%d: marker %s does not resolve: %v", l.line, l.marker, err)
				continue
			}
			got := slices.Sorted(slices.Values(l.values))
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("Up:%d: %s IN %v differs from %s %v", l.line, l.column, got, l.marker, want)
			}
		}
	}
	jsonCols := 0
	for line := range strings.SplitSeq(schema, "\n") {
		if strings.Contains(line, "_json ") && strings.Contains(line, " TEXT") {
			jsonCols++
			if !strings.Contains(line, "schema:") || !strings.Contains(line, "json_valid") {
				t.Errorf("Up: JSON column without a `schema:` comment or json_valid: %s", strings.TrimSpace(line))
			}
		}
	}
	if jsonCols == 0 {
		t.Error("no JSON columns found; the scan is broken")
	}
	for _, table := range tables {
		ddl := queryStrings(t, db, "SELECT sql FROM sqlite_master WHERE name = ?", table)[0]
		open := refMarkers(ddl)
		for _, col := range queryStrings(t, db, "SELECT name FROM pragma_table_info(?)", table) {
			if enumCols[col] && open[col] == "" && !checksList(ddl, col) {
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
// :execrows and compiles (EXPLAIN) against the migrated schema.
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
