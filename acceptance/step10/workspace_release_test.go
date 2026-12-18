package step10_test

// A harvested run's workspace goes with its end (task 10610): once the writer commits the end of an rw-main run,
// whatever its harvest decided, the worker removes the run's workspace and temp dir, unless the run's task holds an
// open gate on that run, which the owner may still inspect. Worker.ReleaseWorkspaces then removes those once the gate
// is answered or the task ends. A directory whose .faro-owner no longer names the run stays; the run dir and the out
// ref stay, so the next stage still starts from the recorded output.
//
// `workspace_release_test.go` (task 10610) runs `releaseFlow` (writer, dispatcher and container worker, failure gates
// answered in turn) and assumes `worker.State.OpenGateOn(ctx, run) (bool, error)` (an open gate on that run; every
// other suite's fake answers true, so nothing there is removed) and `(*worker.Worker).ReleaseWorkspaces(ctx) error`,
// which the daemon runs once a gate is answered or a task ends: once the writer commits an rw-main run's end, the
// run's workspace and recorded temp dir are gone when `Handle` returns, unless a gate is open on it; a gated run keeps
// both through a release until its gate is answered (`reject_protected`) or its task ends (`cancel`), then a release removes
// them; a workspace whose `.faro-owner` names another run stays while the run's temp dir goes; the run dir and out ref
// stay, and the check still runs on the output. A test that reads a run's workspace does so in `afterExec`, before the
// end.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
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

// releaseFlow is one task through the writer, the dispatcher and the container worker on the fake Podman.
type releaseFlow struct {
	// declaration is devDeclaration (implement alone) or checkDeclaration (implement, then check).
	declaration []byte
	repo        contract.ConfigReposElem
	// edits is the agent's work on the checkout of each agent run in turn; past them, addNote.
	edits []func(t *testing.T, ws string)
	// afterExec runs after each payload, before the worker reports that run's end.
	afterExec func(t *testing.T, job contract.Job)
	// answers is the option each open failure gate is answered with in turn.
	answers []contract.Key
}

// left is what is left of one run's workspace and temp dir at one point.
type left struct{ workspace, temp bool }

type releaseOutcome struct {
	detail contract.TaskDetail
	// jobs are the published jobs by run; runs are their ids in the order they started.
	jobs map[contract.UUID]contract.Job
	runs []contract.UUID
	// ended is, by run, what was left right after the worker handled its start: its end committed.
	ended map[contract.UUID]left
	// gated is the run of each answered gate in turn; whileOpen is what was left of it after a ReleaseWorkspaces with
	// its gate still open, released what was left after a ReleaseWorkspaces once the gate was answered.
	gated              []contract.UUID
	whileOpen, release []left
	// beforeCheck is what was left of the implement run's directories when the check run's container started.
	beforeCheck *left
	// final is, by run, what was left after one more ReleaseWorkspaces once the flow was over.
	final map[contract.UUID]left
	// dirs are each run's workspace and temp dir as recorded.
	dirs map[contract.UUID][2]string
	// db and writer are the flow's database and engine; restart is a new worker over the same ports, as after a
	// daemon restart, which has settled nothing yet.
	db      *sql.DB
	writer  *engine.Engine
	restart func() *worker.Worker
}

