package step10_test

// Per-repo merge queue through the writer, dispatcher, worker and real Git with fake Podman (AC-1, AC-2):
//   - Ready tasks form one batch up to [[repos]].landing_batch_max (default 5), pass one merged_check together,
//     and land in one fast-forward push with each task keeping its own squash commit and branch cleanup.
//   - Tasks becoming ready while a batch is checking wait and form the next batch.
//   - A task conflicting with main leaves the batch and returns to implement while the others land; a task
//     conflicting only with a batch-mate is deferred until the mate resolves.
//   - A failing batch of three bisects until the culprit is isolated; the two good tasks land and only the culprit
//     returns to implement with its failing log.
//   - An outside push to main during a batch's merged_check rebuilds the batch on the new main without charging tasks.
//   - Crash after push lands every member with no duplicate commit; cancelling a rider keeps its change off main;
//     an opted-out repo ends every member skipped; legacy integrate jobs without members[] are refused.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/adapters/localbranch"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

// mergeQueueDeclaration is landingDeclaration with integrate/unchecked unbounded, matching dev.repo v19.
func mergeQueueDeclaration(t *testing.T) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(landingDeclaration(t), &d))
	for _, raw := range d["edges"].([]any) {
		e := raw.(map[string]any)
		if e["from"] == "integrate" && e["on"] == "unchecked" {
			delete(e, "max_traversals")
			delete(e, "exhausted")
		}
	}
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

type batchFlow struct {
	repo                 contract.ConfigReposElem
	tasks                []landingTask
	lateTasks            []landingTask
	onAllReady           func(t *testing.T, repo contract.ConfigReposElem)
	beforeBatchIntegrate func(t *testing.T, n int, job contract.Job)
	beforeMergedCheck    func(t *testing.T, fake fakePodman, n int, job contract.Job, writer *engine.Engine, ids []contract.UUID)
	afterBatchRun        func(t *testing.T, job contract.Job)
}

type batchOutcome struct {
	details       []contract.TaskDetail
	mergedChecks  []contract.Job
	integrateJobs []contract.Job
	jobs          map[contract.UUID]contract.Job
	writer        *engine.Engine
	db            *sql.DB
}

type batchHarness struct {
	t           *testing.T
	ctx         context.Context
	f           runFixture
	flow        batchFlow
	db          *sql.DB
	cfg         contract.Config
	clock       *flowClock
	writer      *engine.Engine
	w, payload  *worker.Worker
	leadID      contract.UUID
	taskIDs     []contract.UUID
	steps       map[contract.UUID][]agentStep
	handled     map[contract.UUID]bool
	out         batchOutcome
	leadPushed  bool
	batchIntegs int
	batchChecks int
}

func (h *batchHarness) detail(id contract.UUID) contract.TaskDetail {
	d, found, err := engine.TaskDetail(h.ctx, h.db, h.cfg, contract.Timestamp(h.clock.stamp(h.t)), id)
	must(h.t, err)
	if !found {
		h.t.Fatalf("task %s is missing", id)
	}
	return d
}

func (h *batchHarness) allWaitingIntegrate(ids []contract.UUID) bool {
	for _, id := range ids {
		runs := h.detail(id).StageRuns
		if len(runs) == 0 {
			return false
		}
		last := runs[len(runs)-1]
		if last.Stage != "integrate" || last.State != contract.StageRunStateWaiting {
			return false
		}
	}
	return true
}

