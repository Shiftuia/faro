package kfix_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

const at = "2026-11-26T10:00:00.000000000Z"

var hash = strings.Repeat("a", 64)

func ptr[T any](v T) *T { return &v }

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

func instance(t *testing.T, file string) json.RawMessage {
	t.Helper()
	example := readJSON[struct{ Instance json.RawMessage }](t, repoFile(t, "contracts/examples/"+file+".json"))
	if len(example.Instance) == 0 {
		t.Fatalf("missing instance in %s", file)
	}
	return example.Instance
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

// taskFixture drives core/task.Apply with typed inputs and a deterministic clock and ID source.
type testIDs int

func (ids *testIDs) Next() contract.UUID {
	*ids = *ids + 1
	return contract.UUID(uuid(int(*ids)))
}

type taskFixture struct {
	t       *testing.T
	env     task.Env
	state   task.State
	seq     int
	ids     testIDs
	command contract.UUID
}

func newTaskFixture(t *testing.T) *taskFixture {
	t.Helper()
	decls, err := worktype.Load(map[string][]byte{"research.json": repoFile(t, "config/work-types/research.json")})
	if err != nil || len(decls) != 1 {
		t.Fatalf("load research declaration: %v", err)
	}
	cfg := readJSON[contract.Config](t, instance(t, "config.example"))
	f := &taskFixture{
		t: t, ids: 1000, seq: 100,
		env: task.Env{Graph: decls[0].Graph, Config: cfg, AgentSkillsCommit: contract.GitSHA(strings.Repeat("a", 40))},
	}
	example := readJSON[struct {
		Payload contract.EventPayloadTaskSubmitted
	}](t, instance(t, "event.task-submitted"))
	example.Payload.WorkType = decls[0].Ref
	f.apply(contract.EventKindTaskSubmitted, nil, example.Payload)
	return f
}

func (f *taskFixture) apply(kind contract.EventKind, run *contract.UUID, payload any) task.Output {
	f.t.Helper()
	f.seq++
	ts := time.Date(2026, 11, 26, 10, 0, f.seq-101, 0, time.UTC).Format(time.RFC3339)
	event := contract.EventRecord{Schema: "faro.event.v1", ID: contract.UUID(uuid(f.seq)), Seq: contract.Seq(f.seq),
		Ts: contract.Timestamp(ts), Kind: kind, TaskID: ptr(contract.UUID(uuid(2))), StageRunID: run,
		Actor: contract.Actor{Kind: contract.ActorKindSystem, ID: "acceptance"}}
	if p, ok := payload.(contract.EventPayloadTaskSubmitted); ok {
		event.Actor = contract.Actor{Kind: contract.ActorKindRandy, ID: "randy"}
		event.IdempotencyKey = &p.Spec.IdempotencyKey
	}
	if kind == contract.EventKindStageRunStarted || kind == contract.EventKindStageRunEnded {
		event.CausationID = &f.command
		event.CausationKind = ptr(contract.EventRecordCausationKindCommand)
		event.CausationAttempt = ptr(1)
	}
	out, err := task.Apply(f.state, task.Input{Event: event, Payload: payload}, f.env, &f.ids)
	if err != nil {
		f.t.Fatalf("Apply %s: %v", kind, err)
	}
	for _, derived := range out.Derived {
		if rejection, ok := derived.Payload.(contract.EventPayloadEventRejected); ok {
			f.t.Fatalf("Apply %s rejected: %+v", kind, rejection)
		}
	}
	f.state = out.State
	return out
}

func (f *taskFixture) claim() task.Output {
	f.t.Helper()
	return f.apply(contract.EventKindTaskClaimed, nil, contract.EventPayloadTaskClaimed{Stage: "execute"})
}

// admit admits the newest run and returns its start_job job.
func (f *taskFixture) admit() contract.Job {
	f.t.Helper()
	run := f.state.Runs[len(f.state.Runs)-1].Record
	payload := contract.EventPayloadStageRunAdmitted{}
	if run.Kind == contract.StageKindExecute {
		payload.Route = &contract.Route{CLI: contract.CLIClaude, Model: "claude-opus-5-5", Effort: contract.EffortHigh,
			AccountID: "claude-max", Source: contract.RouteSourceRoutingTable}
	} else {
		payload.RepoLease = &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"}
	}
	out := f.apply(contract.EventKindStageRunAdmitted, &run.ID, payload)
	for _, command := range out.Commands {
		if p, ok := command.Payload.(contract.CommandPayloadStartJob); ok {
			f.command = command.Record.ID
			return p.Job
		}
	}
	f.t.Fatal("admission produced no start_job")
	return contract.Job{}
}

func (f *taskFixture) start() contract.Job {
	f.t.Helper()
	job := f.admit()
	example := readJSON[struct {
		Payload contract.EventPayloadStageRunStarted
	}](f.t, instance(f.t, "event.stage-run-started"))
	p := example.Payload
	hex := strings.ReplaceAll(string(job.StageRunID), "-", "")
	p.Unit = "faro-R" + hex + ".service"
	p.RunDir = contract.RelPath("runs/" + hex)
	p.WorkspacePath = ptr(contract.AbsPath("/tmp/faro-ws/" + hex))
	p.HostresLease.RequestID = string(f.command)
	f.apply(contract.EventKindStageRunStarted, &job.StageRunID, p)
	return job
}

func (f *taskFixture) ended(run contract.UUID, payload contract.EventPayloadStageRunEnded) task.Output {
	f.t.Helper()
	return f.apply(contract.EventKindStageRunEnded, &run, payload)
}

// runningFixture returns a fixture with attempt 1 started and its run ID.
func runningFixture(t *testing.T) (*taskFixture, contract.UUID) {
	t.Helper()
	f := newTaskFixture(t)
	f.claim()
	f.start()
	return f, f.state.Runs[0].Record.ID
}

func succeededReport(t *testing.T) contract.EventPayloadStageRunEnded {
	t.Helper()
	return readJSON[struct {
		Payload contract.EventPayloadStageRunEnded
	}](t, instance(t, "event.stage-run-ended-succeeded")).Payload
}

// withCost returns the example report with the given invocation costs (invocation n has cost costs[n-1]).
// An empty string means a null cost.
func withCost(t *testing.T, costs ...string) contract.EventPayloadStageRunEnded {
	t.Helper()
	p := succeededReport(t)
	base := p.Invocations[0]
	p.Invocations = nil
	for i, c := range costs {
		inv := base
		inv.N = i + 1
		inv.Usage.CostUSD = nil
		if c != "" {
			d := contract.Decimal(c)
			inv.Usage.CostUSD = &d
		}
		p.Invocations = append(p.Invocations, inv)
	}
	return p
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	exec(t, db, "PRAGMA foreign_keys = ON")
	up, _, ok := strings.Cut(string(repoFile(t, "db/migrations/0001_init.sql")), "-- +goose Down")
	if !ok {
		t.Fatal("missing goose Down marker")
	}
	exec(t, db, up)
	return db
}

func exec(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatalf("execute SQL: %v\n%s", err, statement)
	}
}