func runReleaseFlow(t *testing.T, f runFixture, flow releaseFlow) releaseOutcome {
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
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	reply := submitDeclared(t, writer, flow.declaration, flow.repo.ID, nil)

	out := releaseOutcome{jobs: map[contract.UUID]contract.Job{}, ended: map[contract.UUID]left{},
		dirs: map[contract.UUID][2]string{}, db: db, writer: writer}
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SecretScanner:  gitleaks.New(string(cfg.Harvest.Gitleaks)),
		SensitivePaths: sensitive,
	}
	w := containerWorker(f.settings, deps)
	out.restart = func() *worker.Worker { return containerWorker(f.settings, deps) }
	agentRuns := 0
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		out.jobs[job.StageRunID] = job
		out.runs = append(out.runs, job.StageRunID)
		f.fake.put(t, "running", runName(job.StageRunID))
		if job.Kind == contract.StageKindCheck {
			implement := out.runs[0]
			got := out.leftOf(t, implement)
			out.beforeCheck = &got
			must(t, w.Exec(ctx, string(job.Paths.RunDir)))
			return
		}
		f.fake.put(t, "turn-false", string(devTurn(t, job, nil)))
		f.fake.put(t, "turn-true", string(devTurn(t, job, nil)))
		edit := addNote
		if agentRuns < len(flow.edits) {
			edit = flow.edits[agentRuns]
		}
		agentRuns++
		edit(t, string(job.Paths.Workspace))
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
		if flow.afterExec != nil {
			flow.afterExec(t, job)
		}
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
	handled := map[contract.UUID]bool{}
	// Each round starts what is admitted; a quiet round answers the open failure gate, and nothing left to answer ends it.
	for round, answered := 0, 0; round < 20; round++ {
		started := 0
		must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
			if cmd.Kind != contract.CommandKindStartJob || handled[cmd.ID] {
				return nil
			}
			handled[cmd.ID] = true
			started++
			if err := writer.ReconcileCapacity(ctx); err != nil {
				return err
			}
			if err := w.Handle(ctx, cmd, attempt); err != nil {
				return err
			}
			id := contract.UUID(cmd.Payload["job"].(map[string]any)["stage_run_id"].(string))
			job, started := out.jobs[id]
			if !started {
				t.Fatalf("run %s ended without starting its container", id)
			}
			run, err := writer.StageRun(ctx, id)
			if err != nil {
				return err
			}
			out.dirs[id] = [2]string{string(job.Paths.Workspace), optional(run.TempDir)}
			out.ended[id] = out.leftOf(t, id)
			return nil
		}))
		must(t, writer.Schedule(ctx))
		if started != 0 {
			continue
		}
		open := openFailureGate(detail())
		if open == nil || answered == len(flow.answers) {
			break
		}
		gated := *open.StageRunID
		out.gated = append(out.gated, gated)
		must(t, w.ReleaseWorkspaces(ctx))
		out.whileOpen = append(out.whileOpen, out.leftOf(t, gated))
		answerFailureGate(t, writer, *open, flow.answers[answered])
		answered++
		must(t, w.ReleaseWorkspaces(ctx))
		out.release = append(out.release, out.leftOf(t, gated))
		must(t, writer.Schedule(ctx))
	}
	out.detail = detail()
	must(t, w.ReleaseWorkspaces(ctx))
	out.final = map[contract.UUID]left{}
	for _, run := range out.runs {
		out.final[run] = out.leftOf(t, run)
	}
	return out
}

// leftOf is what is left of run's workspace and recorded temp dir.
func (o *releaseOutcome) leftOf(t *testing.T, run contract.UUID) left {
	t.Helper()
	dirs, ok := o.dirs[run]
	if !ok || dirs[0] == "" || dirs[1] == "" {
		t.Fatalf("run %s recorded no workspace or temp dir: %q", run, dirs)
	}
	return left{workspace: present(t, dirs[0]), temp: present(t, dirs[1])}
}

func present(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// requireGone fails unless both of the run's directories are gone at that point.
func requireGone(t *testing.T, what string, run contract.UUID, got left) {
	t.Helper()
	if got.workspace || got.temp {
		t.Errorf("%s: run %s kept its workspace (%v) or temp dir (%v), want both removed", what, run, got.workspace, got.temp)
	}
}

// requireKept fails unless both of the run's directories are still there.
func requireKept(t *testing.T, what string, run contract.UUID, got left) {
	t.Helper()
	if !got.workspace || !got.temp {
		t.Errorf("%s: run %s lost its workspace (kept %v) or temp dir (kept %v), want both kept", what, run, got.workspace, got.temp)
	}
}

// editProtected is an agent's edit of the guide under the fixture contract's protected paths: the harvest keeps it as
// a protected partial and the run's end opens a protected_partial failure gate on it.
func editProtected(t *testing.T, ws string) {
	writeTree(t, ws, map[string]string{"docs/guide.md": "rewritten\n"})
}

// addNestedRepo is an agent's nested repository under vendor/sub: the harvest refuses it as a gitlink, keeping nothing,
// and the ladder retries the stage once without a gate.
func addNestedRepo(t *testing.T, ws string) {
	sub := filepath.Join(ws, "vendor", "sub")
	writeTree(t, sub, map[string]string{"lib.go": "package lib\n"})
	git(t, sub, "init", "-q")
	git(t, sub, "add", "-A")
	git(t, sub, "commit", "-qm", "nested")
}

// The implement run's harvest is recorded and its workspace and temp dir are gone once its end commits, before the
// check run starts; the check still runs on the output its out ref holds, the task ends checked, and the implement
// run's dir and out ref stay.
func TestHarvestedRunsWorkspaceGoesOnceItsEndCommits(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReleaseFlow(t, f, releaseFlow{declaration: checkDeclaration(t, ""), repo: repo})
		implement := stageRun(t, out.detail, "implement")
		if implement.State != contract.StageRunStateSucceeded || implement.Output == nil {
			t.Fatalf("implement %s(%s) with output %v, want a succeeded run with an output", implement.State,
				optional(implement.FailureClass), implement.Output)
		}
		checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		requireGone(t, "right after the implement run's end", implement.ID, out.ended[implement.ID])
		if out.beforeCheck == nil {
			t.Fatal("no check run started")
		}
		requireGone(t, "when the check run started", implement.ID, *out.beforeCheck)
		equal(t, "out ref", refIn(t, repo.Path, outRefOf(implement.ID)), string(implement.Output.Commit))
		for _, name := range []string{"manifest.json", "result.json", "exit.json"} {
			if !present(t, filepath.Join(string(out.jobs[implement.ID].Paths.RunDir), name)) {
				t.Errorf("the implement run's dir lost %s", name)
			}
		}
	})
}