func (h *batchHarness) onStart(ctx context.Context, spec worker.UnitSpec) {
	var job contract.Job
	must(h.t, json.Unmarshal(read(h.t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
	h.out.jobs[job.StageRunID] = job
	h.f.fake.put(h.t, "running", runName(job.StageRunID))
	isLead := job.TaskID == h.leadID
	switch job.Kind {
	case contract.StageKindDeliver:
		// Delivery runs in-process without fake CLI or Podman fixtures.
	case contract.StageKindExecute:
		q := h.steps[job.TaskID]
		if len(q) == 0 {
			h.t.Fatalf("unscripted %s run of task %s", job.Stage, job.TaskID)
		}
		step := q[0]
		h.steps[job.TaskID] = q[1:]
		h.f.fake.put(h.t, "turn-false", string(devTurn(h.t, job, step.result)))
		h.f.fake.put(h.t, "turn-true", string(devTurn(h.t, job, step.result)))
		step.edit(h.t, string(job.Paths.Workspace))
	case contract.StageKindCheck:
		h.f.fake.put(h.t, "check-exit", "0")
		h.f.fake.put(h.t, "check-stdout", "ok\n")
		if job.Stage == "merged_check" && !isLead {
			h.out.mergedChecks = append(h.out.mergedChecks, job)
			if h.flow.beforeMergedCheck != nil {
				h.flow.beforeMergedCheck(h.t, h.f.fake, h.batchChecks, job, h.writer, h.taskIDs)
			}
			h.batchChecks++
		}
	case contract.StageKindIntegrate:
		if isLead && !h.leadPushed {
			h.leadPushed = true
			laptopPush(h.t, h.flow.repo, map[string]string{"lead-base.txt": "lead base\n"}, "lead base push")
		}
		if !isLead {
			h.out.integrateJobs = append(h.out.integrateJobs, job)
			if h.flow.beforeBatchIntegrate != nil {
				h.flow.beforeBatchIntegrate(h.t, h.batchIntegs, job)
			}
			h.batchIntegs++
		}
	case contract.StageKindHuman:
		h.t.Fatalf("unexpected human stage job %s for task %s", job.StageRunID, job.TaskID)
	}
	must(h.t, h.payload.Exec(ctx, string(job.Paths.RunDir)))
	if !isLead && h.flow.afterBatchRun != nil {
		h.flow.afterBatchRun(h.t, job)
	}
}

func (h *batchHarness) step(skip func(cmd contract.CommandRecord) bool) int {
	started := 0
	var skipped []contract.UUID
	must(h.t, dispatch.Once(h.ctx, h.db, h.clock.stamp(h.t), 20, h.writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
		if cmd.Kind != contract.CommandKindStartJob || h.handled[cmd.ID] {
			return nil
		}
		if skip != nil && skip(cmd) {
			skipped = append(skipped, cmd.ID)
			return nil
		}
		h.handled[cmd.ID] = true
		started++
		if err := h.writer.ReconcileCapacity(h.ctx); err != nil {
			return err
		}
		return h.w.Handle(h.ctx, cmd, attempt)
	}))
	for _, id := range skipped {
		_, err := h.db.ExecContext(h.ctx,
			`UPDATE outbox SET state = 'pending', attempts = attempts - 1, dispatched_at = NULL WHERE id = ? AND state = 'dispatched'`,
			string(id))
		must(h.t, err)
	}
	must(h.t, h.writer.Schedule(h.ctx))
	return started
}

func newBatchHarness(t *testing.T, f runFixture, flow batchFlow) *batchHarness {
	t.Helper()
	requireSandbox(t)
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, flow.repo, 4096)
	cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	clock := newFlowClock()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), clock.Now, nil, local)
	raw := mergeQueueDeclaration(t)
	decls, err := worktype.Load(declaredSchemas(t, raw))
	must(t, err)
	must(t, writer.ApplyConfig(ctx, rev, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: raw, Schemas: decls[0].Schemas}}))

	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: clock.Now, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro",
		Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive, SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
		Deliverers: map[contract.Key]worker.Deliverer{"local-branch": localbranch.New(localbranch.Settings{GitTimeout: time.Minute})},
	}
	payloadDeps := deps
	payloadDeps.State, payloadDeps.Systemd, payloadDeps.Launcher = nil, nil, nil
	payloadDeps.Repos, payloadDeps.Clones, payloadDeps.GitCredentialHelper = nil, nil, ""
	leadID := submitLanding(t, writer, flow.repo.ID, "Lead blocker", nil)
	h := &batchHarness{
		t: t, ctx: ctx, f: f, flow: flow, db: db, cfg: cfg, clock: clock, writer: writer,
		w: containerWorker(f.settings, deps), payload: containerWorker(f.settings, payloadDeps),
		leadID: leadID, steps: map[contract.UUID][]agentStep{leadID: {note("notes/lead.txt", "Lead blocker.")}},
		handled: map[contract.UUID]bool{},
		out:     batchOutcome{jobs: map[contract.UUID]contract.Job{}, writer: writer, db: db},
	}
	units.start = h.onStart
	return h
}

