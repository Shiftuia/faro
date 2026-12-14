package step3_test

// Shared helpers for the Ф3 step 3 acceptance tests. A `world` drives one task through
// task.Apply with explicit times and ids, and runs the oracle (oracle_test.go) after every transition. No clock, no
// regex: time is the input's ts, ids come from counters.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
)

const repoRoot = "../.."

var (
	contractsDir = filepath.Join(repoRoot, "contracts")
	examplesDir  = filepath.Join(contractsDir, "examples")
)

// t0 is the first input time of every world. Scenario times are offsets from it.
var t0 = time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)

func ts(t time.Time) contract.Timestamp { return contract.Timestamp(t.UTC().Format(time.RFC3339)) }

// parseTS reads a timestamp the core produced (RFC 3339, UTC, Z, fractional seconds allowed).
func parseTS(t *testing.T, s contract.Timestamp) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, string(s))
	if err != nil || !strings.HasSuffix(string(s), "Z") {
		t.Fatalf("timestamp %q is not RFC 3339 UTC with Z: %v", s, err)
	}
	return v
}

// canonicalTimestamp formats the expected output timestamp in the fixed 30-character UTC form.
func canonicalTimestamp(t *testing.T, s contract.Timestamp) contract.Timestamp {
	t.Helper()
	return contract.Timestamp(parseTS(t, s).UTC().Format("2006-01-02T15:04:05.000000000Z"))
}

func canonicalInvocation(t *testing.T, inv contract.Invocation) contract.Invocation {
	t.Helper()
	inv.StartedAt = canonicalTimestamp(t, inv.StartedAt)
	if inv.EndedAt != nil {
		inv.EndedAt = ptr(canonicalTimestamp(t, *inv.EndedAt))
	}
	return inv
}

func ptr[T any](v T) *T { return &v }

// ---------------------------------------------------------------- ids

// uuid7 builds a lowercase UUIDv7 (version 7, variant 8) from a namespace and a counter.
func uuid7(ns, n int) contract.UUID {
	return contract.UUID(fmt.Sprintf("0193a1b2-%04x-7000-8000-%012x", ns, n))
}

const (
	nsDerived = 0x0d0d // ids the core asks for (IDSource)
	nsInput   = 0x1111 // input event ids
	nsTask    = 0x7a5c
	nsLease   = 0x1ea5
	nsSession = 0x5e55
	nsGateRnd = 0x9a7e // gate ids that name no gate
	nsRunRnd  = 0x4e4e // run ids that name no run
)

// fakeIDs is the test IDSource: deterministic, and it records what it handed out.
type fakeIDs struct {
	ns     int
	n      int
	issued []contract.UUID
}

func newIDs(ns int) *fakeIDs { return &fakeIDs{ns: ns} }

func (f *fakeIDs) Next() contract.UUID {
	f.n++
	id := uuid7(f.ns, f.n)
	f.issued = append(f.issued, id)
	return id
}

// ---------------------------------------------------------------- repository data

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	return b
}

// decodeAs decodes data strictly with the registry key and returns the value as T (the registry may return T or *T).
func decodeAs[T any](t *testing.T, key string, data []byte) T {
	t.Helper()
	v, err := decode.DecodeWithLimit(key, data, 0)
	if err != nil {
		t.Fatalf("decode %s: %v\n%s", key, err, data)
	}
	switch x := v.(type) {
	case T:
		return x
	case *T:
		return *x
	}
	var zero T
	t.Fatalf("decode %s returned %T, want %T", key, v, zero)
	return zero
}

// validate checks a value against a registry key by marshalling it and decoding it strictly.
func validate(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = decode.DecodeWithLimit(key, b, 0)
	return err
}

// exampleInstance returns the "instance" member of contracts/examples/<name>.
func exampleInstance(t *testing.T, name string) []byte {
	t.Helper()
	var ex struct {
		Instance json.RawMessage `json:"instance"`
	}
	if err := json.Unmarshal(readFile(t, filepath.Join(examplesDir, name)), &ex); err != nil || len(ex.Instance) == 0 {
		t.Fatalf("example %s: %v", name, err)
	}
	return ex.Instance
}