// A refused harvest that the ladder retries (a gitlink) leaves no gate on its run, so that run's directories go at
// once; the retry's protected-only refusal opens a protected_partial failure gate on the retry at once, whose
// directories stay through a release with the gate open and go once the gate is answered reject_protected. The third
// run continues from the partial without the protected edit, its harvest succeeds, and its directories go with its end.
func TestGatedRunKeepsItsWorkspaceUntilTheGateIsAnswered(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runReleaseFlow(t, f, releaseFlow{declaration: devDeclaration(t), repo: repo,
			edits:   []func(*testing.T, string){addNestedRepo, editProtected, addNote},
			answers: []contract.Key{"reject_protected"}})
		runs := out.detail.StageRuns
		if len(runs) != 3 || runs[0].State != contract.StageRunStateFailed || runs[1].State != contract.StageRunStateFailed ||
			runs[2].State != contract.StageRunStateSucceeded || runs[2].Output == nil {
			t.Fatalf("runs %q, want two refused runs and a succeeded third", ended(runs))
		}
		if optional(runs[0].FailureClass) != string(contract.FailureClassHarvestRefused) ||
			optional(runs[1].FailureClass) != string(contract.FailureClassPermissionViolation) {
			t.Fatalf("runs %q, want a harvest_refused first run and a permission_violation second", ended(runs))
		}
		if len(out.gated) != 1 || out.gated[0] != runs[1].ID {
			t.Fatalf("answered gates on runs %v, want one on the second run %s", out.gated, runs[1].ID)
		}
		for _, g := range out.detail.Gates {
			if g.StageRunID != nil && *g.StageRunID == runs[1].ID && g.Context.Source != contract.ContextSourceProtectedPartial {
				t.Errorf("gate %+v on the second run, want a protected_partial gate", g)
			}
		}
		requireGone(t, "the retried run, no gate on it, right after its end", runs[0].ID, out.ended[runs[0].ID])
		requireKept(t, "the gated run right after its end", runs[1].ID, out.ended[runs[1].ID])
		requireKept(t, "the gated run after a release with its gate open", runs[1].ID, out.whileOpen[0])
		requireGone(t, "the gated run once its gate was answered", runs[1].ID, out.release[0])
		requireGone(t, "the third run right after its end", runs[2].ID, out.ended[runs[2].ID])
	})
}

// A gated run's directories go once its task ends: here the owner cancels at the gate.
func TestGatedRunsWorkspaceGoesWhenItsTaskEnds(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runReleaseFlow(t, f, releaseFlow{declaration: devDeclaration(t), repo: repo,
			edits:   []func(*testing.T, string){editProtected},
			answers: []contract.Key{"cancel"}})
		if out.detail.Task.State != contract.TaskStateCancelled {
			t.Fatalf("task %s, want cancelled at its gate", out.detail.Task.State)
		}
		if len(out.gated) != 1 {
			t.Fatalf("answered gates on runs %v, want one", out.gated)
		}
		gated := out.gated[0]
		requireKept(t, "the gated run right after its end", gated, out.ended[gated])
		requireKept(t, "the gated run after a release with its gate open", gated, out.whileOpen[0])
		requireGone(t, "the gated run once its task was cancelled", gated, out.release[0])
	})
}

// A workspace whose .faro-owner names another run when the end commits is not the run's to remove: it stays, through
// the end and a later release, while the run's own temp dir goes.
func TestHarvestedRunLeavesAWorkspaceItNoLongerOwns(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runReleaseFlow(t, f, releaseFlow{declaration: devDeclaration(t), repo: repo,
			afterExec: func(t *testing.T, job contract.Job) {
				must(t, os.WriteFile(filepath.Join(string(job.Paths.Workspace), ".faro-owner"),
					[]byte("0193a1b2-0000-7000-8000-0000000000ff"), 0o600))
			}})
		succeededOnce(t, out.detail)
		run := out.detail.StageRuns[0].ID
		for when, got := range map[string]left{"right after the end": out.ended[run], "after a release": out.final[run]} {
			if !got.workspace || got.temp {
				t.Errorf("%s: workspace kept %v and temp dir kept %v, want the workspace another run owns kept and the temp dir removed",
					when, got.workspace, got.temp)
			}
		}
	})
}

