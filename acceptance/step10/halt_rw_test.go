package step10_test

// The emergency stop on a writable (rw-main) stage, through the writer, the dispatcher, the container worker and its
// harvest on local Git: a halt that stops an implement run part way through its turn leaves its work behind. The
// run ends stopped with stop_cause halted, records no output and moves no ref; the stage's fresh run after the halt
// clears checks out the same base commit into a workspace without the halted run's files, and only its own work
// reaches the task's output.
//
// `halt_rw_test.go` (task 1526) halts a writable `implement` run of `devDeclaration` after its agent wrote
// `notes/partial.txt`; the turn then ends with no result and exit 143. Every `stop_job` goes to the worker like a
// start; `stoppableUnit` accepts the unit stop and `reconcilingState` reconciles capacity after each report, as the
// daemon's reconciler does for a stop's drain. Expected: `stopped/halted` with no output or out ref, and after `pause
// 0` a fresh run on the same base whose workspace lacks the partial file; it alone makes the task's output.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
)

// partialWork is what the halted agent had written when the halt reached it.
const partialWork = "notes/partial.txt"

// haltOutcome is one devDeclaration task halted during its first implement run and resumed.
type haltOutcome struct {
	detail contract.TaskDetail
	// jobs are the published jobs by run; found holds, by run, the files the agent found before its edit.
	jobs  map[contract.UUID]contract.Job
	found map[contract.UUID]map[string]string
	// haltedState is, while the halt still held, the first run's state, stop cause and failure class, the task's
	// state and stage, and its run count.
	haltedState string
}

// stoppableUnit is a quietUnit whose stop the service manager accepts: by the time a stop reaches it, the unit's
// payload has returned.
type stoppableUnit struct{ quietUnit }

func (*stoppableUnit) StopUnit(context.Context, string) error { return nil }

func (*stoppableUnit) CancelJob(context.Context, int) error { return nil }

// reconcilingState is the writer as the worker sees it, reconciling capacity after each report as the daemon's
// reconciler would: a stop's drain waits for the capacity given up for the quiet unit it reported.
type reconcilingState struct {
	worker.State
	writer *engine.Engine
}

func (s reconcilingState) Submit(ctx context.Context, report contract.EventRecord) error {
	if err := s.State.Submit(ctx, report); err != nil {
		return err
	}
	return s.writer.ReconcileCapacity(ctx)
}

