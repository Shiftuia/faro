package step10_test

// Rebase and retry through the writer, the dispatcher and the container worker on local Git: a failure gate on a check
// run answered rebase_retry runs the check on the task's change put on top of the main branch's current head, one new
// commit whose parent is that head, held by the check run's out ref and recorded as its output, while retry still
// checks the recorded tree. A change that does not apply on main ends the check rebase_conflict before any container
// and opens a failure gate at once; the recorded output stays as it was.
//
// `rebase_retry_test.go` (task 1522, rebase-retry) runs `rebaseFlow` over `checkDeclaration`: each check exits as
// scripted (0 past the list), each open failure gate is answered in turn after `before` runs (it commits to the
// origin's main). The rebased check's checkout is one new commit whose only parent is origin main's new head, diffing
// from it by the task's change alone, held by the check run's out ref and recorded as its output (base that head) and
// result commit; the implement output and out ref stay. A change editing the lines main edited ends
// `failed(rebase_conflict)` with no container, out ref or result, and a failure gate on that run offering
// `rebase_retry`.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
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

// mainFix is the file the owner's fix lands on main with while the task waits at its gate.
const mainFix = "fix/landed.txt"

// rebaseFlow is one task of the implement-then-check declaration (checkDeclaration: a failed check opens a failure
// gate) through the writer, the dispatcher and the container worker. The implement run makes edit's change.
type rebaseFlow struct {
	repo contract.ConfigReposElem
	// base is the base_branch the task's spec names, main when nil.
	base *contract.Key
	edit func(t *testing.T, ws string)
	// exits is each check's exit code in turn; a check past them exits 0.
	exits []string
	// answers is the option each open failure gate is answered with in turn; before runs just before answer n.
	answers []contract.Key
	before  func(t *testing.T, n int)
}

type rebaseOutcome struct {
	detail contract.TaskDetail
	// found and heads are, by check run, the files and the HEAD of its checkout when its container starts.
	found map[contract.UUID]map[string]string
	heads map[contract.UUID]string
}

func runRebaseFlow(t *testing.T, f runFixture, flow rebaseFlow) rebaseOutcome {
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
	reply := submitDeclared(t, writer, checkDeclaration(t, ""), flow.repo.ID, flow.base)

	out := rebaseOutcome{found: map[contract.UUID]map[string]string{}, heads: map[contract.UUID]string{}}
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:  func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
	}
	w := containerWorker(f.settings, deps)
	checks := 0
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		f.fake.put(t, "running", runName(job.StageRunID))
		ws := string(job.Paths.Workspace)
		if job.Kind != contract.StageKindCheck {
			f.fake.put(t, "turn-false", string(devTurn(t, job, nil)))
			f.fake.put(t, "turn-true", string(devTurn(t, job, nil)))
			flow.edit(t, ws)
			must(t, w.Exec(ctx, string(job.Paths.RunDir)))
			return
		}
		out.found[job.StageRunID] = treeFiles(t, ws)
		out.heads[job.StageRunID] = git(t, ws, "rev-parse", "HEAD")
		checkIndependentCheckout(t, job, out.heads[job.StageRunID])
		exit := "0"
		if checks < len(flow.exits) {
			exit = flow.exits[checks]
		}
		checks++
		f.fake.put(t, "check-exit", exit)
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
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
			return w.Handle(ctx, cmd, attempt)
		}))
		must(t, writer.Schedule(ctx))
		if started != 0 {
			continue
		}
		open := openFailureGate(detail())
		if open == nil || answered == len(flow.answers) {
			break
		}
		if flow.before != nil {
			flow.before(t, answered)
		}
		answerFailureGate(t, writer, *open, flow.answers[answered])
		answered++
		must(t, writer.Schedule(ctx))
	}
	out.detail = detail()
	return out
}

// openFailureGate is the task's open failure gate, or nil.
func openFailureGate(detail contract.TaskDetail) *contract.GateRecord {
	for _, g := range detail.Gates {
		if g.State == contract.GateStateOpen && g.Kind == contract.GateKindFailure {
			return &g
		}
	}
	return nil
}

