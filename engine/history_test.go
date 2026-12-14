package engine

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

const (
	historyTask = "0193a1b2-c3d4-7e5f-8a9b-000000000001"
	historyTS   = "2026-12-01T10:00:00.000000000Z"
)

// storedDeclaration is the shipped research declaration as a release stored it, after edit:
// read from the repository so the test follows today's schema.
func storedDeclaration(t *testing.T, edit func(decl map[string]any, stage map[string]any)) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "config", "work-types", "research.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decl map[string]any
	if err := json.Unmarshal(raw, &decl); err != nil {
		t.Fatal(err)
	}
	edit(decl, decl["stages"].([]any)[0].(map[string]any))
	out, err := json.Marshal(decl)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// withRemovedFields adds a top-level member and a stage member (network, dropped in v0.19.0) that
// an earlier release stored and today's faro/work-type.v2 no longer declares.
func withRemovedFields(decl, stage map[string]any) {
	decl["retired_top_level"] = true
	stage["network"] = "none"
}

// historyConfig is the least config the queue's evaluator accepts.
var historyConfig = contract.Config{Limits: contract.ConfigLimits{AgentSlots: 1, AgingS: 60}}

const historySpec = `{"schema":"faro.task-spec.v1","idempotency_key":"k1","title":"Old task","brief_md":"b",
"work_type":"research","acceptance":[{"n":1,"text":"t"}],"repos":[{"repo_id":"hostres","kind":"primary"}],
"priority_class":"p2","tier":"S"}`