// runHaltedDev runs one devDeclaration task on repo. Its first implement run writes partialWork and then the owner
// sets pause 2 while that run is live; its turn ends as a stopped CLI does, with no result. Every stop_job the
// writer queues goes to the worker like a start_job. Once that run has ended the owner clears the halt, and the
// stage's next run adds notes/change.txt and ends done.
func runHaltedDev(t *testing.T, f runFixture, repo contract.ConfigReposElem) haltOutcome {
	t.Helper()
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, repo, 4096)
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	reply := submitDev(t, writer, repo.ID, nil)
	owner := contract.Actor{Kind: contract.ActorKindHuman, ID: "reviewer"}
	pause := func(key string, value int) {
		_, err := writer.SetSwitch(ctx, owner, contract.SwitchRequest{Schema: "faro.switch-set.v1",
			IdempotencyKey: contract.IdempotencyKey(key), Kind: contract.SwitchKindPause, Value: &value,
			Reason: "emergency stop on a writable stage"})
		must(t, err)
		must(t, writer.Schedule(ctx))
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	detail := func() contract.TaskDetail {
		d, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), reply.TaskID)
		must(t, err)
		if !found {
			t.Fatal("the task is missing")
		}
		return d
	}

	out := haltOutcome{jobs: map[contract.UUID]contract.Job{}, found: map[contract.UUID]map[string]string{}}
	units := &stoppableUnit{}
	deps := worker.Dependencies{
		State: reconcilingState{State: writer, writer: writer}, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive, SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
	}
	w := containerWorker(f.settings, deps)
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		first := len(out.jobs) == 0
		out.jobs[job.StageRunID] = job
		f.fake.put(t, "running", runName(job.StageRunID))
		ws := string(job.Paths.Workspace)
		out.found[job.StageRunID] = treeFiles(t, ws)
		if first {
			writeTree(t, ws, map[string]string{partialWork: "half of the agent's work\n"})
			pause("halt-on", 2)
			// The stopped CLI printed no result and exited on SIGTERM.
			f.fake.put(t, "turn-false", "")
			f.fake.put(t, "turn-true", "")
			f.fake.put(t, "exit-code", "143")
		} else {
			addNote(t, ws)
			f.fake.put(t, "turn-false", string(devTurn(t, job, nil)))
			f.fake.put(t, "turn-true", string(devTurn(t, job, nil)))
			must(t, os.Remove(filepath.Join(f.fake.root, "exit-code")))
		}
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
	}
	handled := map[contract.UUID]bool{}
	cleared := false
	for round := 0; round < 20; round++ {
		acted := 0
		must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
			if (cmd.Kind != contract.CommandKindStartJob && cmd.Kind != contract.CommandKindStopJob) || handled[cmd.ID] {
				return nil
			}
			handled[cmd.ID] = true
			acted++
			if err := writer.ReconcileCapacity(ctx); err != nil {
				return err
			}
			return w.Handle(ctx, cmd, attempt)
		}))
		must(t, writer.ReconcileCapacity(ctx))
		must(t, writer.Schedule(ctx))
		if acted != 0 {
			continue
		}
		d := detail()
		if cleared || len(d.StageRuns) == 0 {
			break
		}
		r := d.StageRuns[0]
		out.haltedState = string(r.State) + "/" + optional(r.StopCause) + "/" + optional(r.FailureClass) +
			" task " + string(d.Task.State) + "@" + optional(d.Task.CurrentStage) + " runs " + strconv.Itoa(len(d.StageRuns))
		cleared = true
		pause("halt-off", 0)
	}
	out.detail = detail()
	return out
}

// A halt that stops a writable implement run part way discards its partial work: the run ends stopped(halted) with
// no output and no out ref, the task waits queued at implement while the halt holds, and the fresh run after it
// clears checks out the same base without the partial file; the task's output is the fresh run's work alone.
func TestHaltDiscardsAWritableStagesPartialWork(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		requireSandbox(t)
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runHaltedDev(t, f, repo)

		equal(t, "the halted run while the halt held", out.haltedState, "stopped/halted/ task queued@implement runs 1")
		runs := wantStages(t, out.detail, "implement", "implement")
		halted, fresh := runs[0], runs[1]
		if halted.Output != nil || halted.Result != nil {
			t.Fatalf("the halted run recorded output %+v and result %v, want neither", halted.Output, halted.Result)
		}
		equal(t, "the halted run's out ref", refIn(t, repo.Path, outRefOf(halted.ID)), "")

		base := git(t, repo.Remote, "rev-parse", "refs/heads/main")
		for _, run := range runs {
			job := out.jobs[run.ID]
			if len(job.Repos) != 1 || job.Repos[0].Checkout != nil {
				t.Fatalf("%s attempt %d checks out %+v, want the task's base", run.Stage, run.Attempt, job.Repos)
			}
		}
		if _, kept := out.found[fresh.ID][partialWork]; kept {
			t.Fatalf("the fresh run found the halted run's %s in its workspace", partialWork)
		}
		if fresh.State != contract.StageRunStateSucceeded || fresh.Output == nil {
			t.Fatalf("the fresh run %s(%s) with output %v, want succeeded with an output", fresh.State,
				optional(fresh.FailureClass), fresh.Output)
		}
		equal(t, "the fresh run's base", string(fresh.Output.Base), base)
		equal(t, "the task's output paths", changedPaths(t, repo.Path, base, string(fresh.Output.Commit)), "notes/change.txt")
		if o := out.detail.Task.Outcome; out.detail.Task.State != contract.TaskStateDone || o == nil || o.Code != "checked" {
			t.Fatalf("task %s with outcome %+v, want done checked", out.detail.Task.State, o)
		}
	})
}