func answerFailureGate(t *testing.T, writer *engine.Engine, g contract.GateRecord, option contract.Key) {
	t.Helper()
	answerFailureGateExtending(t, writer, g, option, nil)
}

// answerFailureGateExtending is answerFailureGate carrying extendS (extend_budget's seconds; nil for any other option).
func answerFailureGateExtending(t *testing.T, writer *engine.Engine, g contract.GateRecord, option contract.Key, extendS *int) {
	t.Helper()
	offered := false
	for _, o := range g.Options {
		offered = offered || o.ID == option
	}
	if !offered {
		t.Fatalf("failure gate on run %v offers %+v, want %s among them", g.StageRunID, g.Options, option)
	}
	reason := contract.ReasonText("the fix is on main")
	_, err := writer.AnswerGate(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"}, g.ID,
		contract.AnswerRequest{Schema: "faro.answer-request.v1", IdempotencyKey: contract.IdempotencyKey("answer-" + string(g.ID)),
			Option: option, Reason: &reason, ExtendBudgetS: extendS})
	must(t, err)
}

// mainHead is the commit the repo's origin main branch names.
func mainHead(t *testing.T, repo contract.ConfigReposElem) string {
	t.Helper()
	return git(t, repo.Remote, "rev-parse", "refs/heads/main")
}

// wantRecordedOutput requires run's output and out ref to be unchanged at commit.
func wantRecordedOutput(t *testing.T, repo contract.ConfigReposElem, run contract.StageRunRecord, commit contract.GitSHA) {
	t.Helper()
	if run.Output == nil || run.Output.Commit != commit {
		t.Fatalf("%s output %+v, want its recorded commit %s", run.Stage, run.Output, commit)
	}
	equal(t, string(run.Stage)+"'s out ref", refIn(t, repo.Path, outRefOf(run.ID)), string(commit))
}

// The owner's story: a check fails for a reason main then fixes; retry checks the recorded tree again and fails the
// same way, without the fix; rebase_retry checks one new commit on main's new head holding the fix and the task's
// change, which passes. That commit is the check's output, held by its out ref, and the result's commit; the
// implement output it came from keeps its commit and out ref.
func TestRebaseRetryChecksTheRecordedChangeOnCurrentMain(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		var fixed string
		out := runRebaseFlow(t, f, rebaseFlow{repo: repo, edit: addNote, exits: []string{"3", "3"},
			answers: []contract.Key{"retry", "rebase_retry"},
			before: func(t *testing.T, n int) {
				if n == 0 {
					commitFiles(t, repo.Remote, map[string]string{mainFix: "fixed on main\n"}, "the fix lands on main")
					fixed = mainHead(t, repo)
				}
			}})
		runs := wantStages(t, out.detail, "implement", "check", "check", "check")
		impl, plain, rebased := runs[0], runs[2], runs[3]
		if impl.Output == nil {
			t.Fatalf("implement %s(%s) recorded no output", impl.State, optional(impl.FailureClass))
		}
		recorded := impl.Output.Commit
		for _, run := range runs[1:3] {
			checkVerdict(t, run, contract.CheckStatusFailed)
			equal(t, "a recorded tree's checkout", out.heads[run.ID], string(recorded))
			if _, ok := out.found[run.ID][mainFix]; ok {
				t.Fatalf("the %s check of the recorded tree holds main's later fix", run.ID)
			}
		}
		if plain.Output != nil {
			t.Fatalf("a plain retry's check recorded output %+v, want none", *plain.Output)
		}

		commit := checkVerdict(t, rebased, contract.CheckStatusPassed).Commit
		clone := string(repo.Path)
		if commit == recorded {
			t.Fatalf("the rebased check took the recorded commit %s", commit)
		}
		equal(t, "the rebased commit and its parents", git(t, clone, "rev-list", "--parents", "-n", "1", string(commit)),
			string(commit)+" "+fixed)
		equal(t, "the rebased check's checkout", out.heads[rebased.ID], string(commit))
		files := out.found[rebased.ID]
		for name, want := range map[string]string{mainFix: "fixed on main\n", "notes/change.txt": "the agent's work\n",
			"src/main.go": "package main\n", "docs/guide.md": "guide\n"} {
			equal(t, "the rebased tree's "+name, files[name], want)
		}
		equal(t, "the rebased commit's diff from main", git(t, clone, "diff", "--name-only", fixed, string(commit)), "notes/change.txt")
		want := contract.StageOutput{RepoID: repo.ID, Base: contract.GitSHA(fixed), Commit: commit, Ref: outRefOf(rebased.ID)}
		if rebased.Output == nil || !reflect.DeepEqual(*rebased.Output, want) {
			t.Fatalf("rebased check output %+v, want %+v", rebased.Output, want)
		}
		equal(t, "the rebased check's out ref", refIn(t, repo.Path, outRefOf(rebased.ID)), string(commit))
		wantRecordedOutput(t, repo, impl, recorded)
		if o := out.detail.Task.Outcome; o == nil || o.Code != "checked" {
			t.Fatalf("outcome %+v, want checked", o)
		}
	})
}