// schemaJSON reads contracts/<file> as generic JSON.
func schemaJSON(t *testing.T, file string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(readFile(t, filepath.Join(contractsDir, file)), &m); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return m
}

func dig(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

// schemaEnum returns the string enum at a path of a contract file (sorted).
func schemaEnum(t *testing.T, file string, path ...string) []string {
	t.Helper()
	def := dig(schemaJSON(t, file), path...).(map[string]any)
	list, ok := def["enum"].([]any)
	if !ok {
		// An open vocabulary: the values core knows.
		list, ok = def["x-faro-known"].([]any)
	}
	if !ok {
		t.Fatalf("%s %v: no enum", file, path)
	}
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

func researchBytes(t *testing.T) []byte { return shipped.WorkType(t, "research") }

// loadResearch exercises the shipped declaration through the loader.
func loadResearch(t *testing.T) worktype.Declaration {
	t.Helper()
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": researchBytes(t)}))
	if err != nil {
		t.Fatalf("worktype.Load(research.json): %v", err)
	}
	if len(decls) != 1 || decls[0].Graph == nil {
		t.Fatalf("worktype.Load returned %d declarations (graph %v)", len(decls), decls)
	}
	return decls[0]
}

// researchResults are the result schemas the shipped research graph holds, as graph.New takes them.
func researchResults(t *testing.T) []graph.Result {
	t.Helper()
	r, ok := loadResearch(t).Graph.Result("execute")
	if !ok {
		t.Fatal("the research graph holds no result schema for execute")
	}
	return []graph.Result{r}
}

func exampleConfig(t *testing.T) contract.Config {
	t.Helper()
	return decodeAs[contract.Config](t, "faro/config.v1", exampleInstance(t, "config.example.json"))
}

// newEnv is the research declaration with the example config and the research role, also as dev, at the
// agent-skills commit; mutate the result for other settings.
func newEnv(t *testing.T) task.Env {
	t.Helper()
	cfg := exampleConfig(t)
	var patch struct {
		Decision []string `json:"decision"`
		Failure  []string `json:"failure"`
	}
	patch.Decision = []string{maintainer.ID, reviewer.ID}
	patch.Failure = []string{maintainer.ID, reviewer.ID}
	if err := json.Unmarshal(mustJSON(t, map[string]any{"allowed_actors": patch}), &cfg.Gates); err != nil {
		t.Fatal(err)
	}
	return task.Env{Graph: loadResearch(t).Graph, Config: cfg,
		AgentSkillsCommit: contract.GitSHA(strings.Repeat("a", 40)),
		Roles:             map[string]contract.RoleBridge{"research": skillstest.RO("research"), "dev": skillstest.RO("research")}}
}

// declarationWith loads research.json after edit modifies its generic JSON (a deep copy).
func declarationWith(t *testing.T, edit func(d map[string]any)) (*graph.Graph, error) {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(researchBytes(t), &d); err != nil {
		t.Fatal(err)
	}
	edit(d)
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": mustJSON(t, d)}))
	if err != nil {
		return nil, err
	}
	return decls[0].Graph, nil
}

// ---------------------------------------------------------------- the world

// world drives one task. It keeps the state, the input clock and seq, the ids the core handed out, and the open
// commands per run (for causation), and it runs the oracle after every Apply.
type world struct {
	t        *testing.T
	env      task.Env
	state    task.State
	now      time.Time
	seq      int
	inputs   int
	ids      *fakeIDs
	taskID   contract.UUID
	startJob map[contract.UUID]contract.UUID // run → its start_job command id
	stopJob  map[contract.UUID]contract.UUID // run → its stop_job command id
	leases   int
	sigs     int
	log      []string // what happened, for failure messages
}

func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldEnv(t, newEnv(t))
}

func newWorldEnv(t *testing.T, env task.Env) *world {
	return &world{t: t, env: env, now: t0, seq: 100, ids: newIDs(nsDerived), taskID: uuid7(nsTask, 1),
		startJob: map[contract.UUID]contract.UUID{}, stopJob: map[contract.UUID]contract.UUID{}}
}

// clone copies the world so a test can branch (the state is deep-copied through JSON).
func (w *world) clone() *world {
	c := *w
	c.state = cloneState(w.t, w.state)
	c.ids = &fakeIDs{ns: w.ids.ns, n: w.ids.n, issued: slices.Clone(w.ids.issued)}
	c.startJob = map[contract.UUID]contract.UUID{}
	c.stopJob = map[contract.UUID]contract.UUID{}
	for k, v := range w.startJob {
		c.startJob[k] = v
	}
	for k, v := range w.stopJob {
		c.stopJob[k] = v
	}
	c.log = slices.Clone(w.log)
	return &c
}

func cloneState(t *testing.T, s task.State) task.State {
	t.Helper()
	var c task.State
	if err := json.Unmarshal(mustJSON(t, s), &c); err != nil {
		t.Fatalf("clone state: %v", err)
	}
	return c
}

func (w *world) advance(d time.Duration) { w.now = w.now.Add(d) }

// envelope builds the next input envelope at w.now.
func (w *world) envelope(kind contract.EventKind, run *contract.UUID, actor contract.Actor) contract.EventRecord {
	w.seq++
	w.inputs++
	return contract.EventRecord{Schema: "faro.event.v1", ID: uuid7(nsInput, w.inputs), Seq: contract.Seq(w.seq),
		Ts: ts(w.now), Kind: kind, TaskID: ptr(w.taskID), StageRunID: run, Actor: actor}
}

var (
	reviewer   = contract.Actor{Kind: "human", ID: "reviewer"}
	maintainer = contract.Actor{Kind: "human", ID: "maintainer"}
	system     = contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	worker     = contract.Actor{Kind: contract.ActorKindSystem, ID: "worker"}
	agent      = contract.Actor{Kind: contract.ActorKindAgent, ID: "agent"}
)

// result is one Apply with its input, for checks.
type result struct {
	in     task.Input
	before task.State
	out    task.Output
	err    error
}

// try applies an input without asserting acceptance; the oracle still runs. On success the state advances.
func (w *world) try(in task.Input) result {
	w.t.Helper()
	before := cloneState(w.t, w.state)
	out, err := checkedApply(w.t, w.state, in, w.env, w.ids, w.log)
	r := result{in: in, before: before, out: out, err: err}
	if err != nil {
		return r
	}
	w.log = append(w.log, describe(in, out))
	w.state = out.State
	for _, c := range out.Commands {
		if c.Record.StageRunID == nil {
			continue
		}
		switch c.Record.Kind {
		case contract.CommandKindStartJob:
			w.startJob[*c.Record.StageRunID] = c.Record.ID
		case contract.CommandKindStopJob:
			w.stopJob[*c.Record.StageRunID] = c.Record.ID
		case contract.CommandKindRunMaintenance, contract.CommandKindSendNotification:
		}
	}
	return r
}

// accept applies an input that must be accepted (no error, no rejection).
func (w *world) accept(in task.Input) result {
	w.t.Helper()
	r := w.try(in)
	if r.err != nil {
		w.t.Fatalf("%s: unexpected error %v\nhistory:\n%s", in.Event.Kind, r.err, strings.Join(w.log, "\n"))
	}
	if rej := rejection(r.out); rej != nil {
		w.t.Fatalf("%s rejected (%s)\nhistory:\n%s", in.Event.Kind, rej.ReasonCode, strings.Join(w.log, "\n"))
	}
	return r
}

// reject applies an input that must be rejected with one of the reasons.
func (w *world) reject(in task.Input, reasons ...contract.RejectReason) result {
	w.t.Helper()
	r := w.try(in)
	if r.err != nil {
		w.t.Fatalf("%s: error %v, want a rejection %v", in.Event.Kind, r.err, reasons)
	}
	rej := rejection(r.out)
	if rej == nil {
		w.t.Fatalf("%s accepted, want a rejection %v\nhistory:\n%s", in.Event.Kind, reasons, strings.Join(w.log, "\n"))
	} else if !slices.Contains(reasons, rej.ReasonCode) {
		w.t.Fatalf("%s rejected with %s, want one of %v", in.Event.Kind, rej.ReasonCode, reasons)
	}
	return r
}

func describe(in task.Input, out task.Output) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "  %s %s", in.Event.Ts, in.Event.Kind)
	if rej := rejection(out); rej != nil {
		fmt.Fprintf(&b, " → rejected %s", rej.ReasonCode)
		return b.String()
	}
	if out.State.Task != nil {
		fmt.Fprintf(&b, " → task %s", out.State.Task.Record.State)
	}
	for _, r := range out.State.Runs {
		fmt.Fprintf(&b, " [%s#%d %s]", r.Record.Stage, r.Record.Attempt, r.Record.State)
	}
	for _, d := range out.Derived {
		fmt.Fprintf(&b, " +%s", d.Event.Kind)
	}
	for _, c := range out.Commands {
		fmt.Fprintf(&b, " !%s", c.Record.Kind)
	}
	return b.String()
}

