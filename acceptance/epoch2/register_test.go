package epoch2_test

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
)

const revision = contract.GitSHA("1111111111111111111111111111111111111111")

// registry is a migrated database with the shipped config and declarations, applied through the engine as
// faro serve applies them at each start.
type registry struct {
	db    *sql.DB
	cfg   contract.Config
	types []engine.WorkTypeBody
}

func newRegistry(t *testing.T) *registry {
	t.Helper()
	path := filepath.Join(t.TempDir(), "faro.db")
	w, err := store.OpenWriter(t.Context(), path)
	must(t, err)
	t.Cleanup(func() { _ = w.Close() })
	must(t, store.MigrateUp(t.Context(), w))
	r := &registry{db: w, cfg: shipped.Instance[contract.Config](t, "config.example")}
	files := shipped.WorkTypes(t)
	decls, err := worktype.Load(files)
	must(t, err)
	for _, d := range decls {
		r.types = append(r.types, engine.WorkTypeBody{Ref: d.Ref, JSON: files[string(d.Ref.Name)+".json"], Schemas: d.Schemas})
	}
	return r
}

// start applies the registry's config as one daemon start does.
func (r *registry) start(t *testing.T) error {
	t.Helper()
	now := func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }
	return engine.New(r.db, r.cfg, skillstest.Pinned(string(revision)), now, nil).ApplyConfig(t.Context(), revision, r.types)
}

func column[T any](t *testing.T, db *sql.DB, query string, args ...any) []T {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query, args...)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		var s T
		must(t, rows.Scan(&s))
		out = append(out, s)
	}
	must(t, rows.Err())
	return out
}

func sameSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// appliedVocabulary is the vocabulary member of the config.applied at seq.
func appliedVocabulary(t *testing.T, db *sql.DB, seq int64) map[string]json.RawMessage {
	t.Helper()
	var raw string
	must(t, db.QueryRowContext(t.Context(), "SELECT json_extract(payload_json, '$.vocabulary') FROM events WHERE seq = ?", seq).Scan(&raw))
	var v map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(raw), &v))
	return v
}

func listed(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var out []string
	must(t, json.Unmarshal(raw, &out))
	return out
}

func configApplied(t *testing.T, db *sql.DB) []int64 {
	t.Helper()
	return column[int64](t, db, "SELECT seq FROM events WHERE kind = 'config.applied' ORDER BY seq")
}

// the first start registers the build's vocabulary, the configured accounts' CLIs and the declarations'
// outcomes as reference rows in its config.applied transaction, each row stamped with that event's seq and
// listed in its payload.
func TestFirstStartRegistersTheVocabulary(t *testing.T) {
	r := newRegistry(t)
	must(t, r.start(t))
	applied := configApplied(t, r.db)
	if len(applied) != 1 {
		t.Fatalf("config.applied at seqs %v, want one", applied)
	}
	seq := applied[0]
	build := shipped.BuildVocabulary(t)
	payload := appliedVocabulary(t, r.db, seq)
	var clis []string
	for _, a := range r.cfg.Routing.Accounts {
		clis = append(clis, string(a.CLI))
	}
	clis = slices.Compact(slices.Sorted(slices.Values(clis)))
	want := map[string][]string{
		"ref_event_kinds": build.Values["ref_event_kinds"], "ref_alert_kinds": build.Values["ref_alert_kinds"],
		"ref_stage_kinds": build.Values["ref_stage_kinds"], "ref_failure_classes": build.Values["ref_failure_classes"],
		"ref_efforts": build.Values["ref_efforts"], "ref_clis": clis,
		"ref_outcome_codes": {"cancelled", "delivered"},
	}
	domain := map[string]string{
		"ref_event_kinds": "event_kinds", "ref_alert_kinds": "alert_kinds", "ref_stage_kinds": "stage_kinds",
		"ref_failure_classes": "failure_classes", "ref_efforts": "efforts", "ref_clis": "clis", "ref_outcome_codes": "outcome_codes",
	}
	for table, values := range want {
		sameSet(t, table, column[string](t, r.db, "SELECT value FROM "+table), values)
		sameSet(t, table+" in config.applied", listed(t, payload[domain[table]]), values)
		equal(t, scalar[int](t, r.db, "SELECT count(*) FROM "+table+" WHERE added_seq <> ?", seq), 0)
	}
	if slices.Contains(column[string](t, r.db, "SELECT value FROM ref_alert_kinds"), "broker_history_reset") {
		t.Error("the retired broker_history_reset alert kind is registered")
	}
	var ids []string
	for _, s := range build.Schemas {
		ids = append(ids, s.ID)
		equal(t, scalar[string](t, r.db, "SELECT sha256 FROM result_schemas WHERE id = ? AND added_seq = ?", s.ID, seq), s.SHA256)
		sameSet(t, s.ID+" routing keys", column[string](t, r.db, "SELECT key FROM result_routing_keys WHERE schema_id = ?", s.ID), s.RoutingKeys)
	}
	sameSet(t, "result_schemas", column[string](t, r.db, "SELECT id FROM result_schemas"), ids)
	var registered []struct {
		ID          string   `json:"id"`
		SHA256      string   `json:"sha256"`
		RoutingKeys []string `json:"routing_keys"`
	}
	must(t, json.Unmarshal(payload["result_schemas"], &registered))
	var payloadIDs []string
	for _, s := range registered {
		payloadIDs = append(payloadIDs, s.ID)
	}
	sameSet(t, "result_schemas in config.applied", payloadIDs, ids)
}

