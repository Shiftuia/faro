package step10_test

// Task 11067. A git step Faro runs for a run (Prepare's checkout, the harvest's, an integrate fetch) that is killed,
// as host IO pressure does (live #10652: "gitx: git clone: signal: killed", three gates in 30 minutes; #10433: a
// harvest's ls-files), is Faro's own transient failure, never the agent's: the ladder retries the stage at each
// retry.transient_backoff_s step and opens its failure gate only after the last. A git step that exits with a status
// keeps its class. The fault is the PATH's git (faultingGit) killing itself, planted per test under a directory the
// step runs in.
//
// That `PATH`'s git is `faultingGit` (task 11067, `killed_git_test.go`): the host's git, unless a test planted
// `git-faults/kill-<subcommand>.<n>` (SIGKILL) or `fail-<subcommand>.<n>` (exit 128) at or above the directory git
// runs in, each used once. `runLadder` and `landingFlow.waitOutBackoff` move a `flowClock` past the earliest waiting
// `retry_after` when a round starts nothing. A killed checkout clone, harvest `ls-files` or integrate fetch must fail
// `transient`, the retries fresh and due 60 s, then 300 s, after the previous end, the failure gate only on the third;
// one killed `ls-files` is retried and the retry records its tree (task `checked`); an `ls-files` exiting 128 stays
// `protocol_error` with the gate at once.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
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

// gitFaultDir is the directory a test plants git faults in, under any directory above the one a git step runs in.
const gitFaultDir = "git-faults"

// faultingGit is the PATH's git: real, the host's, unless a file <dir>/git-faults/<mode>-<subcommand>.<n> exists in a
// directory at or above the one git runs in. Each such file is one fault, used up by the first git of that
// subcommand to remove it (with rm, the host's, as PATH holds git alone): mode stall blocks on a FIFO, mode kill sends SIGKILL, mode fail
// exits 128 as a git refusing its repository.
func faultingGit(real, rm string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }
	return `#!/bin/sh
sub=
skip=
for a in "$@"; do
	if [ -n "$skip" ]; then skip=; continue; fi
	case "$a" in
	-c|-C) skip=1 ;;
	-*) ;;
	*) sub=$a; break ;;
	esac
done
if [ -n "$sub" ] && cd -P . 2>/dev/null; then
	d=$PWD
	while :; do
		for f in "$d"/` + gitFaultDir + `/stall-"$sub".* "$d"/` + gitFaultDir + `/kill-"$sub".* "$d"/` + gitFaultDir + `/fail-"$sub".*; do
			[ -e "$f" ] || continue
			` + quote(rm) + ` "$f" 2>/dev/null || continue
			case "${f##*/}" in
			stall-*) read -r unused < "$d/blocked-git"; exit 128 ;;
			kill-*) kill -KILL $$ ;;
			*) echo "fatal: fixture git refused $sub" >&2; exit 128 ;;
			esac
		done
		[ "$d" = / ] && break
		d=${d%/*}
		[ -n "$d" ] || d=/
	done
fi
exec ` + quote(real) + ` "$@"
`
}

// plantGitFaults puts n faults of mode (stall, kill or fail) on subcommand under dir.
func plantGitFaults(t *testing.T, dir, mode, subcommand string, n int) {
	t.Helper()
	faults := filepath.Join(dir, gitFaultDir)
	must(t, os.MkdirAll(faults, 0o700))
	for i := range n {
		must(t, os.WriteFile(filepath.Join(faults, mode+"-"+subcommand+"."+strconv.Itoa(i)), nil, 0o600))
	}
}

// gitFaultsLeft is the number of faults under dir no git has used yet.
func gitFaultsLeft(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, gitFaultDir))
	if os.IsNotExist(err) {
		return 0
	}
	must(t, err)
	return len(entries)
}

// fixtureRoot is the directory holding a run fixture's roots: every run's workspace is beneath it.
func fixtureRoot(f runFixture) string { return filepath.Dir(string(f.job.Paths.TempRoot)) }

// flowClock is a flow's clock, still within a round: the writer, the dispatcher and the worker read it, and between
// rounds a flow moves it just past the earliest retry still waiting.
type flowClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFlowClock() *flowClock { return &flowClock{now: fixtureClock()} }