func runBatchFlow(t *testing.T, f runFixture, flow batchFlow) batchOutcome {
	t.Helper()
	h := newBatchHarness(t, f, flow)
	isLeadMC := func(cmd contract.CommandRecord) bool {
		if cmd.TaskID == nil || *cmd.TaskID != h.leadID || cmd.StageRunID == nil {
			return false
		}
		for _, r := range h.detail(h.leadID).StageRuns {
			if r.ID == *cmd.StageRunID && r.Stage == "merged_check" {
				return true
			}
		}
		return false
	}
	for range 20 {
		if h.step(isLeadMC) == 0 {
			break
		}
	}
	for _, tk := range flow.tasks {
		id := submitLanding(t, h.writer, flow.repo.ID, tk.title, tk.base)
		h.taskIDs = append(h.taskIDs, id)
		h.steps[id] = slices.Clone(tk.steps)
	}
	for range 40 {
		if h.allWaitingIntegrate(h.taskIDs) || h.step(isLeadMC) == 0 {
			break
		}
	}
	if !h.allWaitingIntegrate(h.taskIDs) {
		t.Fatalf("tasks did not all reach waiting integrate while lead held the runner")
	}
	if flow.onAllReady != nil {
		flow.onAllReady(t, flow.repo)
	}
	var lateIDs []contract.UUID
	lateSubmitted := false
	lateReleased := false
	justSubmitted := false
	isFirstBatchMC := func(cmd contract.CommandRecord) bool {
		if len(flow.lateTasks) == 0 || lateReleased || cmd.TaskID == nil || *cmd.TaskID == h.leadID || cmd.StageRunID == nil {
			return false
		}
		if lateSubmitted && h.allWaitingIntegrate(lateIDs) {
			lateReleased = true
			return false
		}
		for _, r := range h.detail(*cmd.TaskID).StageRuns {
			if r.ID == *cmd.StageRunID && r.Stage == "merged_check" {
				if !lateSubmitted {
					lateSubmitted = true
					justSubmitted = true
					for _, tk := range flow.lateTasks {
						id := submitLanding(t, h.writer, flow.repo.ID, tk.title, tk.base)
						h.taskIDs, lateIDs = append(h.taskIDs, id), append(lateIDs, id)
						h.steps[id] = slices.Clone(tk.steps)
					}
				}
				return true
			}
		}
		return false
	}
	for range 120 {
		justSubmitted = false
		if h.step(isFirstBatchMC) == 0 {
			if justSubmitted {
				continue
			}
			if !h.clock.waitOutRetry(t, h.db) {
				break
			}
			must(t, h.writer.Schedule(h.ctx))
		}
	}
	for _, id := range h.taskIDs {
		if len(h.steps[id]) != 0 {
			t.Errorf("task %s left %d scripted implement runs unrun\nruns %q", id, len(h.steps[id]), ended(h.detail(id).StageRuns))
		}
		h.out.details = append(h.out.details, h.detail(id))
	}
	return h.out
}

