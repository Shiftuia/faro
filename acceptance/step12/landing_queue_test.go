package step12_test

// Landing queue visibility through /v1/queue, /v1/tasks/{id}, `faro queue`, the read-only UI and live config reload
// (AC-1, AC-2):
//   - GET /v1/queue and `faro queue` expose per-repo landings[] with the current batch (batch_id, stage,
//     carrier_run_id, task seqs) and ordered queued tasks (1-based positions, split halves before unbatched queue).
//   - Wait kind `landing` carries holders=[carrier] for riders in the current batch and position=N for queued tasks;
//     the UI renders "waiting to land (position N)".
//   - When a batch's carrier leaves (cancelled), the next active member carries the batch.
//   - [[repos]].landing_batch_max reloads live without restart.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

func landingFixture(t *testing.T) *fixture {
	t.Helper()
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	cfg.Repos[0].ID = "hostres"
	cfg.Capacity["light"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 512}
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 2, MemMiB: 2048}
	cfg.Capacity["agent-build"] = contract.CapacityRow{CPUTokens: 2, MemMiB: 2048}
	cfg.Images["repo-toolchain"] = cfg.Images["agent"]
	f := setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
	shipped.SeedAllResultSchemas(t, f.db)
	return f
}

func seedLandingRun(t *testing.T, f *fixture, taskNum, runNum int, stage, kind, state string, batchID *string) int64 {
	t.Helper()
	ref := f.types["dev.repo"].Ref
	f.task(t, f.db, taskNum, "running", stage, "p2", nil, ref)
	seq := createdAs(t, f.db, taskNum, runNum, stage, kind, 1, nil)
	var started any
	if state == "running" {
		started = epoch
	}
	write(t, f.db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,state,created_seq,created_at,started_at,landing_batch)
 VALUES(?,?,?,?,1,?,?,?,?,?)`, id(runNum), id(taskNum), stage, kind, state, seq, epoch, started, batchID)
	if kind == "check" && state != "waiting" {
		checkStarted(t, f.db, taskNum, runNum, stage)
	}
	return scalar[int64](t, f.peer, "SELECT seq FROM tasks WHERE id=?", id(taskNum))
}

func decodeQueueDoc(t *testing.T, raw []byte) contract.Queue {
	t.Helper()
	var q contract.Queue
	must(t, json.Unmarshal(raw, &q))
	return q
}

func findRunWaits(t *testing.T, q contract.Queue, runID string) []contract.Wait {
	t.Helper()
	for _, r := range q.StageRuns {
		if string(r.StageRunID) == runID {
			return r.Waits
		}
	}
	t.Fatalf("stage run %s not in queue", runID)
	return nil
}

// AC-2: GET /v1/queue and `faro queue` report the repo's current batch and queued landing tasks with 1-based positions,
// and rider/queued waits agree between /v1/queue and /v1/tasks/{id}.
func TestQueueReadAndCLIShowPerRepoLandingBatchAndQueuedPositions(t *testing.T) {
	f := landingFixture(t)
	batch := id(10)
	seq1 := seedLandingRun(t, f, 10, 100, "merged_check", "check", "running", &batch)
	seq2 := seedLandingRun(t, f, 20, 200, "merged_check", "check", "waiting", &batch)
	seq3 := seedLandingRun(t, f, 30, 300, "integrate", "integrate", "waiting", nil)
	seq4 := seedLandingRun(t, f, 40, 400, "integrate", "integrate", "waiting", nil)

	h := f.reads(at(minute))
	rawObj := read(t, h, "/v1/queue", schemaQueue)
	q := decodeQueueDoc(t, []byte(encoded(t, rawObj)))

	if len(q.Landings) != 1 {
		t.Fatalf("queue.landings = %+v, want 1 repo entry", q.Landings)
	}
	l := q.Landings[0]
	want(t, string(l.RepoID), "hostres")
	if l.Current == nil {
		t.Fatal("queue.landings[0].current = nil, want active batch")
	}
	want(t, string(l.Current.BatchID), batch)
	want(t, string(l.Current.Stage), "merged_check")
	want(t, string(l.Current.CarrierRunID), id(100))
	if !slices.Equal(l.Current.Tasks, []contract.Seq{contract.Seq(seq1), contract.Seq(seq2)}) {
		t.Fatalf("current batch tasks = %v, want [%d %d]", l.Current.Tasks, seq1, seq2)
	}
	if len(l.Queued) != 2 {
		t.Fatalf("queued landing members = %+v, want 2", l.Queued)
	}
	want(t, string(l.Queued[0].TaskID), id(30))
	want(t, int64(l.Queued[0].TaskSeq), seq3)
	want(t, l.Queued[0].Position, 1)
	want(t, string(l.Queued[1].TaskID), id(40))
	want(t, int64(l.Queued[1].TaskSeq), seq4)
	want(t, l.Queued[1].Position, 2)

	// Rider wait names carrier in holders with position null; queued waits carry position 1 and 2.
	riderWaits := findRunWaits(t, q, id(200))
	if len(riderWaits) == 0 || riderWaits[0].Kind != contract.WaitKindLanding || riderWaits[0].Position != nil ||
		!slices.Equal(riderWaits[0].Holders, []contract.UUID{contract.UUID(id(100))}) {
		t.Fatalf("rider waits = %+v, want landing with holders=[%s] and nil position", riderWaits, id(100))
	}
	for _, tc := range []struct {
		taskID, runID string
		pos           int
	}{{id(30), id(300), 1}, {id(40), id(400), 2}} {
		w := findRunWaits(t, q, tc.runID)
		if len(w) == 0 || w[0].Kind != contract.WaitKindLanding || w[0].Position == nil || *w[0].Position != tc.pos || len(w[0].Holders) != 0 {
			t.Fatalf("queued run %s waits = %+v, want landing position %d with empty holders", tc.runID, w, tc.pos)
		}
		detail := read(t, h, "/v1/tasks/"+tc.taskID, schemaTask)
		var d contract.TaskDetail
		must(t, json.Unmarshal([]byte(encoded(t, detail)), &d))
		if len(d.Waits) == 0 || d.Waits[0].Kind != contract.WaitKindLanding || d.Waits[0].Position == nil || *d.Waits[0].Position != tc.pos {
			t.Fatalf("task %s detail waits = %+v, want landing position %d", tc.taskID, d.Waits, tc.pos)
		}
	}

	// `faro queue` CLI returns the same read document including landings[].
	status, out, errOut := run(t, &loopback{h: h}, token, "queue")
	want(t, status, 0)
	want(t, errOut, "")
	cliQ := decodeQueueDoc(t, []byte(out))
	want(t, len(cliQ.Landings), 1)
	want(t, len(cliQ.Landings[0].Queued), 2)
}

// AC-2: the read-only UI renders "waiting to land (position N)" on the task page and shows the landing queue.
func TestUIShowsWaitingToLandPositionAndLandingQueue(t *testing.T) {
	f := landingFixture(t)
	batch := id(10)
	seedLandingRun(t, f, 10, 100, "merged_check", "check", "running", &batch)
	seedLandingRun(t, f, 20, 200, "merged_check", "check", "waiting", &batch)
	seedLandingRun(t, f, 30, 300, "integrate", "integrate", "waiting", nil)
	seedLandingRun(t, f, 40, 400, "integrate", "integrate", "waiting", nil)

	s := f.screen(at(minute))
	t3 := page(t, s, "/ui/tasks/"+id(30), http.StatusOK)
	if !strings.Contains(t3, "waiting to land (position 1)") {
		t.Errorf("task 30 page missing 'waiting to land (position 1)'\n%s", t3)
	}
	t4 := page(t, s, "/ui/tasks/"+id(40), http.StatusOK)
	if !strings.Contains(t4, "waiting to land (position 2)") {
		t.Errorf("task 40 page missing 'waiting to land (position 2)'\n%s", t4)
	}
	screen := page(t, s, "/ui/", http.StatusOK)
	if !strings.Contains(screen, "waiting to land (position 1)") {
		t.Errorf("owner screen missing 'waiting to land (position 1)'\n%s", screen)
	}
}

// AC-2: queued split halves come before unbatched ready tasks in queue.landings positions, and when a batch's carrier
// leaves (cancelled), the next active member becomes the carrier.
func TestSplitHalfPrecedesUnbatchedQueueAndCarrierFailover(t *testing.T) {
	f := landingFixture(t)
	half1 := id(10)
	half2 := id(30)
	// Seed an unbatched ready task BEFORE the split half so created_seq alone would put unbatched first.
	seedLandingRun(t, f, 40, 400, "integrate", "integrate", "waiting", nil)
	seedLandingRun(t, f, 10, 100, "integrate", "integrate", "running", &half1)
	seedLandingRun(t, f, 20, 200, "integrate", "integrate", "waiting", &half1)
	seedLandingRun(t, f, 30, 300, "integrate", "integrate", "waiting", &half2)

	h := f.reads(at(minute))
	q := decodeQueueDoc(t, []byte(encoded(t, read(t, h, "/v1/queue", schemaQueue))))
	if len(q.Landings) != 1 || len(q.Landings[0].Queued) != 2 {
		t.Fatalf("queue.landings = %+v, want 1 repo with 2 queued tasks", q.Landings)
	}
	// Split half 2 (task 30) must precede unbatched task 40 despite task 40's earlier created_seq.
	want(t, string(q.Landings[0].Queued[0].TaskID), id(30))
	want(t, q.Landings[0].Queued[0].Position, 1)
	want(t, string(q.Landings[0].Queued[1].TaskID), id(40))
	want(t, q.Landings[0].Queued[1].Position, 2)

	// Carrier task 10 is gone (stopped/cancelled): task 20 becomes carrier of batch half1.
	write(t, f.db, "UPDATE stage_runs SET state='stopped', stop_cause='cancel', ended_at=? WHERE id=?", minute, id(100))
	write(t, f.db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', outcome_json=?, closed_at=?, updated_at=? WHERE id=?`,
		encoded(t, object{"code": "cancelled", "delivery_ref": nil, "gate_id": nil}), minute, minute, id(10))
	q2 := decodeQueueDoc(t, []byte(encoded(t, read(t, h, "/v1/queue", schemaQueue))))
	if len(q2.Landings) != 1 || q2.Landings[0].Current == nil {
		t.Fatalf("after carrier left, queue.landings = %+v, want half1 still current", q2.Landings)
	}
	want(t, string(q2.Landings[0].Current.CarrierRunID), id(200))
}

// AC-1: [[repos]].landing_batch_max is reloadable live without requiring a daemon restart.
func TestLandingBatchMaxReloadsLiveWithoutRestart(t *testing.T) {
	started := example[contract.Config](t, "config.example")
	started.Repos[0].LandingBatchMax = 5
	running := started
	next := started
	next.Repos = slices.Clone(started.Repos)
	next.Repos[0].LandingBatchMax = 3

	updated, restartFields, err := config.Reload(started, running, next)
	must(t, err)
	want(t, updated.Repos[0].LandingBatchMax, 3)
	if len(restartFields) != 0 {
		t.Fatalf("changing landing_batch_max reported restart fields %v, want none", restartFields)
	}
}