func (c *flowClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *flowClock) stamp(t *testing.T) string {
	t.Helper()
	stamp, err := store.CanonicalTS(c.Now().Format(time.RFC3339Nano))
	must(t, err)
	return stamp
}

// waitOutRetry moves the clock one second past the earliest retry_after of a waiting run later than now, reporting
// false when there is none.
func (c *flowClock) waitOutRetry(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var due sql.NullString
	must(t, db.QueryRowContext(t.Context(), `SELECT min(retry_after) FROM stage_runs WHERE state = 'waiting' AND retry_after > ?`,
		c.stamp(t)).Scan(&due))
	if !due.Valid {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, due.String)
	must(t, err)
	c.mu.Lock()
	c.now = at.Add(time.Second)
	c.mu.Unlock()
	return true
}

// retryAfterOf is run's stored retry_after, the zero time when it has none.
func retryAfterOf(t *testing.T, db *sql.DB, run contract.UUID) time.Time {
	t.Helper()
	var at sql.NullString
	must(t, db.QueryRowContext(t.Context(), `SELECT retry_after FROM stage_runs WHERE id = ?`, string(run)).Scan(&at))
	if !at.Valid {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, at.String)
	must(t, err)
	return parsed
}

// ladderRun is one task of devDeclaration (implement: done ends checked) on repo through the writer, the dispatcher
// and the container worker, every round running each due start; when none is due the clock waits out the earliest
// retry. beforeExec runs in each started unit before its payload, after the agent's work (addNote).
type ladderRun struct {
	fetchTimeout time.Duration
	repo         contract.ConfigReposElem
	beforeExec   func(t *testing.T, job contract.Job)
}

type ladderOutcome struct {
	detail contract.TaskDetail
	// gatedEarly is true when a gate was open after a round that left fewer runs than the task ends with.
	gatedEarly bool
	db         *sql.DB
}