func rejection(out task.Output) *contract.EventPayloadEventRejected {
	for _, d := range out.Derived {
		if p, ok := d.Payload.(contract.EventPayloadEventRejected); ok {
			return &p
		}
	}
	return nil
}

// ---------------------------------------------------------------- state access

func (w *world) task() contract.TaskRecord {
	w.t.Helper()
	if w.state.Task == nil {
		w.t.Fatal("no task")
	}
	return w.state.Task.Record
}

// run returns the run with an id.
func (w *world) run(id contract.UUID) contract.StageRunRecord {
	w.t.Helper()
	if r := w.find(id); r != nil {
		return *r
	}
	w.t.Fatalf("no run %s", id)
	return contract.StageRunRecord{}
}

// find returns the run with an id, or nil (inputs may name a run that does not exist).
func (w *world) find(id contract.UUID) *contract.StageRunRecord {
	for i := range w.state.Runs {
		if w.state.Runs[i].Record.ID == id {
			return &w.state.Runs[i].Record
		}
	}
	return nil
}

// kindOf is the run's stage kind; execute for a run that does not exist.
func (w *world) kindOf(id contract.UUID) contract.StageKind {
	if r := w.find(id); r != nil {
		return r.Kind
	}
	return contract.StageKindExecute
}

func (w *world) runGen(id contract.UUID) int {
	for _, r := range w.state.Runs {
		if r.Record.ID == id {
			return r.CapacityGen
		}
	}
	return -1
}

// last returns the newest run's id.
func (w *world) last() contract.UUID {
	w.t.Helper()
	if len(w.state.Runs) == 0 {
		w.t.Fatal("no runs")
	}
	return w.state.Runs[len(w.state.Runs)-1].Record.ID
}

func (w *world) openGate() *contract.GateRecord {
	for i := range w.state.Gates {
		if w.state.Gates[i].State == contract.GateStateOpen {
			return &w.state.Gates[i]
		}
	}
	return nil
}

func (w *world) lastGate() contract.GateRecord {
	w.t.Helper()
	if len(w.state.Gates) == 0 {
		w.t.Fatal("no gates")
	}
	return w.state.Gates[len(w.state.Gates)-1]
}

func derivedOf[T any](out task.Output) []T {
	var list []T
	for _, d := range out.Derived {
		if p, ok := d.Payload.(T); ok {
			list = append(list, p)
		}
	}
	return list
}

func kindsOf(out task.Output) (events []string, commands []string) {
	for _, d := range out.Derived {
		events = append(events, string(d.Event.Kind))
	}
	for _, c := range out.Commands {
		commands = append(commands, string(c.Record.Kind))
	}
	slices.Sort(events)
	slices.Sort(commands)
	return events, commands
}
