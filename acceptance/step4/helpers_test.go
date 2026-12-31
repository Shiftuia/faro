package step4_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
)

func id(n int) contract.UUID {
	return contract.UUID(fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n))
}

type ids struct{ n int }

func (i *ids) Next() contract.UUID { i.n++; return id(i.n) }
func ptr[T any](v T) *T            { return &v }

func at(seconds int) contract.Timestamp {
	t := time.Date(2026, 11, 26, 0, 0, seconds, 0, time.UTC)
	return contract.Timestamp(t.Format("2006-01-02T15:04:05.000000000Z"))
}

func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }

// snapshot is the example config with nothing queued and a host with room for any check.
func snapshot(t *testing.T) queue.Snapshot {
	t.Helper()
	return queue.Snapshot{Now: at(60), Config: example[contract.Config](t, "config.example"), Roles: skillstest.Research(),
		Runs: make(map[contract.UUID]queue.Run), HostRoom: room(256, 1<<20)}
}

// room is what a request for the host's capacity made now would find free.
func room(cpuTokens, memMiB int) *contract.CapacityRow {
	return &contract.CapacityRow{CPUTokens: cpuTokens, MemMiB: memMiB}
}

func candidate(n, seq int, priority contract.PriorityClass) queue.Task {
	return queue.Task{ID: id(n), EnqueueSeq: contract.Seq(seq), EnqueuedAt: at(0),
		PriorityClass: priority, WorkType: "research", Stage: "execute", Role: "research", Tier: "M"}
}

func route(account contract.Key) *contract.Route {
	return &contract.Route{AccountID: account, CLI: "subscription", Model: "primary-model", Effort: "high", Source: "routing_table"}
}

// One current run per task. Task IDs and writer seqs are independent of run IDs.
func run(n int, kind contract.StageKind, state contract.ActiveStageRunState) queue.Run {
	q := candidate(1000+n, n, "p2")
	q.Stage = contract.Key(kind)
	r := queue.Run{Task: q, CreatedSeq: contract.Seq(2000 + n), CreatedAt: at(0), Kind: kind, State: state, Attempt: 1}
	if kind == "deliver" {
		r.RepoID = "second-brain"
	}
	if kind == "execute" && state != "waiting" {
		r.Route = route("primary-account")
	}
	return r
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %#v, want %#v", what, got, want)
	}
}

func encoded(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func evaluate(t *testing.T, s queue.Snapshot) (*queue.Decision, queue.WaitMap) {
	t.Helper()
	before := encoded(t, s)
	d, waits, err := queue.Evaluate(s)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "snapshot after Evaluate", encoded(t, s), before)
	// The registered queue decoder validates each waits element against $defs/wait.
	for entity, list := range waits {
		if len(list) == 0 {
			continue
		}
		page := example[contract.Queue](t, "api.queue-retry-backoff")
		page.StageRuns[0].Waits = list
		if _, err := decode.Decode("faro/api-read.v1#/$defs/queue", []byte(encoded(t, page))); err != nil {
			t.Fatalf("invalid waits for %s: %v", entity, err)
		}
	}
	return d, waits
}

func decision(t *testing.T, d *queue.Decision, waits queue.WaitMap, kind contract.EventKind, taskID contract.UUID, runID *contract.UUID) {
	t.Helper()
	if d == nil {
		t.Fatalf("no %s proposal for %s; waits %v", kind, taskID, waits)
	}
	equal(t, "proposal kind", d.Event.Kind, kind)
	equal(t, "task", d.Event.TaskID, &taskID)
	equal(t, "run", d.Event.StageRunID, runID)
	entity := taskID
	if runID != nil {
		entity = *runID
	}
	if len(waits[entity]) != 0 {
		t.Fatalf("selected %s has blocking waits %v", entity, waits[entity])
	}
}