// AC-1: two tasks ready together form one batch, pass one merged_check together, and both land on main with their own
// squash commits and branch cleanups; the rider settles without starting its own unit. Both record the tree the merged
// check passed, the one the batch landed (task 124767, AC-2).
func TestMergeQueueTwoReadyTasksLandAfterOneMergedCheck(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		out := runBatchFlow(t, f, batchFlow{repo: repo, tasks: []landingTask{
			{title: "Add note A", steps: []agentStep{note("notes/a.txt", "Adds note A.")}},
			{title: "Add note B", steps: []agentStep{note("notes/b.txt", "Adds note B.")}},
		}})
		equal(t, "merged checks for two batched tasks", len(out.mergedChecks), 1)
		live := string(*repo.LivePath)
		var commits []string
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
			wantNoIntegrateContainer(t, f, d)
			runs, _ := runsOf(d)
			last := runs[len(runs)-1]
			res := integrateOutcome(t, last, contract.IntegrateStatusLanded)
			if res.Commit == nil || res.Tip == nil {
				t.Fatalf("task %d landed result %+v missing commit or tip", i, res)
			}
			commits = append(commits, string(*res.Commit))
			landed := treeOf(t, live, liveMain(t, repo))
			wantTree(t, last, landed)
			wantTree(t, stageRun(t, d, "merged_check"), landed)
			if i == 1 && (last.StartedAt != nil || last.Unit != nil || last.BrokerRef != nil) {
				t.Errorf("rider integrate run started_at=%v unit=%v broker_ref=%v, want nil", last.StartedAt, last.Unit, last.BrokerRef)
			}
		}
		if commits[0] == commits[1] {
			t.Fatalf("both tasks share one commit %s, want one squash commit per task", commits[0])
		}
		equal(t, "live main holds second commit", liveMain(t, repo), commits[1])
		equal(t, "second commit parent is first commit", parentsOf(t, live, commits[1]), commits[0])
		equal(t, "note A on main", string(read(t, filepath.Join(live, "notes", "a.txt"))), "Adds note A.\n")
		equal(t, "note B on main", string(read(t, filepath.Join(live, "notes", "b.txt"))), "Adds note B.\n")
		wantOnlyFastForwards(t, repo)
		wantOwnersCheckoutFollows(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// AC-1: a configured landing_batch_max caps the first batch, and a task becoming ready while that batch is checking
// joins the next batch; each batch runs one merged_check.
func TestMergeQueueBatchCapAndTaskReadyDuringCheckJoinsNextBatch(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		repo.LandingBatchMax = 2
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Add note A", steps: []agentStep{note("notes/a.txt", "Adds note A.")}},
				{title: "Add note B", steps: []agentStep{note("notes/b.txt", "Adds note B.")}},
				{title: "Add note C", steps: []agentStep{note("notes/c.txt", "Adds note C.")}},
			},
			lateTasks: []landingTask{
				{title: "Add note D", steps: []agentStep{note("notes/d.txt", "Adds note D.")}},
			},
		})
		equal(t, "merged checks for 4 tasks at cap 2", len(out.mergedChecks), 2)
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
		}
		live := string(*repo.LivePath)
		for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
			if _, err := os.Stat(filepath.Join(live, "notes", name)); err != nil {
				t.Errorf("missing %s on main: %v", name, err)
			}
		}
		wantOnlyFastForwards(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// AC-2: a task that conflicts with main leaves the batch and returns to implement with the conflict while the rest of
// the batch continues and lands; the conflicting task's resolution then lands.
func TestMergeQueueConflictingTaskLeavesBatchWhileOthersLand(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Add note A", steps: []agentStep{note("notes/a.txt", "Adds note A.")}},
				{title: "Edit main conflicted", steps: []agentStep{
					{stage: "implement", edit: editFiles(map[string]string{"src/main.go": tasksLine})},
					{stage: "implement", edit: editFiles(map[string]string{"src/main.go": "package main\n\n// resolved\n"})},
				}},
				{title: "Add note C", steps: []agentStep{note("notes/c.txt", "Adds note C.")}},
			},
			beforeBatchIntegrate: func(t *testing.T, n int, _ contract.Job) {
				if n == 0 {
					laptopPush(t, repo, map[string]string{"src/main.go": mainsLine}, "conflicting edit on main")
				}
			},
		})
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
		}
		// Good tasks A and C never returned to implement; conflicting task B returned once with conflict on src/main.go.
		for _, idx := range []int{0, 2} {
			impls := 0
			for _, r := range out.details[idx].StageRuns {
				if r.Stage == "implement" {
					impls++
				}
			}
			equal(t, "good task implement count", impls, 1)
		}
		var conflicted bool
		for _, r := range out.details[1].StageRuns {
			if r.Stage == "integrate" && r.RoutingKey != nil && *r.RoutingKey == contract.StageOutcomeConflict {
				res := integrateOutcome(t, r, contract.IntegrateStatusConflict)
				if !slices.Equal(res.Paths, []contract.RelPath{"src/main.go"}) {
					t.Fatalf("conflicted paths %q, want src/main.go alone", res.Paths)
				}
				conflicted = true
			}
		}
		if !conflicted {
			t.Fatal("conflicting task never recorded an integrate conflict")
		}
		wantOnlyFastForwards(t, repo)
	})
}

