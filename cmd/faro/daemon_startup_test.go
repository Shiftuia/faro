package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/daemon"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
)

// failingSweep is an agent runtime whose leftover containers cannot be swept.
type failingSweep struct {
	worker.AgentRuntime
	err error
}

func (s failingSweep) Sweep(context.Context, func(context.Context, contract.UUID) (bool, error)) error {
	return s.err
}

// K-63. A failure in the worker's startup recovery, its container sweep, must
// refuse the start before the bind callback.
func TestWorkerRecoveryPrecedesBind(t *testing.T) {
	ctx := liveContext(t)
	db, err := store.OpenWriter(ctx, filepath.Join(t.TempDir(), "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.MigrateUp(ctx, db); err != nil {
		t.Fatal(err)
	}

	attemptedBind := false
	bind := func(context.Context, *engine.Engine) (daemon.Loop, error) {
		attemptedBind = true
		return func(ctx context.Context) error { return ctx.Err() }, nil
	}
	cfg := contract.Config{Broker: contract.ConfigBrokerFake}
	errSweep := errors.New("container sweep failed")
	deps := worker.Dependencies{Now: time.Now, AgentRuntime: failingSweep{err: errSweep}}
	err = runDaemon(ctx, db, cfg, staticRoles(""), nil, deps, bind)
	if !errors.Is(err, errSweep) {
		t.Fatalf("want the container sweep's error, got %v", err)
	}
	if attemptedBind {
		t.Error("daemon began binding before worker recovery failed")
	}
}

// K-53. Startup removes every pin an earlier daemon left in a configured clone, even when no Prepare reuses its run
// id, before anything is bound or dispatched; the clone's own refs stay.
func TestDaemonReconcilesLeftoverPins(t *testing.T) {
	ctx := liveContext(t)
	clone := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=fixture",
			"-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = clone
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "fixture")
	pin := git("rev-parse", "HEAD")
	const leftover, keep = "refs/faro/pin/0193a1b2-0001-7000-8000-000000000001", "refs/tags/keep-local"
	git("update-ref", leftover, pin)
	git("update-ref", keep, pin)
	git("pack-refs", "--all")

	db, err := store.OpenWriter(ctx, filepath.Join(t.TempDir(), "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.MigrateUp(ctx, db); err != nil {
		t.Fatal(err)
	}
	cfg := contract.Config{Broker: contract.ConfigBrokerFake, Timeouts: contract.ConfigTimeouts{GitS: 30, GitFetchS: 30},
		Repos: []contract.ConfigReposElem{{ID: "fixture", Path: contract.AbsPath(clone), Remote: clone}}}
	errBound := errors.New("bound after startup")
	bind := func(context.Context, *engine.Engine) (daemon.Loop, error) { return nil, errBound }
	if err := runDaemon(ctx, db, cfg, staticRoles(""), nil, worker.Dependencies{Now: time.Now}, bind); !errors.Is(err, errBound) {
		t.Fatalf("want the daemon to reach its listeners after startup, got %v", err)
	}
	if got := git("for-each-ref", "--format=%(refname)", "refs/faro/pin/"); got != "" {
		t.Errorf("daemon startup left an earlier run's pin behind: %s", got)
	}
	if got := git("rev-parse", keep); got != pin {
		t.Errorf("daemon startup moved the clone's own ref %s to %q", keep, got)
	}
}