// insertInvocations stores the records the way a commit would, so the invocations CHECK constraints apply.
func insertInvocations(t *testing.T, invs []contract.Invocation) {
	t.Helper()
	db := openDB(t)
	exec(t, db, `INSERT INTO events (id, ts, kind, actor_kind, actor_id, payload_json) VALUES (?, ?, 'config.applied', 'system', 'acceptance', '{}')`, uuid(1), at)
	exec(t, db, `INSERT INTO work_types (sha256, name, version, declaration_json, applied_event_id) VALUES (?, 'research', 1, '{}', ?)`, hash, uuid(1))
	exec(t, db, `INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json,
		title, work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at)
		VALUES (?, 1, 'randy', 'acceptance', 'submit', ?, '{}', 'Research', ?, 'p2', 'S', 'running', ?, 1, ?, ?)`,
		uuid(2), hash, hash, at, at, at)
	exec(t, db, `INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at)
		VALUES (?, ?, 'execute', 'execute', 1, 'running', 1, ?)`, uuid(3), uuid(2), at)
	for _, inv := range invs {
		var cost any
		if inv.Usage.CostUSD != nil {
			cost = string(*inv.Usage.CostUSD)
		}
		exec(t, db, `INSERT INTO invocations (stage_run_id, n, kind, started_at, terminal_event,
			input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, usage_partial,
			stdout_sha256, stdout_bytes, stderr_sha256, stderr_bytes, event_id)
			VALUES (?, ?, 'initial', ?, 1, 0, 0, 0, 0, ?, 0, ?, 0, ?, 0, ?)`,
			uuid(3), inv.N, at, cost, hash, hash, uuid(1))
	}
}