// releasedRunLeftBehind runs one dev task to its succeeded end, whose directories go with it, then puts back both of
// the run's recorded directories, owned by the run and holding a file, as an earlier release that never completed
// left them. It returns the flow and the run.
func releasedRunLeftBehind(t *testing.T) (releaseOutcome, contract.UUID) {
	t.Helper()
	repo := devFixtureRepo(t)
	gitPath := lookGit(t)
	f := preparedRun(t)
	withGit(t, f, gitPath)
	out := runReleaseFlow(t, f, releaseFlow{declaration: devDeclaration(t), repo: repo})
	succeededOnce(t, out.detail)
	run := out.detail.StageRuns[0].ID
	requireGone(t, "right after the end", run, out.final[run])
	for _, dir := range out.dirs[run] {
		must(t, os.MkdirAll(dir, 0o700))
		must(t, os.WriteFile(filepath.Join(dir, ".faro-owner"), []byte(run), 0o600))
		must(t, os.WriteFile(filepath.Join(dir, "left.txt"), []byte("left behind\n"), 0o600))
	}
	requireKept(t, "once put back", run, out.leftOf(t, run))
	return out, run
}

// since is what was logged past from.
func since(w *warnings, from int) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.String()[from:]
}

// releaseFailures counts the worker_workspace_release_failed records naming run in what was logged past from.
func releaseFailures(w *warnings, from int, run contract.UUID) int {
	n := 0
	for _, line := range strings.Split(since(w, from), "\n") {
		if strings.Contains(line, "worker_workspace_release_failed") && strings.Contains(line, string(run)) {
			n++
		}
	}
	return n
}

func logged(w *warnings) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.out.Len()
}

// An ended run's stored start job is frozen evidence of the version that wrote it, not a command to validate again:
// here it predates a field today's job schema requires. Releasing the run reads only the run's own recorded workspace
// and temp dir, so a restarted worker removes both and logs no release failure on this pass or any later one.
func TestReleaseOfARunWhoseStoredJobPredatesARequiredFieldRemovesItsDirectories(t *testing.T) {
	warned := captureWarnings(t)
	withAdapter(t, func(t *testing.T) {
		ctx := withTimeout(t)
		out, run := releasedRunLeftBehind(t)
		res, err := out.db.ExecContext(ctx, `UPDATE outbox SET payload_json = json_remove(payload_json, '$.job.spec.deliver')
			WHERE stage_run_id = ? AND kind = 'start_job'`, string(run))
		must(t, err)
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("rewrote %d stored start jobs (%v), want the run's one", n, err)
		}
		if _, err := out.writer.BrokerRun(ctx, run); err == nil {
			t.Fatal("the rewritten stored job still validates against today's schema: the test needs one that predates a required field")
		}
		from := logged(warned)
		w := out.restart()
		for pass := range 3 {
			if err := w.ReleaseWorkspaces(ctx); err != nil {
				t.Fatalf("release pass %d: %v", pass+1, err)
			}
		}
		requireGone(t, "after a restarted worker's releases", run, out.leftOf(t, run))
		if n := releaseFailures(warned, from, run); n != 0 {
			t.Errorf("%d worker_workspace_release_failed records name the run, want none:\n%s", n, since(warned, from))
		}
	})
}

// A run whose directories truly cannot be removed, here a workspace whose owner file cannot be read, is logged once
// and settled: later passes of the same worker, as its timer fires every minute, neither retry it nor log it again.
// The directory it could not judge stays for GC.
func TestARunThatCannotBeReleasedIsLoggedOnceAndNotRetried(t *testing.T) {
	warned := captureWarnings(t)
	withAdapter(t, func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads an owner file whatever its mode")
		}
		ctx := withTimeout(t)
		out, run := releasedRunLeftBehind(t)
		owner := filepath.Join(out.dirs[run][0], ".faro-owner")
		must(t, os.Chmod(owner, 0))
		t.Cleanup(func() { _ = os.Chmod(owner, 0o600) })
		from := logged(warned)
		w := out.restart()
		for pass := range 3 {
			if err := w.ReleaseWorkspaces(ctx); err != nil {
				t.Fatalf("release pass %d: %v", pass+1, err)
			}
		}
		if n := releaseFailures(warned, from, run); n != 1 {
			t.Errorf("%d worker_workspace_release_failed records name the run over three passes, want exactly one:\n%s",
				n, since(warned, from))
		}
		if !present(t, out.dirs[run][0]) {
			t.Error("the workspace whose owner could not be read was removed, want it left for GC")
		}
	})
}
