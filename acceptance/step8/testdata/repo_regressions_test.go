package main_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	faro "github.com/Shiftuia/faro/cmd/faro"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
)

// K-46, ADR 0020. A host checkout receives the SHA Prepare pinned even
// when the ref already names a different commit by the time of checkout.
func TestDaemonPassesPinnedSHAToCheckout(t *testing.T) {
	repo, pin := initPrepareRepo(t, repoTempRoot)
	newHead := gitPrepare(t, string(repo.Path), "rev-parse", "HEAD")
	moveRepoRefOnLookup(t, repo, newHead)
	trace := tracePrepareGit(t)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		task := seedRepoDaemon(b, repo, "host-checkout-pin")
		deps := repoDaemonPorts(b)
		calls := make(chan repoPins, 1)
		setFixtureCheckout(&deps, func(_ context.Context, _ contract.Job, pins repoPins) error {
			select {
			case calls <- pins:
			default:
				t.Error("Prepare called Checkout again for the same workspace")
			}
			return nil
		})
		bootRepoDaemon(b, deps)
		j := daemonJob(b, task, "execute", 1)
		process := b.invocation(j)
		checkMovedRepoPin(t, trace, repo, newHead)
		var pins repoPins
		select {
		case pins = <-calls:
		default:
			t.Fatal("Prepare launched without calling the host Checkout")
		}
		if got, ok := pins[repo.ID]; !ok || got != contract.GitSHA(pin) || len(pins) != 1 {
			t.Errorf("host Checkout received pins %v, want %s=%s from Prepare's lookup", pins, repo.ID, pin)
		}
		want(t, filepath.Dir(process.input.Env["TMPDIR"]), filepath.Join(string(j.Paths.TempRoot), repoTempRoot))
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}

// K-42, ADR 0020. A clone with a stale tracking ref must fetch before
// either the workspace or the contract takes its pin.
func TestDaemonFetchesBeforePinningRepo(t *testing.T) {
	repo, stale := initPrepareRepo(t, repoTempRoot)
	const freshRoot = "fetched-tmp"
	const freshContents = "contents only on the upstream\n"
	must(t, os.WriteFile(filepath.Join(repo.Remote, "tracked.txt"), []byte(freshContents), 0600))
	must(t, os.WriteFile(filepath.Join(repo.Remote, "faro-contract.toml"), []byte(repoDeclaration(repo.ID, freshRoot)), 0600))
	gitPrepare(t, repo.Remote, "commit", "-qam", "advance upstream after cloning")
	fresh := gitPrepare(t, repo.Remote, "rev-parse", "HEAD")
	want(t, gitPrepare(t, string(repo.Path), "rev-parse", "refs/remotes/origin/main"), stale)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		task := seedRepoDaemon(b, repo, "fetch-before-pin")
		bootRepoDaemon(b, repoDaemonPorts(b))
		j := daemonJob(b, task, "execute", 1)
		process := b.invocation(j)
		want(t, gitPrepare(t, string(j.Paths.Workspace), "rev-parse", "HEAD"), fresh)
		want(t, string(read(t, filepath.Join(string(j.Paths.Workspace), "tracked.txt"))), freshContents)
		want(t, filepath.Dir(process.input.Env["TMPDIR"]), filepath.Join(string(j.Paths.TempRoot), freshRoot))
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}

// K-42. A ref mapped by the clone config must keep its tip even when it is
// checked out. Prepare still fetches and runs at the requested destination.
func TestDaemonFetchUpdatesOnlyItsDestination(t *testing.T) {
	for _, mode := range []string{"unattached-branch", "checked-out-branch"} {
		t.Run(mode, func(t *testing.T) {
			repo, stale := initPrepareRepo(t, repoTempRoot)
			clone := string(repo.Path)
			const protectedBranch = "keep-local"
			const protectedRef = "refs/heads/" + protectedBranch
			gitPrepare(t, clone, "branch", protectedBranch, stale)
			if mode == "checked-out-branch" {
				gitPrepare(t, clone, "checkout", "-q", protectedBranch)
			}
			gitPrepare(t, clone, "config", "--add", "remote.origin.fetch", "+refs/heads/main:"+protectedRef)
			const contents = "fetched without moving the local branch\n"
			must(t, os.WriteFile(filepath.Join(repo.Remote, "tracked.txt"), []byte(contents), 0600))
			gitPrepare(t, repo.Remote, "commit", "-qam", "advance the mapped upstream branch")
			fresh := gitPrepare(t, repo.Remote, "rev-parse", "HEAD")
			want(t, gitPrepare(t, clone, "rev-parse", "refs/remotes/origin/main"), stale)

			synctest.Test(t, func(t *testing.T) {
				b := newLab(t, "none")
				defer b.close()
				task := seedRepoDaemon(b, repo, "fetch-only-its-destination")
				bootRepoDaemon(b, repoDaemonPorts(b))
				j := daemonJob(b, task, "execute", 1)
				b.until("Prepare launch or failure", func() bool {
					return b.state(j) == "failed" || b.units.callCounts().starts != 0
				})
				if got := gitPrepare(t, clone, "rev-parse", protectedRef); got != stale {
					t.Errorf("fetch moved %s from %s to %s", protectedRef, stale, got)
				}
				if b.units.callCounts().starts != 1 {
					t.Fatalf("Prepare did not launch with a custom fetch mapping: state=%s, failure=%s", b.state(j),
						scalar[string](t, b.peer, "SELECT coalesce(failure_class,'') FROM stage_runs WHERE id=?", j.StageRunID))
				}
				work := string(j.Paths.Workspace)
				want(t, gitPrepare(t, work, "rev-parse", "HEAD"), fresh)
				want(t, string(read(t, filepath.Join(work, "tracked.txt"))), contents)
				b.finish(j)
				b.terminal(j, "succeeded", "")
			})
		})
	}
}

