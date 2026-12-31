package step12_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// pipelineFixture pins the shipped research and a dev.repo-lite whose stages
// and edges are listed in reverse, so declaration order is not graph order.
func pipelineFixture(t *testing.T) *fixture {
	t.Helper()
	files := shipped.AllWorkTypes(t)
	var dev object
	must(t, json.Unmarshal(files["dev.repo-lite.json"], &dev))
	slices.Reverse(dev["stages"].([]any))
	slices.Reverse(dev["edges"].([]any))
	files["dev.repo-lite.json"] = []byte(encoded(t, dev))
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	// The row config load requires for a work type with a check stage.
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 6, MemMiB: 7168}
	f := setupWithDeclarations(t, cfg, files)
	shipped.SeedAllResultSchemas(t, f.db)
	write(t, f.db, "INSERT INTO ref_outcome_codes (value, origin, added_seq) VALUES ('checked', 'fixture', 1) ON CONFLICT DO NOTHING")
	return f
}

// stage is one stored run of a task: its stage id and kind, attempt, state
// and, when failed, failure class.
type stage struct {
	id, kind       string
	attempt        int
	state, failure string
	runningS       int
	invs           []invSeed
}

// seedTask stores task n of a work type with its runs in order. A done or
// cancelled task closes at minute with its outcome code and delivery ref
// (nil for none).
func (f *fixture) seedTask(t *testing.T, n int, workType contract.Key, state string, runs ...stage) contract.UUID {
	t.Helper()
	current := ""
	if len(runs) > 0 {
		current = runs[len(runs)-1].id
	}
	stored := state
	if state == "done" || state == "cancelled" {
		stored = "running"
	}
	f.task(t, f.db, n, stored, current, "p2", nil, f.types[workType].Ref)
	for i, r := range runs {
		s := runSeed{n: n*10 + i, task: n, attempt: r.attempt, stage: r.id, kind: r.kind, state: r.state,
			failure: r.failure, runningS: r.runningS, invs: r.invs}
		switch r.state {
		case "succeeded", "failed", "stopped":
			s.ended = minute
		case "running", "stopping":
			s.started = epoch
		case "waiting":
			if r.attempt > 1 {
				due := contract.Timestamp(minute)
				s.retry = &due
			}
		}
		f.seedRun(t, s)
	}
	return contract.UUID(id(n))
}

// closeTask ends task n with an outcome at minute.
func (f *fixture) closeTask(t *testing.T, n int, state, code string, deliveryRef any) {
	t.Helper()
	outcome := object{"code": code, "delivery_ref": deliveryRef, "gate_id": nil}
	write(t, f.db, "UPDATE tasks SET state=?, outcome_code=?, outcome_json=?, closed_at=?, updated_at=? WHERE id=?",
		state, code, encoded(t, outcome), minute, minute, id(n))
}