func runLadder(t *testing.T, f runFixture, run ladderRun) ladderOutcome {
	t.Helper()
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	withDev(t, &cfg, run.repo, 4096)
	cfg.Retry.TransientBackoffS = []int{60, 300}
	clock := newFlowClock()
	rev := contract.GitSHA(strings.Repeat("a", 40))
	local := broker.NewNone()
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), clock.Now, nil, local)
	reply := submitDeclared(t, writer, devDeclaration(t), run.repo.ID, nil)
	units := &quietUnit{}
	deps := worker.Dependencies{
		GitFetchTimeout: run.fetchTimeout,
		State:           writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: clock.Now, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Checkout: pinnedCheckout, Repos: shipped.Remotes(cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive, SecretScanner: gitleaks.New(string(cfg.Harvest.Gitleaks)),
	}
	w := containerWorker(f.settings, deps)
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
		f.fake.put(t, "turn-false", string(devTurn(t, job, nil)))
		f.fake.put(t, "turn-true", string(devTurn(t, job, nil)))
		f.fake.put(t, "running", runName(job.StageRunID))
		addNote(t, string(job.Paths.Workspace))
		if run.beforeExec != nil {
			run.beforeExec(t, job)
		}
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
	}
	detail := func() contract.TaskDetail {
		d, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(clock.stamp(t)), reply.TaskID)
		must(t, err)
		if !found {
			t.Fatal("the rw-main task is missing")
		}
		return d
	}
	var rounds []contract.TaskDetail
	handled := map[contract.UUID]bool{}
	for range 12 {
		started := 0
		must(t, dispatch.Once(ctx, db, clock.stamp(t), 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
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
		rounds = append(rounds, detail())
		if started == 0 {
			if !clock.waitOutRetry(t, db) {
				break
			}
			must(t, writer.Schedule(ctx))
		}
	}
	out := ladderOutcome{detail: detail(), db: db}
	for _, d := range rounds {
		if len(d.Gates) != 0 && len(d.StageRuns) < len(out.detail.StageRuns) {
			out.gatedEarly = true
		}
	}
	return out
}

// wantTransientLadder requires runs to be one stage's attempts 1..len(runs), each failed(transient) with no output
// and no out ref in repo, each retry fresh and due the configured backoff step after its predecessor's end.
func wantTransientLadder(t *testing.T, db *sql.DB, repo contract.ConfigReposElem, runs []contract.StageRunRecord, backoff []int) {
	t.Helper()
	for i, r := range runs {
		if r.State != contract.StageRunStateFailed || optional(r.FailureClass) != string(contract.FailureClassTransient) ||
			r.Output != nil || r.Attempt != i+1 || r.Stage != runs[0].Stage {
			t.Fatalf("runs %q, want %d attempts of %s, each failed(transient) with no output", ended(runs), len(runs), runs[0].Stage)
		}
		if got := refIn(t, repo.Path, outRefOf(r.ID)); got != "" {
			t.Errorf("the failed run %s#%d left its out ref at %s", r.Stage, r.Attempt, got)
		}
		if i == 0 {
			continue
		}
		wantRetryDue(t, db, runs[i-1], r, backoff[i-1])
	}
}

// wantRetryDue requires retry to be prev's fresh retry, due seconds after prev's end.
func wantRetryDue(t *testing.T, db *sql.DB, prev, retry contract.StageRunRecord, seconds int) {
	t.Helper()
	if retry.ResumedFrom != nil {
		t.Errorf("the retry %s#%d resumed from %s, want a fresh run", retry.Stage, retry.Attempt, *retry.ResumedFrom)
	}
	if prev.EndedAt == nil {
		t.Fatalf("%s#%d has no end", prev.Stage, prev.Attempt)
	}
	end, err := time.Parse(time.RFC3339Nano, string(*prev.EndedAt))
	must(t, err)
	if got, want := retryAfterOf(t, db, retry.ID), end.Add(time.Duration(seconds)*time.Second); !got.Equal(want) {
		t.Errorf("%s#%d is due at %s, want %d s after its predecessor's end (%s)", retry.Stage, retry.Attempt, got, seconds, want)
	}
}

// wantOneTransientGate requires the task's one gate to be a failure gate on run for transient.
func wantOneTransientGate(t *testing.T, gates []contract.GateRecord, run contract.StageRunRecord) {
	t.Helper()
	if len(gates) != 1 || gates[0].Kind != contract.GateKindFailure || gates[0].StageRunID == nil || *gates[0].StageRunID != run.ID {
		t.Fatalf("gates %+v, want one failure gate on %s#%d", gates, run.Stage, run.Attempt)
	}
	if c := gates[0].Context.FailureClass; c == nil || *c != contract.FailureClassTransient {
		t.Errorf("the gate's failure class is %v, want transient", c)
	}
}

// AC-1. Prepare's checkout clone killed on every attempt: each attempt fails transient before any container, the
// retries wait 60 s, then 300 s, and only the third failure, past the ladder, opens the failure gate.
func TestAKilledCheckoutRetriesOnTheBackoffLadderThenGates(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		plantGitFaults(t, fixtureRoot(f), "kill", "clone", 3)
		out := runLadder(t, f, ladderRun{repo: repo})
		runs := out.detail.StageRuns
		if len(runs) != 3 {
			t.Fatalf("runs %q, want three attempts: the first and the two retries of the ladder", ended(runs))
		}
		wantTransientLadder(t, out.db, repo, runs, []int{60, 300})
		if out.gatedEarly {
			t.Error("a gate opened before the ladder's last retry failed")
		}
		wantOneTransientGate(t, out.detail.Gates, runs[2])
		if left := gitFaultsLeft(t, fixtureRoot(f)); left != 0 {
			t.Errorf("%d killed clones were never reached: each attempt clones once", left)
		}
		if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
			t.Error("a run whose checkout was killed reached a container command")
		}
	})
}

// AC-1. The harvest's ls-files killed after the agent's done: the run fails transient, recording nothing, and its
// retry, 60 s later, records its tree and the task ends checked with no gate.
func TestAKilledHarvestStepRetriesAndTheRetryRecordsItsTree(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		planted := false
		out := runLadder(t, f, ladderRun{repo: repo, beforeExec: func(t *testing.T, _ contract.Job) {
			if !planted {
				planted = true
				plantGitFaults(t, fixtureRoot(f), "kill", "ls-files", 1)
			}
		}})
		runs := out.detail.StageRuns
		if len(runs) != 2 {
			t.Fatalf("runs %q, want the killed harvest's run and its one retry", ended(runs))
		}
		wantTransientLadder(t, out.db, repo, runs[:1], nil)
		wantRetryDue(t, out.db, runs[0], runs[1], 60)
		if runs[1].State != contract.StageRunStateSucceeded || runs[1].Output == nil {
			t.Fatalf("the retry is %s(%s) with output %v, want succeeded with its tree", runs[1].State,
				optional(runs[1].FailureClass), runs[1].Output)
		}
		o := runs[1].Output
		equal(t, "the retry's out ref", refIn(t, repo.Path, outRefOf(runs[1].ID)), string(o.Commit))
		equal(t, "the retry's changed paths", changedPaths(t, repo.Path, string(o.Base), string(o.Commit)), "notes/change.txt")
		if len(out.detail.Gates) != 0 {
			t.Errorf("gates %+v, want none: one killed harvest is retried", out.detail.Gates)
		}
		if o := out.detail.Task.Outcome; o == nil || o.Code != "checked" {
			t.Errorf("task outcome %+v, want checked", o)
		}
		if left := gitFaultsLeft(t, fixtureRoot(f)); left != 0 {
			t.Error("the harvest never ran ls-files")
		}
	})
}