// A task that conflicts only with an earlier batch-mate (and applies cleanly to main) is deferred with no rework while
// its mates land, then conflicts with main once the mate has landed and returns to implement against the landed main.
func TestMergeQueueBatchMateConflictDefersWithoutReworkUntilMateLands(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Edit main A", steps: []agentStep{{stage: "implement", edit: editFiles(map[string]string{"src/main.go": "package main\n\n// A\n"})}}},
				{title: "Edit main B", steps: []agentStep{
					{stage: "implement", edit: editFiles(map[string]string{"src/main.go": "package main\n\n// B\n"})},
					{stage: "implement", edit: editFiles(map[string]string{"src/main.go": "package main\n\n// A and B\n"})},
				}},
				{title: "Add note C", steps: []agentStep{note("notes/c.txt", "Adds note C.")}},
			},
		})
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
		}
		// Task A's landed commit must be an ancestor of the main head recorded by task B's conflict.
		runsA, _ := runsOf(out.details[0])
		landedA := string(*integrateOutcome(t, runsA[len(runsA)-1], contract.IntegrateStatusLanded).Commit)
		var conflictMain string
		for _, r := range out.details[1].StageRuns {
			if r.Stage == "integrate" && r.RoutingKey != nil && *r.RoutingKey == contract.StageOutcomeConflict {
				conflictMain = string(integrateOutcome(t, r, contract.IntegrateStatusConflict).Main)
			}
		}
		if conflictMain == "" || !gitSucceeds(t, repo.Remote, "merge-base", "--is-ancestor", landedA, conflictMain) {
			t.Fatalf("task B conflict main %q does not contain task A's landed commit %s", conflictMain, landedA)
		}
		wantOnlyFastForwards(t, repo)
	})
}

// AC-2: a failing batch of three bisects until the single culprit is found; the two good tasks land without returning
// to implement, and only the culprit returns to implement with the failing merged_check log.
func TestMergeQueueFailingBatchOfThreeBisectsAndReturnsOnlyCulprit(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Good task A", steps: []agentStep{note("notes/a.txt", "Good A.")}},
				{title: "Culprit task B", steps: []agentStep{
					{stage: "implement", edit: editFiles(map[string]string{"notes/bad.txt": "breaks merged check\n"})},
					{stage: "implement", edit: func(t *testing.T, ws string) {
						must(t, os.Remove(filepath.Join(ws, "notes", "bad.txt")))
						editFiles(map[string]string{"notes/fixed.txt": "fixed B\n"})(t, ws)
					}},
				}},
				{title: "Good task C", steps: []agentStep{note("notes/c.txt", "Good C.")}},
			},
			beforeMergedCheck: func(t *testing.T, fake fakePodman, _ int, job contract.Job, _ *engine.Engine, _ []contract.UUID) {
				files := git(t, string(repo.Path), "ls-tree", "-r", "--name-only", string(job.Repos[0].Checkout.Commit))
				if strings.Contains(files, "notes/bad.txt") {
					fake.put(t, "check-exit", "1")
					fake.put(t, "check-stdout", "--- FAIL: TestBadChange (0.01s)\nFAIL\n")
				}
			},
		})
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
		}
		// Good tasks A and C never returned to implement.
		for _, idx := range []int{0, 2} {
			impls := 0
			for _, r := range out.details[idx].StageRuns {
				if r.Stage == "implement" {
					impls++
				}
			}
			equal(t, "good task implement count", impls, 1)
		}
		// Culprit B returned to implement once with the solo failing merged_check result carrying TestBadChange.
		var sawReturn bool
		for _, r := range out.details[1].StageRuns {
			j := out.jobs[r.ID]
			if r.Stage == "implement" && j.Spec.Agent != nil && j.Spec.Agent.Inputs.StageResult != nil {
				in := j.Spec.Agent.Inputs.StageResult
				if in.Stage == "merged_check" && in.RoutingKey == contract.StageOutcomeFailed {
					raw := mustMarshalJSON(t, in.Body)
					if !strings.Contains(raw, "TestBadChange") {
						t.Fatalf("culprit's returned input missing TestBadChange: %s", raw)
					}
					sawReturn = true
				}
			}
		}
		if !sawReturn {
			t.Fatal("culprit task B did not return to implement with the failing merged_check log")
		}
		wantOnlyFastForwards(t, repo)
	})
}

func mustMarshalJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return string(b)
}

// AC-2: an outside push to main while a batch's merged_check is running rebuilds the batch on the new main and checks
// it again without charging any task, then lands both tasks on top of the outside commit.
func TestMergeQueueOutsidePushRebuildsBatchWithoutChargingTasks(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		var outsideCommit string
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Add note A", steps: []agentStep{note("notes/a.txt", "Adds note A.")}},
				{title: "Add note B", steps: []agentStep{note("notes/b.txt", "Adds note B.")}},
			},
			beforeMergedCheck: func(t *testing.T, _ fakePodman, n int, _ contract.Job, _ *engine.Engine, _ []contract.UUID) {
				if n == 0 {
					outsideCommit = laptopPush(t, repo, map[string]string{"outside.txt": "human push\n"}, "outside push")
				}
			},
		})
		equal(t, "merged checks across outside push rebuild", len(out.mergedChecks), 2)
		live := string(*repo.LivePath)
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
		}
		if !gitSucceeds(t, live, "merge-base", "--is-ancestor", outsideCommit, "refs/heads/main") {
			t.Fatalf("main does not contain outside commit %s", outsideCommit)
		}
		equal(t, "outside file kept", string(read(t, filepath.Join(live, "outside.txt"))), "human push\n")
		wantOnlyFastForwards(t, repo)
	})
}