// A change that conflicts with main's: the rebased check ends rebase_conflict with no result, creates no container and
// no out ref, and opens a failure gate on its run at once offering rebase_retry again; main and the recorded output
// stay as they were.
func TestRebaseConflictFailsTheCheckBeforeAnyContainer(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		var moved string
		out := runRebaseFlow(t, f, rebaseFlow{repo: repo, exits: []string{"3"}, answers: []contract.Key{"rebase_retry"},
			edit: editFiles(map[string]string{"src/main.go": "package main\n\n// the task's line\n"}),
			before: func(t *testing.T, _ int) {
				commitFiles(t, repo.Remote, map[string]string{"src/main.go": "package main\n\n// main's line\n"}, "main edits it too")
				moved = mainHead(t, repo)
			}})
		runs := wantStages(t, out.detail, "implement", "check", "check")
		impl, rebased := runs[0], runs[2]
		if impl.Output == nil {
			t.Fatalf("implement %s(%s) recorded no output", impl.State, optional(impl.FailureClass))
		}
		if rebased.State != contract.StageRunStateFailed || rebased.FailureClass == nil ||
			*rebased.FailureClass != contract.FailureClassRebaseConflict {
			t.Fatalf("rebased check %s(%s), want failed(rebase_conflict)", rebased.State, optional(rebased.FailureClass))
		}
		if rebased.Result != nil || rebased.Output != nil {
			t.Errorf("a check that never ran stored result %v and output %v", rebased.Result, rebased.Output)
		}
		if create, execs := checkContainer(t, f, rebased.ID); create != nil || len(execs) != 0 {
			t.Errorf("the conflicting check created container %q with %d commands, want none", create, len(execs))
		}
		equal(t, "the conflicting check's out ref", refIn(t, repo.Path, outRefOf(rebased.ID)), "")
		wantRecordedOutput(t, repo, impl, impl.Output.Commit)
		equal(t, "origin main", mainHead(t, repo), moved)

		g := openFailureGate(out.detail)
		if g == nil || g.StageRunID == nil || *g.StageRunID != rebased.ID || g.Context.FailureClass == nil ||
			*g.Context.FailureClass != contract.FailureClassRebaseConflict {
			t.Fatalf("open gate %+v, want a failure gate on the conflicting check naming rebase_conflict", g)
		}
		offered := false
		for _, o := range g.Options {
			offered = offered || o.ID == "rebase_retry"
		}
		if !offered {
			t.Errorf("the conflict's gate offers %+v, want rebase_retry again", g.Options)
		}
		equal(t, "task state", out.detail.Task.State, contract.TaskStateBlocked)
	})
}