// AC-1, the other side. A harvest git step that exits with a status, as git refusing a repository the agent's turn
// broke, is no infrastructure failure: protocol_error naming the step, the failure gate at once and no retry.
func TestAHarvestGitStepThatExitsWithAStatusGatesAtOnce(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		out := runLadder(t, f, ladderRun{repo: repo, beforeExec: func(t *testing.T, _ contract.Job) {
			plantGitFaults(t, fixtureRoot(f), "fail", "ls-files", 1)
		}})
		runs := out.detail.StageRuns
		if len(runs) != 1 || runs[0].State != contract.StageRunStateFailed ||
			optional(runs[0].FailureClass) != string(contract.FailureClassProtocolError) || runs[0].Output != nil {
			t.Fatalf("runs %q, want one failed(protocol_error) with no output and no retry", ended(runs))
		}
		gates := out.detail.Gates
		if len(gates) != 1 || gates[0].Kind != contract.GateKindFailure || gates[0].StageRunID == nil || *gates[0].StageRunID != runs[0].ID {
			t.Fatalf("gates %+v, want one failure gate on the run", gates)
		}
		if left := gitFaultsLeft(t, fixtureRoot(f)); left != 0 {
			t.Error("the harvest never ran ls-files")
		}
	})
}

// AC-1. Integrate's fetch of main killed on every attempt: each integrate run fails transient with main unmoved, the
// retries wait 60 s, then 300 s, and only the third failure opens the failure gate.
func TestAKilledIntegrateFetchRetriesOnTheBackoffLadderThenGates(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := mainHead(t, repo)
		repoRoot := filepath.Dir(string(repo.Path))
		out := runLandingFlow(t, f, landingFlow{repo: repo, waitOutBackoff: true,
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{{stage: "implement", edit: addNote}}}},
			beforeIntegrate: func(t *testing.T, _ fakePodman, _ int, _ contract.Job) {
				plantGitFaults(t, repoRoot, "kill", "fetch", 1)
			}})
		runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate", "integrate", "integrate")
		wantTransientLadder(t, out.db, repo, runs[3:], []int{60, 300})
		wantOneTransientGate(t, out.details[0].Gates, runs[5])
		equal(t, "the remote's main", mainHead(t, repo), m0)
		equal(t, "live main", liveMain(t, repo), m0)
		if left := gitFaultsLeft(t, repoRoot); left != 0 {
			t.Errorf("%d killed fetches were never reached: each integrate run fetches main", left)
		}
	})
}

func TestStalledPrepareFetchRetriesWithBackoffBeforeGating(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		f := preparedRun(t)
		withGit(t, f, lookGit(t))
		root := filepath.Dir(string(repo.Path))
		must(t, syscall.Mkfifo(filepath.Join(root, "blocked-git"), 0600))
		plantGitFaults(t, root, "stall", "fetch", 3)
		out := runLadder(t, f, ladderRun{repo: repo, fetchTimeout: time.Second})
		runs := out.detail.StageRuns
		if len(runs) != 3 || out.gatedEarly {
			t.Fatalf("runs %q, early gate %t, want three attempts before gating", ended(runs), out.gatedEarly)
		}
		wantTransientLadder(t, out.db, repo, runs, []int{60, 300})
		wantOneTransientGate(t, out.detail.Gates, runs[2])
		equal(t, "unused fetch faults", gitFaultsLeft(t, root), 0)
		if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
			t.Error("a stalled Prepare fetch reached a container")
		}
	})
}