// Crash after a batch push: the retry finds every member's squash commit already on main, lands every member with no
// duplicate commit, moves live_path and deletes every task branch.
func TestMergeQueueCrashAfterBatchPushLandsEveryMemberWithNoDuplicateCommit(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		live := string(*repo.LivePath)
		var pushedTip string
		var beforePush string
		crashed := false
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Add note A", steps: []agentStep{note("notes/a.txt", "Adds note A.")}},
				{title: "Add note B", steps: []agentStep{note("notes/b.txt", "Adds note B.")}},
			},
			beforeBatchIntegrate: func(t *testing.T, n int, _ contract.Job) {
				if n == 0 {
					beforePush = mainHead(t, repo)
				}
			},
			afterBatchRun: func(t *testing.T, job contract.Job) {
				if job.Kind != contract.StageKindIntegrate || crashed {
					return
				}
				nowHead := mainHead(t, repo)
				if nowHead == beforePush {
					return // first integrate ended unchecked, nothing pushed yet
				}
				crashed = true
				pushedTip = nowHead
				for _, name := range []string{"result.json", "exit.json"} {
					must(t, os.Remove(filepath.Join(string(job.Paths.RunDir), name)))
				}
				for _, m := range job.Spec.Integrate.Members {
					if m.TaskBranch != nil {
						git(t, live, "update-ref", "refs/heads/"+*m.TaskBranch, string(m.Commit))
					}
				}
			},
		})
		if !crashed {
			t.Fatal("batch never pushed to trigger crash simulation")
		}
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "landed" {
				t.Fatalf("task %d outcome %+v, want landed", i, o)
			}
		}
		equal(t, "remote main unchanged on retry", mainHead(t, repo), pushedTip)
		equal(t, "commits added since before batch push", git(t, repo.Remote, "rev-list", "--count", beforePush+"..refs/heads/main"), "2")
		equal(t, "live main matches pushed tip", liveMain(t, repo), pushedTip)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// A rider cancelled while its batch's merged_check is running never lands its change; the remaining member rebuilds
// and lands cleanly.
func TestMergeQueueRiderCancelledDuringCheckDoesNotLand(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Keep task A", steps: []agentStep{note("notes/a.txt", "Keep A.")}},
				{title: "Cancel rider B", steps: []agentStep{note("notes/b.txt", "Cancelled B.")}},
			},
			beforeMergedCheck: func(t *testing.T, _ fakePodman, n int, _ contract.Job, writer *engine.Engine, ids []contract.UUID) {
				if n == 0 {
					_, err := writer.CancelTask(t.Context(), contract.Actor{Kind: contract.ActorKindHuman, ID: "owner"}, ids[1],
						contract.CancelRequest{Schema: "faro.cancel.v1", IdempotencyKey: "cancel-rider-b", Reason: "no longer needed"})
					must(t, err)
				}
			},
		})
		if o := out.details[0].Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("surviving task A outcome %+v, want landed", o)
		}
		equal(t, "cancelled rider state", out.details[1].Task.State, contract.TaskStateCancelled)
		live := string(*repo.LivePath)
		equal(t, "task A file landed", string(read(t, filepath.Join(live, "notes", "a.txt"))), "Keep A.\n")
		if _, err := os.Stat(filepath.Join(live, "notes", "b.txt")); !os.IsNotExist(err) {
			t.Fatalf("cancelled rider B's file notes/b.txt landed on main")
		}
		wantOnlyFastForwards(t, repo)
	})
}