// openGate opens a gate of kind on task n, naming run (0 for none), with a
// deadline (nil for none), and blocks the task.
func (f *fixture) openGate(t *testing.T, n int, kind string, run int, deadline any) contract.UUID {
	t.Helper()
	g := example[contract.GateRecord](t, "gate."+kind)
	g.ID, g.TaskID, g.StageRunID, g.Context.StageRunID = contract.UUID(id(n+5000)), contract.UUID(id(n)), nil, nil
	var runID any
	if run != 0 {
		rid := contract.UUID(id(run))
		g.StageRunID, g.Context.StageRunID, runID = &rid, &rid, rid
	}
	actors := []string{f.cfg.Clients[0].Actor.ID}
	opened := id(n + 6000)
	payload := object{"gate_id": g.ID, "kind": g.Kind, "options": g.Options, "context": g.Context, "allowed_actors": actors,
		"deadline": deadline, "default_option": g.DefaultOption, "question": g.Question}
	write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'gate.opened',?,?,'system','engine','event',?,?)`, opened, minute, id(n), runID, id(n+1000), encoded(t, payload))
	write(t, f.db, `INSERT INTO gates(id,task_id,stage_run_id,kind,state,question,options_json,default_option,deadline,allowed_actors_json,context_json,opened_event_id,opened_at)
 VALUES(?,?,?,?,'open',?,?,?,?,?,?,?,?)`, g.ID, id(n), runID, kind, g.Question, encoded(t, g.Options), g.DefaultOption, deadline,
		encoded(t, actors), encoded(t, g.Context), opened, minute)
	write(t, f.db, "UPDATE tasks SET state='blocked' WHERE id=?", id(n))
	return g.ID
}

// node is one expected pipeline node; state and failure "" mean null.
func node(stageID, kind, state string, attempt int, failure string) object {
	o := object{"stage": stageID, "kind": kind, "state": nil, "attempt": json.Number(strconv.Itoa(attempt)), "last_failure_class": nil}
	if state != "" {
		o["state"] = state
	}
	if failure != "" {
		o["last_failure_class"] = failure
	}
	return o
}

// item is the /v1/tasks summary of a task.
func item(t *testing.T, page object, task contract.UUID) object {
	t.Helper()
	return find(t, page["items"], "id", string(task))
}

// wantPipeline compares a task's summary and detail pipelines with the
// expected nodes.
func wantPipeline(t *testing.T, summary, detail object, nodes ...object) {
	t.Helper()
	expected := encoded(t, nodes)
	if got := encoded(t, summary["pipeline"]); got != expected {
		t.Fatalf("summary pipeline\n got %s\nwant %s", got, expected)
	}
	if got := encoded(t, detail["pipeline"]); got != expected {
		t.Fatalf("detail pipeline\n got %s\nwant %s", got, expected)
	}
}

// TestTaskListCarriesPipelineInGraphOrder pins AC-1: the pipeline follows the
// graph from entry, each stage's edges in declaration order and each stage
// once, never the order the declaration lists its stages in.
func TestTaskListCarriesPipelineInGraphOrder(t *testing.T) {
	t.Run("order function", func(t *testing.T) {
		to := func(s string) contract.EdgeTo { k := contract.Key(s); return contract.EdgeTo{Stage: &k} }
		decision := contract.GateKindDecision
		end := contract.OutcomeCode("delivered")
		decl := contract.WorkType{Entry: "a"}
		for _, s := range []string{"f", "e", "d", "c", "b", "a"} {
			decl.Stages = append(decl.Stages, contract.WorkTypeStage{ID: contract.Key(s), Kind: contract.StageKindExecute})
		}
		decl.Edges = []contract.Edge{
			{From: "b", On: "back", To: to("a")},
			{From: "a", On: "blocked", To: contract.EdgeTo{Gate: &decision}},
			{From: "a", On: "x", To: to("c")},
			{From: "a", On: "y", To: to("b")},
			{From: "c", On: "z", To: to("d")},
			{From: "b", On: "w", To: to("e")},
			{From: "b", On: "v", To: to("c")},
			{From: "e", On: "done", To: contract.EdgeTo{End: &end}},
		}
		// Breadth first: a, then a's targets c and b, then c's d and b's e; f is
		// reached by no edge and comes last.
		want(t, encoded(t, graph.Order(decl)), `["a","c","b","d","e","f"]`)
	})

	f := pipelineFixture(t)
	research := f.seedTask(t, 10, "research", "queued")
	dev := f.seedTask(t, 11, "dev.repo-lite", "queued")
	h := f.reads(at(minute))
	page := read(t, h, "/v1/tasks", schemaTaskList)
	wantPipeline(t, item(t, page, research), read(t, h, "/v1/tasks/"+string(research), schemaTask),
		node("execute", "execute", "", 0, ""), node("deliver", "deliver", "", 0, ""))
	wantPipeline(t, item(t, page, dev), read(t, h, "/v1/tasks/"+string(dev), schemaTask),
		node("implement", "execute", "", 0, ""), node("check", "check", "", 0, ""), node("deliver", "deliver", "", 0, ""))
}

// TestPipelineNodeIsLatestAttemptWithLastFailure pins AC-2: a node shows its
// stage's highest attempt and that attempt's state, and the class of its
// latest failed attempt, kept after a later attempt succeeds.
func TestPipelineNodeIsLatestAttemptWithLastFailure(t *testing.T) {
	f := pipelineFixture(t)
	retrying := f.seedTask(t, 20, "research", "running",
		stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "limit"},
		stage{id: "execute", kind: "execute", attempt: 2, state: "failed", failure: "transient"},
		stage{id: "execute", kind: "execute", attempt: 3, state: "waiting"})
	recovered := f.seedTask(t, 21, "research", "running",
		stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "limit"},
		stage{id: "execute", kind: "execute", attempt: 2, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "running"})
	h := f.reads(at(minute))
	page := read(t, h, "/v1/tasks", schemaTaskList)

	wantPipeline(t, item(t, page, retrying), read(t, h, "/v1/tasks/"+string(retrying), schemaTask),
		node("execute", "execute", "waiting", 3, "transient"), node("deliver", "deliver", "", 0, ""))
	wantPipeline(t, item(t, page, recovered), read(t, h, "/v1/tasks/"+string(recovered), schemaTask),
		node("execute", "execute", "succeeded", 2, "limit"), node("deliver", "deliver", "running", 1, ""))
}

// TestUnrunStagesAreNullAttemptZero pins AC-2: every declared stage has a
// node, and one without a run has a null state, attempt 0 and no failure,
// whatever state its task is in.
func TestUnrunStagesAreNullAttemptZero(t *testing.T) {
	f := pipelineFixture(t)
	queued := f.seedTask(t, 30, "research", "queued")
	cancelled := f.seedTask(t, 31, "dev.repo-lite", "cancelled")
	f.closeTask(t, 31, "cancelled", "cancelled", nil)
	between := f.seedTask(t, 32, "dev.repo-lite", "running",
		stage{id: "implement", kind: "execute", attempt: 1, state: "failed", failure: "limit"})
	h := f.reads(at(minute))
	page := read(t, h, "/v1/tasks", schemaTaskList)

	unrun := func(stageID, kind string) object { return node(stageID, kind, "", 0, "") }
	wantPipeline(t, item(t, page, queued), read(t, h, "/v1/tasks/"+string(queued), schemaTask),
		unrun("execute", "execute"), unrun("deliver", "deliver"))
	wantPipeline(t, item(t, page, cancelled), read(t, h, "/v1/tasks/"+string(cancelled), schemaTask),
		unrun("implement", "execute"), unrun("check", "check"), unrun("deliver", "deliver"))
	wantPipeline(t, item(t, page, between), read(t, h, "/v1/tasks/"+string(between), schemaTask),
		node("implement", "execute", "failed", 1, "limit"), unrun("check", "check"), unrun("deliver", "deliver"))
}

// TestQueuedSummaryHasPipeline pins AC-3: the queue's summaries are the same
// documents as the task list's, pipeline and totals included.
func TestQueuedSummaryHasPipeline(t *testing.T) {
	f := pipelineFixture(t)
	research := f.seedTask(t, 40, "research", "queued")
	dev := f.seedTask(t, 41, "dev.repo-lite", "queued")
	h := f.reads(at(minute))
	page := read(t, h, "/v1/tasks", schemaTaskList)
	queue := read(t, h, "/v1/queue", schemaQueue)

	for _, task := range []contract.UUID{research, dev} {
		var queued object
		for _, row := range list(t, queue["tasks"]) {
			if summary := row.(object)["task"].(object); summary["id"] == any(string(task)) {
				queued = summary
			}
		}
		if queued == nil {
			t.Fatalf("task %s is not in the queue: %v", task, queue["tasks"])
		}
		want(t, encoded(t, queued), encoded(t, item(t, page, task)))
	}
	queued := item(t, page, dev)
	want(t, len(list(t, queued["pipeline"])), 3)
	want(t, integer(t, queued["running_s"]), 0)
	want(t, queued["usage"].(object)["cost_usd"], nil)
}

// TestSummaryTotalsEqualDetailTotals pins AC-4: a summary's run time and
// usage are its detail's totals, summed exactly: decimals in any notation,
// all-null costs as null, a null beside a number adding nothing, partial kept
// and a task without invocations at zero tokens and null cost.
// INV-8
func TestSummaryTotalsEqualDetailTotals(t *testing.T) {
	f := setup(t)
	exact, _ := f.costTask(t, 10, []int{10, 20}, costs("0.1", "0.2"), costs("1e-7"))
	nulls, _ := f.costTask(t, 11, []int{5, 5}, costs(nil, nil), costs(nil))
	mixed, _ := f.costTask(t, 12, []int{7}, []invSeed{{cost: nil, reasoning: 2}, {cost: "0.4", reasoning: 3, partial: true}})
	bare, _ := f.costTask(t, 13, []int{0})
	h := f.reads(at(minute))
	page := read(t, h, "/v1/tasks", schemaTaskList)

	for _, task := range []contract.UUID{exact, nulls, mixed, bare} {
		summary := item(t, page, task)
		totals := read(t, h, "/v1/tasks/"+string(task), schemaTask)["totals"].(object)
		want(t, encoded(t, summary["usage"]), encoded(t, totals["usage"]))
		want(t, encoded(t, summary["running_s"]), encoded(t, totals["running_s"]))
	}
	wantCost(t, item(t, page, exact)["usage"].(object)["cost_usd"], "0.3000001")
	want(t, integer(t, item(t, page, exact)["running_s"]), 30)
	want(t, item(t, page, nulls)["usage"].(object)["cost_usd"], nil)
	m := item(t, page, mixed)["usage"].(object)
	wantCost(t, m["cost_usd"], "0.4")
	want(t, integer(t, m["reasoning_tokens"]), 5)
	want(t, m["partial"], any(true))
	b := item(t, page, bare)["usage"].(object)
	want(t, integer(t, b["input_tokens"]), 0)
	want(t, b["cost_usd"], nil)
}

// TestSummaryCarriesClosedAtAndDeliveryRef pins AC-5: an ended task's summary
// carries its close time and its outcome's delivery ref, null for a task
// still open or ended without a delivery.
func TestSummaryCarriesClosedAtAndDeliveryRef(t *testing.T) {
	f := pipelineFixture(t)
	const ref = "research/2026-11-26-hostres-leases.md@a81b0e44c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6"
	delivered := f.seedTask(t, 50, "research", "done",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"},
		stage{id: "deliver", kind: "deliver", attempt: 1, state: "succeeded"})
	f.closeTask(t, 50, "done", "delivered", ref)
	cancelled := f.seedTask(t, 51, "research", "cancelled",
		stage{id: "execute", kind: "execute", attempt: 1, state: "stopped"})
	f.closeTask(t, 51, "cancelled", "cancelled", nil)
	open := f.seedTask(t, 52, "research", "running",
		stage{id: "execute", kind: "execute", attempt: 1, state: "succeeded"})
	h := f.reads(at(minute))
	page := read(t, h, "/v1/tasks", schemaTaskList)

	for _, c := range []struct {
		task   contract.UUID
		closed bool
		ref    any
	}{{delivered, true, ref}, {cancelled, true, nil}, {open, false, nil}} {
		summary := item(t, page, c.task)
		record := read(t, h, "/v1/tasks/"+string(c.task), schemaTask)["task"].(object)
		want(t, summary["delivery_ref"], c.ref)
		want(t, summary["closed_at"], record["closed_at"])
		if c.closed {
			want(t, instant(summary["closed_at"].(string)).Equal(instant(minute)), true)
			want(t, summary["delivery_ref"], record["outcome"].(object)["delivery_ref"])
		} else {
			want(t, summary["closed_at"], nil)
		}
	}
	want(t, item(t, page, cancelled)["outcome_code"], any("cancelled"))
}

// TestOpenGateCarriesStageQuestionAndOpenedAt pins AC-6: a blocked task's
// summary says what its gate asks, since when, until when and at which
// stage, the stage null for a gate that names no run.
func TestOpenGateCarriesStageQuestionAndOpenedAt(t *testing.T) {
	f := pipelineFixture(t)
	failed := f.seedTask(t, 60, "research", "running",
		stage{id: "execute", kind: "execute", attempt: 1, state: "failed", failure: "transient"})
	failure := f.openGate(t, 60, "failure", 600, gateTime)
	asked := f.seedTask(t, 61, "dev.repo-lite", "running")
	decision := f.openGate(t, 61, "decision", 0, nil)
	h := f.reads(at(minute))
	page := read(t, h, "/v1/tasks?state=blocked", schemaTaskList)
	want(t, len(summaries(t, page)), 2)

	for _, c := range []struct {
		task, gate contract.UUID
		kind       string
		stage      any
		deadline   bool
	}{{failed, failure, "failure", "execute", true}, {asked, decision, "decision", nil, false}} {
		gate := item(t, page, c.task)["open_gate"].(object)
		stored := find(t, read(t, h, "/v1/tasks/"+string(c.task), schemaTask)["gates"], "id", string(c.gate))
		want(t, gate["id"], any(string(c.gate)))
		want(t, gate["kind"], any(c.kind))
		want(t, gate["stage"], c.stage)
		want(t, gate["question"], stored["question"])
		if q, _ := gate["question"].(string); q == "" {
			t.Fatalf("gate %s carries no question: %v", c.gate, gate)
		}
		want(t, gate["opened_at"], stored["opened_at"])
		want(t, instant(gate["opened_at"].(string)).Equal(instant(minute)), true)
		want(t, gate["deadline"], stored["deadline"])
		if c.deadline {
			want(t, instant(gate["deadline"].(string)).Equal(instant(gateTime)), true)
		} else {
			want(t, gate["deadline"], nil)
		}
	}
}