// K-42. Block the clone's fetch at the process boundary. The separate fetch
// deadline must kill it and report a typed failure before pinning or launch.
func TestDaemonReportsGitFetchTimeout(t *testing.T) {
	repo, _ := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	trace := tracePrepareGit(t)
	t.Setenv("FARO_TEST_BLOCK_FETCH", clone)
	b := newLab(t, "none")
	defer b.units.killPayload()
	// A live subprocess blocks synctest's clock. Use the real deadline and an
	// outer context shorter than git_s so the generic timeout cannot pass.
	bound := livewait.Bound(t)
	b.cfg.Timeouts.GitFetchS = 1
	b.cfg.Timeouts.GitS = 2 * int(bound/time.Second)
	task := seedRepoDaemon(b, repo, "fetch-deadline")
	deps := repoDaemonPorts(b)
	b.units.execPayload = worker.New(deps).Exec
	ctx, cancel := context.WithTimeout(t.Context(), bound)
	done := make(chan error, 1)
	go func() { done <- faro.Step8RunDaemon(ctx, b.db, b.cfg, revision, nil, deps) }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, ctx.Err()) {
			t.Errorf("production daemon: %v", err)
		}
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var raw string
	for raw == "" && b.units.callCounts().starts == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("blocked git fetch did not end the run under timeouts.git_fetch_s")
		case <-tick.C:
			raw = scalar[string](t, b.peer, `SELECT coalesce((SELECT e.payload_json FROM events e
JOIN stage_runs r ON r.id=e.stage_run_id WHERE r.task_id=? AND r.stage='execute' AND r.attempt=1
AND e.kind='stage_run.ended'), '')`, task)
		}
	}
	var fetched, pinned bool
	for line := range strings.SplitSeq(string(read(t, trace)), "\n") {
		if call, ok := strings.CutPrefix(line, "call\t"+clone+"\t"); ok {
			fetched = fetched || slices.Contains(strings.Split(call, "\t"), "fetch")
		}
		pinned = pinned || strings.HasPrefix(line, "ref\t"+clone+"\t")
	}
	if !fetched || pinned || b.units.callCounts().starts != 0 {
		t.Errorf("blocked fetch must fail before pinning and launch: fetch=%t, pin=%t, launches=%d",
			fetched, pinned, b.units.callCounts().starts)
	}
	if raw == "" {
		t.Fatal("Prepare launched a unit without a typed fetch timeout")
	}
	end := parse[contract.EventPayloadStageRunEnded](t, []byte(raw))
	want(t, end.State, contract.TerminalStageRunStateFailed)
	if end.Failure == nil {
		t.Fatal("failed run omitted its typed fetch timeout")
	}
	want(t, end.Failure.Class, contract.FailureClassGitFetchTimeout)
}

// K-53. The daemon must remove an old run's pin even when no Prepare reuses its ID.
func TestDaemonReconcilesLeftoverPins(t *testing.T) {
	repo, pin := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.instructions = func(context.Context, contract.Job) (string, string, error) {
			return "", "", errors.New("end Prepare after checkout")
		}
		b.bootWithRepoCheckout()
		job := b.start(b.intakeWithRepos("leftover-pin", "research.repo", primaryRepo()), "execute")
		b.terminal(job, "failed", "spawn_error")
		b.shutdown()

		// Model the ref left by a previous daemon irrespective of that daemon's cleanup.
		ref := "refs/faro/pin/" + string(job.StageRunID)
		gitPrepare(t, clone, "update-ref", ref, pin)
		const keep = "refs/tags/keep-local"
		gitPrepare(t, clone, "update-ref", keep, pin)
		gitPrepare(t, clone, "pack-refs", "--all")
		want(t, gitPrepare(t, clone, "rev-parse", ref), pin)

		bootRepoDaemon(b, repoDaemonPorts(b))
		b.pump()
		select {
		case <-b.runDone[0]:
			t.Fatal("production daemon exited during startup")
		default:
		}
		if got := gitPrepare(t, clone, "for-each-ref", "--format=%(refname)", ref); got != "" {
			t.Errorf("daemon startup left the previous run's pin behind: %s", got)
		}
		want(t, gitPrepare(t, clone, "rev-parse", keep), pin)
	})
}

func seedRepoDaemon(b *lab, repo contract.ConfigReposElem, key string) contract.UUID {
	b.t.Helper()
	b.cfg.Repos[0] = repo
	b.pin(shipped.WorkTypes(b.t))
	b.e = engine.New(b.db, b.cfg, revision, time.Now, nil)
	return b.intakeWithRepos(key, "research.repo", primaryRepo())
}

func repoDaemonPorts(b *lab) worker.Dependencies {
	return worker.Dependencies{
		Systemd: b.units, Process: b.process, Now: time.Now, Revision: revision, Executable: "faro",
		Runners: step8Runners(b.t),
		Instructions: func(context.Context, contract.Job) (string, string, error) {
			return roleText, stageText, nil
		},
	}
}

func bootRepoDaemon(b *lab, deps worker.Dependencies) {
	b.t.Helper()
	b.units.execPayload = worker.New(deps).Exec
	b.run, b.halt = context.WithCancel(b.t.Context())
	b.background("production daemon", func(ctx context.Context) error {
		return faro.Step8RunDaemon(ctx, b.db, b.cfg, revision, nil, deps)
	})
}
