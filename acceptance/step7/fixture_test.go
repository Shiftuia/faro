package step7_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

type object = map[string]any

const stamp = "2026-11-26T00:00:00.000000000Z"
const tenantToken = "abcdef01abcdef01abcdef01abcdef01"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}
func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return b
}
func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }
func encode(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return string(b)
}
func hash(text string) contract.SHA256 {
	return contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(text))))
}
func exec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	must(t, err)
}
func value[T any](t *testing.T, db *sql.DB, query string, args ...any) T {
	t.Helper()
	var v T
	must(t, db.QueryRowContext(t.Context(), query, args...).Scan(&v))
	return v
}
func id(n int) string { return fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n) }

type fixture struct {
	db, peer *sql.DB
	cfg      contract.Config
	engine   *engine.Engine
}

// These fixtures stand in for the stop worker after it has sealed submission
// and confirmed there is no job or active unit.
func (f *fixture) reportQuiesced(t *testing.T, stop contract.CommandRecord) {
	t.Helper()
	report := example[contract.EventRecord](t, "event.stage-run-unit-quiesced")
	report.TaskID, report.StageRunID, report.CausationID = stop.TaskID, stop.StageRunID, &stop.ID
	report.Ts = contract.Timestamp(time.Now().UTC().Format(time.RFC3339Nano))
	must(t, f.engine.Submit(t.Context(), report))
	equal(t, value[int](t, f.peer, `SELECT count(*) FROM events WHERE stage_run_id=? AND kind='stage_run.unit_quiesced'
		AND causation_kind='command' AND causation_id=? AND causation_attempt=1`, *stop.StageRunID, stop.ID), 1)
}

func setup(t *testing.T, now func() time.Time) *fixture {
	t.Helper()
	return setupWithMigration(t, now, store.MigrateUp)
}

func setupWithMigration(t *testing.T, now func() time.Time, migrate func(context.Context, *sql.DB) error) *fixture {
	t.Helper()
	return setupWithDeclaration(t, now, migrate, shipped.WorkType(t, "research"))
}

func setupWithDeclaration(t *testing.T, now func() time.Time, migrate func(context.Context, *sql.DB) error, raw []byte) *fixture {
	t.Helper()
	dir := t.TempDir()
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", filepath.Join(dir, "faro.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)")
		must(t, err)
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { must(t, db.Close()) })
		return db
	}
	f := &fixture{db: open(), peer: open(), cfg: example[contract.Config](t, "config.example")}
	exec(t, f.db, "PRAGMA journal_mode=WAL")
	must(t, migrate(t.Context(), f.db))
	shipped.SeedVocabulary(t, f.db)
	f.cfg.Server.RunRoot = contract.AbsPath(dir)
	// Imported broker events and alerts notify the agent sink: the chat takes no per-event notification (task 15686).
	f.cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: "agent", URL: "http://127.0.0.1:9/hooks/faro",
		SecretFile: "/run/faro/webhook.secret"}
	f.cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(dir, "ws"))
	f.cfg.Server.TempRoot = contract.AbsPath(dir)
	f.cfg.Hostres.SessionsFile = contract.AbsPath(filepath.Join(dir, "sessions.json"))
	f.cfg.Hostres.TenantTokenFile = contract.AbsPath(filepath.Join(dir, "token"))
	f.cfg.Hostres.Endpoint = contract.Endpoint("unix://" + filepath.Join(dir, "fake.sock"))
	must(t, os.WriteFile(string(f.cfg.Hostres.TenantTokenFile), []byte(tenantToken), 0600))
	f.cfg.WorkTypesDir = contract.AbsPath(filepath.Join(dir, "declarations"))
	must(t, os.Mkdir(string(f.cfg.WorkTypesDir), 0700))
	files := shipped.WithSchemas(t, map[string][]byte{"research.json": raw})
	shipped.WriteWorkTypes(t, string(f.cfg.WorkTypesDir), files)
	ds, err := worktype.Load(files)
	must(t, err)
	d := ds[0]
	payload := example[contract.EventRecord](t, "event.config-applied").Payload
	payload["work_types"] = []contract.WorkTypeRef{d.Ref}
	payload["config"] = f.cfg
	payload["config_sha256"] = hash(encode(t, f.cfg))
	exec(t, f.db, "INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json) VALUES(?,?,'config.applied','system','engine',?)", id(1), stamp, encode(t, payload))
	exec(t, f.db, "INSERT INTO work_types VALUES(?,?,?,?,?)", d.Ref.SHA256, d.Ref.Name, d.Ref.Version, encode(t, d.Decl), id(1))
	f.engine = engine.New(f.db, f.cfg, skillstest.Pinned(skillstest.Commit40('a')), now, nil)
	return f
}

func (f *fixture) admit(t *testing.T, key string) contract.CommandRecord {
	t.Helper()
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.IdempotencyKey = contract.IdempotencyKey(key)
	_, err := f.engine.CreateTask(t.Context(), f.cfg.Clients[0].Actor, spec, hash(encode(t, spec)))
	must(t, err)
	must(t, f.engine.Schedule(t.Context()))
	return f.claim(t, contract.CommandKindStartJob)
}
func (f *fixture) claim(t *testing.T, kind contract.CommandKind) contract.CommandRecord {
	t.Helper()
	var cmd contract.CommandRecord
	must(t, dispatch.Once(t.Context(), f.db, "9999-12-31T23:59:59.999999999Z", 32, f.engine.ClaimCommandAttempt, func(c contract.CommandRecord, _ int64) error {
		if c.Kind == kind {
			equal(t, cmd.ID, contract.UUID(""))
			cmd = c
		}
		return nil
	}))
	equal(t, cmd.Kind, kind)
	return cmd
}
func runDir(c contract.CommandRecord) string {
	return c.Payload["job"].(object)["paths"].(object)["run_dir"].(string)
}