func waitFor(t *testing.T, waits queue.WaitMap, entity contract.UUID, kind contract.WaitKind) contract.Wait {
	t.Helper()
	i := slices.IndexFunc(waits[entity], func(w contract.Wait) bool { return w.Kind == kind })
	if i < 0 {
		t.Fatalf("%s: want %s, got waits %v", entity, kind, waits[entity])
	}
	return waits[entity][i]
}

func input(seq int, ts contract.Timestamp, kind contract.EventKind, payload any) task.Input {
	return task.Input{Event: contract.EventRecord{Schema: "faro.event.v1", ID: id(10000 + seq),
		Seq: contract.Seq(seq), Ts: ts, Kind: kind, Actor: contract.Actor{Kind: "system", ID: "engine"}}, Payload: payload}
}

func switchSet(seq int, ts contract.Timestamp, kind contract.SwitchKind, value *int, expires *contract.Timestamp) task.Input {
	p := contract.EventPayloadSwitchSet{SwitchID: id(20000 + seq), Kind: kind, Cause: "operator",
		Value: value, ExpiresAt: expires, Reason: "Operator change"}
	in := input(seq, ts, "switch.set", p)
	in.Event.Actor = contract.Actor{Kind: "human", ID: "maintainer"}
	return in
}

func applyOps(t *testing.T, state ops.State, in task.Input, cfg contract.Config, source *ids) ops.Output {
	t.Helper()
	before := encoded(t, state)
	out, err := ops.Apply(state, in, nil, cfg, source)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "state argument after Apply", encoded(t, state), before)
	return out
}

func requireAccepted(t *testing.T, out ops.Output) {
	t.Helper()
	for _, d := range out.Derived {
		if d.Event.Kind == "event.rejected" {
			t.Fatalf("unexpected rejection: %+v", d.Payload)
		}
	}
}

func requireCommandEnvelope(t *testing.T, cmd contract.CommandRecord, in contract.EventRecord) {
	t.Helper()
	equal(t, "command schema", cmd.Schema, "faro.command.v1")
	if cmd.ID == "" {
		t.Fatal("missing command ID")
	}
	equal(t, "command creation time", cmd.CreatedAt, in.Ts)
	equal(t, "causing input", cmd.CausedByEvent, in.ID)
}

func requireSchemaInvalid(t *testing.T, before ops.State, out ops.Output, err error) {
	t.Helper()
	if err != nil {
		equal(t, "output on error", out, ops.Output{})
		return
	}
	equal(t, "state on rejection", out.State, before)
	equal(t, "commands on rejection", len(out.Commands), 0)
	equal(t, "derived events", len(out.Derived), 1)
	equal(t, "rejected event", out.Derived[0].Event.Kind, contract.EventKindEventRejected)
	equal(t, "rejection reason", out.Derived[0].Payload.(contract.EventPayloadEventRejected).ReasonCode, contract.RejectReasonSchemaInvalid)
}

func setSwitch(t *testing.T, s *queue.Snapshot, in task.Input) {
	t.Helper()
	out := applyOps(t, ops.State{Switches: s.Switches}, in, s.Config, &ids{30000})
	requireAccepted(t, out)
	s.Switches = out.State.Switches
}

func researchTask(t *testing.T, s queue.Snapshot, taskID contract.UUID, state contract.TaskState, stage contract.Key) (task.State, task.Env) {
	t.Helper()
	decls, err := worktype.Load(shipped.WorkTypes(t))
	if err != nil {
		t.Fatal(err)
	}
	spec := example[contract.TaskSpec](t, "task-spec.research")
	rec := contract.TaskRecord{ID: taskID, Seq: 10, WorkType: decls[0].Ref, State: state,
		Spec: spec, CurrentStage: ptr(stage), EffectivePriorityClass: spec.PriorityClass,
		Source: contract.Actor{Kind: "human", ID: "reviewer"}, CreatedAt: at(0), UpdatedAt: at(0)}
	return task.State{Task: &task.Task{Record: rec, EnqueueSeq: 10}}, task.Env{Graph: decls[0].Graph, Config: s.Config, Roles: s.Roles}
}