// a restart with nothing new registers nothing and records no config.applied; a configured CLI that is
// new registers its row in one new config.applied, which lists only it, and older rows keep their seq.
func TestOnlyANewValueRecordsAConfigApplied(t *testing.T) {
	r := newRegistry(t)
	must(t, r.start(t))
	first := configApplied(t, r.db)
	rows := func() int {
		return scalar[int](t, r.db, `SELECT (SELECT count(*) FROM ref_event_kinds) + (SELECT count(*) FROM ref_clis)
			+ (SELECT count(*) FROM ref_failure_classes) + (SELECT count(*) FROM result_routing_keys)`)
	}
	before := rows()
	must(t, r.start(t))
	equal(t, len(configApplied(t, r.db)), len(first))
	equal(t, rows(), before)

	extra := r.cfg.Routing.Accounts[0]
	extra.ID, extra.CLI = "second", "other-cli"
	r.cfg.Routing.Accounts = append(r.cfg.Routing.Accounts, extra)
	must(t, r.start(t))
	applied := configApplied(t, r.db)
	if len(applied) != len(first)+1 {
		t.Fatalf("config.applied at seqs %v after a new CLI, want one more than %v", applied, first)
	}
	seq := applied[len(applied)-1]
	equal(t, scalar[int64](t, r.db, "SELECT added_seq FROM ref_clis WHERE value = 'other-cli'"), seq)
	equal(t, scalar[int](t, r.db, "SELECT count(*) FROM ref_clis WHERE value <> 'other-cli' AND added_seq <> ?", first[0]), 0)
	payload := appliedVocabulary(t, r.db, seq)
	for name, raw := range payload {
		if name == "clis" {
			sameSet(t, "clis in config.applied", listed(t, raw), []string{"other-cli"})
		} else if strings.TrimSpace(string(raw)) != "[]" {
			t.Errorf("%s in config.applied = %s, want []", name, raw)
		}
	}
}

// a build that knows a value the database lacks (here, one row removed after the first start) records
// one config.applied for it even though config and declarations are unchanged.
func TestNewBuildVocabularyRecordsAConfigApplied(t *testing.T) {
	r := newRegistry(t)
	must(t, r.start(t))
	_, err := r.db.ExecContext(t.Context(), "DELETE FROM ref_event_kinds WHERE value = 'event.rejected'")
	must(t, err)
	must(t, r.start(t))
	applied := configApplied(t, r.db)
	if len(applied) != 2 {
		t.Fatalf("config.applied at seqs %v, want two", applied)
	}
	equal(t, scalar[int64](t, r.db, "SELECT added_seq FROM ref_event_kinds WHERE value = 'event.rejected'"), applied[1])
	sameSet(t, "event_kinds in config.applied", listed(t, appliedVocabulary(t, r.db, applied[1])["event_kinds"]), []string{"event.rejected"})
}

// a registered result schema id is pinned to its bytes, so a start whose schema of that
// id differs is refused naming the id, writing nothing.
func TestResultSchemaWithOtherBytesRefusesStartup(t *testing.T) {
	r := newRegistry(t)
	id := shipped.BuildVocabulary(t).Schemas[0].ID
	_, err := r.db.ExecContext(t.Context(), `INSERT INTO result_schemas (id, sha256, schema_json, origin, added_seq)
		VALUES (?, ?, '{}', 'test', 1)`, id, strings.Repeat("f", 64))
	must(t, err)
	err = r.start(t)
	if err == nil || !strings.Contains(err.Error(), id) {
		t.Fatalf("start = %v, want a refusal naming %s", err, id)
	}
	equal(t, scalar[int](t, r.db, "SELECT count(*) FROM events"), 0)
}