// A repo whose contract opts out (integrate = "none") ends every member of the batch skipped with its branch kept.
func TestMergeQueueOptedOutRepoEndsEveryMemberSkipped(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		out := runBatchFlow(t, f, batchFlow{
			repo: repo,
			tasks: []landingTask{
				{title: "Opt out A", steps: []agentStep{note("notes/a.txt", "Opt out A.")}},
				{title: "Opt out B", steps: []agentStep{note("notes/b.txt", "Opt out B.")}},
			},
			onAllReady: func(t *testing.T, repo contract.ConfigReposElem) {
				laptopPush(t, repo, map[string]string{"faro-contract.toml": devContract(optingOut())}, "opt out of integrate")
			},
		})
		for i, d := range out.details {
			if o := d.Task.Outcome; o == nil || o.Code != "checked" {
				t.Fatalf("task %d outcome %+v, want checked (skipped)", i, o)
			}
			wantNoIntegrateContainer(t, f, d)
		}
		branches := taskBranches(t, repo)
		for i, d := range out.details {
			if !strings.Contains(branches, branchOf(d.Task)) {
				t.Errorf("task %d branch %s was deleted despite integrate = none", i, branchOf(d.Task))
			}
		}
	})
}

// The worker refuses an integrate job without integrate_spec.members[] as protocol_error.
func TestMergeQueueWorkerRefusesLegacyIntegrateJobWithoutMembers(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		root := filepath.Dir(string(f.job.Paths.TempRoot))
		runDir := filepath.Join(root, "runs", "0193a1b2c3d47e5f8a9b000000000099")
		must(t, os.MkdirAll(runDir, 0o700))
		job := example[contract.Job](t, "job.deliver-vault")
		job.Stage, job.Kind, job.WorkspaceKind = "integrate", contract.StageKindIntegrate, contract.WorkspaceKindRwMain
		job.Paths.RunDir = contract.AbsPath(runDir)
		job.Paths.Workspace = contract.AbsPath(filepath.Join(root, "workspaces", "0193a1b2c3d47e5f8a9b000000000099"))
		job.Paths.TempRoot = f.job.Paths.TempRoot
		job.Repos[0].ClonePath = repo.Path
		job.Repos[0].LivePath = repo.LivePath
		sha1 := contract.GitSHA(strings.Repeat("1", 40))
		sha2 := contract.GitSHA(strings.Repeat("2", 40))
		job.Repos[0].Checkout = &contract.JobReposElemCheckout{
			Commit: sha2, FromRun: "0193a1b2-c3d4-7e5f-8a9b-000000000002", DiffBase: &sha1,
		}
		msg := "Legacy stored job\n\nSummary.\n\nfaro task #42"
		job.Spec = contract.JobSpec{
			Type:      contract.JobSpecTypeIntegrate,
			Integrate: &contract.IntegrateSpec{Remote: repo.Remote, Message: &msg},
		}
		job.Dev = &contract.DevSpec{
			Base:      &sha1,
			CheckArgv: []string{},
			Protected: []contract.RelPath{},
			ReadOnly:  []contract.RelPath{},
			Images:    contract.DevSpecImages{},
			Harvest: contract.HarvestSpec{
				Author:          faroAuthor,
				MaxChangedBytes: 1024,
				MaxChangedFiles: 10,
				MaxFileBytes:    1024,
				MinFreeMiB:      10,
			},
		}
		raw, err := json.Marshal(job)
		must(t, err)
		must(t, os.WriteFile(filepath.Join(runDir, "job.json"), raw, 0o600))

		payload := containerWorker(f.settings, worker.Dependencies{
			Now:            newFlowClock().Now,
			Process:        forbiddenHostProcess{},
			SensitivePaths: sensitive,
		})
		must(t, payload.Exec(withTimeout(t), runDir))
		if _, err := os.Stat(filepath.Join(runDir, "result.json")); !os.IsNotExist(err) {
			t.Fatal("legacy integrate job without members wrote result.json, want protocol_error exit only")
		}
		var exit struct {
			Failure *struct {
				Class           contract.FailureClass                                          `json:"class"`
				Detail          string                                                         `json:"detail"`
				ValidatorErrors []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem `json:"validator_errors"`
			} `json:"failure"`
		}
		must(t, json.Unmarshal(read(t, filepath.Join(runDir, "exit.json")), &exit))
		if exit.Failure == nil || exit.Failure.Class != contract.FailureClassProtocolError ||
			len(exit.Failure.ValidatorErrors) != 1 || exit.Failure.ValidatorErrors[0].Keyword != "integrate" {
			t.Fatalf("legacy integrate job exit = %+v, want protocol_error from integrate", exit.Failure)
		}
	})
}