// historyDB is a store holding one queued task pinned to declaration, as a past release wrote it.
func historyDB(t *testing.T, declaration string) *sql.DB {
	t.Helper()
	ctx := t.Context()
	db, err := store.OpenWriter(ctx, filepath.Join(t.TempDir(), "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.MigrateUp(ctx, db); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 64)
	schema, err := os.ReadFile(filepath.Join("..", "config", "work-types", "schemas", "result.research.v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO ref_event_kinds(value, origin, added_seq) VALUES ('config.applied', 'fixture', 1)`, nil},
		{`INSERT INTO events(id, ts, kind, actor_kind, actor_id, payload_json)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000099', ?, 'config.applied', 'system', 'engine', '{}')`, []any{historyTS}},
		{`INSERT INTO result_schemas(id, sha256, schema_json, origin, added_seq)
 VALUES ('faro/result.research.v2', ?, ?, 'fixture', 1)`, []any{strings.Repeat("b", 64), string(schema)}},
		{`INSERT INTO work_types VALUES (?, 'research', 6, ?, '0193a1b2-c3d4-7e5f-8a9b-000000000099')`, []any{sha, declaration}},
		{`INSERT INTO tasks(id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title,
 work_type_sha256, priority_class, tier, primary_repo, state, enqueued_at, enqueue_seq, created_at, updated_at)
 VALUES (?, 1, 'human', 'owner', 'k1', ?, ?, 'Old task', ?, 'p2', 'S', 'hostres', 'queued', ?, 1, ?, ?)`,
			[]any{historyTask, sha, historySpec, sha, historyTS, historyTS, historyTS}},
	} {
		if _, err := db.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
	return db
}

func wantPipeline(t *testing.T, read string, pipeline []contract.PipelineNode) {
	t.Helper()
	if len(pipeline) != 2 || pipeline[0].Stage != "execute" || pipeline[1].Stage != "deliver" {
		t.Fatalf("%s pipeline = %+v, want execute then deliver", read, pipeline)
	}
}

// withoutIntake drops intake, a member today's faro/work-type.v2 requires and no read of a
// pipeline uses.
func withoutIntake(decl, _ map[string]any) { delete(decl, "intake") }

func TestReadsOfATaskPinnedToAnOldDeclarationIgnoreRemovedFields(t *testing.T) {
	wantWholeReads(t, withRemovedFields)
}

func TestReadsOfATaskPinnedToAnOldDeclarationIgnoreMissingMembers(t *testing.T) {
	t.Run("missing intake", func(t *testing.T) { wantWholeReads(t, withoutIntake) })
	t.Run("missing intake, removed fields", func(t *testing.T) {
		wantWholeReads(t, func(decl, stage map[string]any) {
			withoutIntake(decl, stage)
			withRemovedFields(decl, stage)
		})
	})
}

// wantWholeReads expects the list, the queue and the detail of a task pinned to the shipped research
// declaration after edit to read its whole pipeline, unmarked.
func wantWholeReads(t *testing.T, edit func(decl, stage map[string]any)) {
	t.Helper()
	db := historyDB(t, storedDeclaration(t, edit))
	ctx := t.Context()

	list, err := TaskList(ctx, db, TaskListQuery{Limit: 20})
	if err != nil {
		t.Fatalf("task list: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].PipelineUnavailable != nil {
		t.Fatalf("task list = %+v, want the one task with its pipeline", list.Items)
	}
	wantPipeline(t, "task list", list.Items[0].Pipeline)

	q, err := Queue(ctx, db, historyConfig, historyTS, Live{})
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	if len(q.Tasks) != 1 || q.Tasks[0].Task.PipelineUnavailable != nil {
		t.Fatalf("queue = %+v, want the one queued task with its pipeline", q.Tasks)
	}
	wantPipeline(t, "queue", q.Tasks[0].Task.Pipeline)

	detail, found, err := TaskDetail(ctx, db, historyConfig, historyTS, historyTask)
	if err != nil || !found {
		t.Fatalf("task detail: found=%v err=%v", found, err)
	}
	if detail.PipelineUnavailable != nil {
		t.Fatalf("task detail marks its pipeline unavailable: %+v", detail.PipelineUnavailable)
	}
	wantPipeline(t, "task detail", detail.Pipeline)
}

// wantUnavailable expects a read's pipeline marked unavailable, with a reason, and empty.
func wantUnavailable(t *testing.T, read string, marker *contract.PipelineUnavailable, pipeline []contract.PipelineNode) {
	t.Helper()
	if marker == nil || marker.Reason == "" {
		t.Fatalf("%s marker = %+v, want a reason", read, marker)
	}
	if len(pipeline) != 0 {
		t.Fatalf("%s pipeline = %+v, want none beside the marker", read, pipeline)
	}
}

func TestReadsOfATaskPinnedToABrokenDeclarationMarkItsPipelineUnavailable(t *testing.T) {
	// The stage lost its kind: no release ever stored that, and the pipeline needs it.
	db := historyDB(t, storedDeclaration(t, func(decl, stage map[string]any) {
		withRemovedFields(decl, stage)
		delete(stage, "kind")
	}))
	ctx := t.Context()

	list, err := TaskList(ctx, db, TaskListQuery{Limit: 20})
	if err != nil {
		t.Fatalf("task list over a broken declaration: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("task list = %+v, want the one task", list.Items)
	}
	wantUnavailable(t, "task list", list.Items[0].PipelineUnavailable, list.Items[0].Pipeline)

	q, err := Queue(ctx, db, historyConfig, historyTS, Live{})
	if err != nil {
		t.Fatalf("queue over a broken declaration: %v", err)
	}
	for _, e := range q.Tasks {
		wantUnavailable(t, "queue", e.Task.PipelineUnavailable, e.Task.Pipeline)
	}

	detail, found, err := TaskDetail(ctx, db, historyConfig, historyTS, historyTask)
	if err != nil || !found {
		t.Fatalf("task detail over a broken declaration: found=%v err=%v", found, err)
	}
	wantUnavailable(t, "task detail", detail.PipelineUnavailable, detail.Pipeline)
}

// A start job an earlier release stored is what a restart's manifest repair reads back.
func TestBrokerRunReadsAStartJobWithARemovedField(t *testing.T) {
	db := historyDB(t, storedDeclaration(t, withRemovedFields))
	ctx := t.Context()
	raw, err := os.ReadFile(filepath.Join("..", "contracts", "examples", "command.start-job.json"))
	if err != nil {
		t.Fatal(err)
	}
	var example struct {
		Instance struct {
			Payload map[string]any `json:"payload"`
		} `json:"instance"`
	}
	if err := json.Unmarshal(raw, &example); err != nil {
		t.Fatal(err)
	}
	example.Instance.Payload["job"].(map[string]any)["network"] = "none"
	payload, err := json.Marshal(example.Instance.Payload)
	if err != nil {
		t.Fatal(err)
	}
	const run = "0193a1b2-c3d4-7e5f-8a9b-000000000002"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO ref_stage_kinds(value, origin, added_seq) VALUES ('execute', 'fixture', 1)`, nil},
		{`INSERT INTO stage_runs(id, task_id, stage, kind, attempt, created_seq, state, created_at)
 VALUES (?, ?, 'execute', 'execute', 1, 1, 'waiting', ?)`, []any{run, historyTask, historyTS}},
		{`INSERT INTO outbox(id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, created_at)
 VALUES ('0193a1b2-c3d4-7e5f-8a9b-000000000003', 'start_job', ?, ?, '0193a1b2-c3d4-7e5f-8a9b-000000000099', ?, 'pending', ?)`,
			[]any{historyTask, run, string(payload), historyTS}},
	} {
		if _, err := db.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
	got, err := New(db, historyConfig, researchRoles(contract.GitSHA(strings.Repeat("c", 40))), fixedClock, nil).BrokerRun(ctx, run)
	if err != nil {
		t.Fatalf("broker run: %v", err)
	}
	if got.Job == nil || got.Job.Stage != "execute" {
		t.Fatalf("broker run job = %+v, want the stored execute job", got.Job)
	}
}

func fixedClock() time.Time { return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) }
