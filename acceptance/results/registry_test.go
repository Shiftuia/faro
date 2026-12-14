package results_test

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"

	_ "modernc.org/sqlite"
)

const revision = contract.GitSHA("1111111111111111111111111111111111111111")

func column(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query, args...)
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

// A second work type is data: its declaration and its own result schema file, loaded beside research and applied
// as faro serve applies them at start, register the schema with its bytes, digest and routing keys (origin
// declaration) and its terminal outcomes, with no code naming either. A restart registers nothing again.
func TestSecondResultSchemaIsData(t *testing.T) {
	files := shipped.WorkTypes(t)
	for name, raw := range second(t) {
		files[name] = raw
	}
	decls, err := worktype.Load(files)
	must(t, err)
	var bodies []engine.WorkTypeBody
	for _, d := range decls {
		bodies = append(bodies, engine.WorkTypeBody{Ref: d.Ref, JSON: files[string(d.Ref.Name)+".json"], Schemas: d.Schemas})
	}
	equal(t, "declarations", len(bodies), 2)

	w, err := store.OpenWriter(t.Context(), filepath.Join(t.TempDir(), "faro.db"))
	must(t, err)
	t.Cleanup(func() { _ = w.Close() })
	must(t, store.MigrateUp(t.Context(), w))
	now := func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }
	start := func() {
		t.Helper()
		e := engine.New(w, shipped.Instance[contract.Config](t, "config.example"), skillstest.Pinned(string(revision)), now, nil)
		must(t, e.ApplyConfig(t.Context(), revision, bodies))
	}
	start()

	raw := second(t)[triageSchema]
	var sha, stored, origin string
	must(t, w.QueryRowContext(t.Context(), "SELECT sha256, schema_json, origin FROM result_schemas WHERE id = ?", triageID).
		Scan(&sha, &stored, &origin))
	equal(t, "registered digest", sha, digest(t, raw))
	equal(t, "registered bytes", stored, string(raw))
	equal(t, "origin", origin, "declaration")
	keys := column(t, w, "SELECT key FROM result_routing_keys WHERE schema_id = ? ORDER BY key", triageID)
	if !slices.Equal(keys, []string{"accepted", "rejected", "unclear"}) {
		t.Fatalf("triage routing keys %v, want accepted, rejected, unclear", keys)
	}
	if !slices.Contains(column(t, w, "SELECT value FROM ref_outcome_codes"), "rejected") {
		t.Fatal("triage's terminal outcome rejected is not registered")
	}
	origins := map[string]string{}
	for _, s := range shipped.BuildVocabulary(t).Schemas {
		origins[s.ID] = s.Origin
	}
	origins[triageID] = "declaration"
	for id, want := range origins {
		got := column(t, w, "SELECT origin FROM result_schemas WHERE id = ?", id)
		if len(got) != 1 || got[0] != want {
			t.Errorf("result schema %s origin %v, want %s", id, got, want)
		}
	}

	applied := len(column(t, w, "SELECT id FROM events WHERE kind = 'config.applied'"))
	start()
	equal(t, "config.applied after a restart with nothing new", len(column(t, w, "SELECT id FROM events WHERE kind = 'config.applied'")), applied)
}
