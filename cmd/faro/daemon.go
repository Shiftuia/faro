package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
)

// port stands for the broker an adapter provides: the writer and the adapter each
// need the other, so the writer is built over this and the adapter put in it.
type port struct{ broker.Broker }

// resolvedLauncher substitutes the daemon's own startup resolution of the
// hostres executable (ADR 0031, AC-3) for the launcher's own argv[0]: the
// service manager that runs the unit does not share the daemon's PATH, so
// the adapter names only "hostres" and leaves resolving it to the caller
// starting the unit.
type resolvedLauncher struct {
	broker.Launcher
	executable string
}

func (l resolvedLauncher) Launch(ctx context.Context, run broker.Run, payload []string) (broker.Launch, error) {
	launch, err := l.Launcher.Launch(ctx, run, payload)
	if err != nil || l.executable == "" || len(launch.Argv) == 0 {
		return launch, err
	}
	launch.Argv = append([]string{l.executable}, launch.Argv[1:]...)
	return launch, nil
}

// loop runs one part of the daemon until its context ends.
type loop func(context.Context) error

// serving is what the process adds once recovery has committed and before
// anything is dispatched: it applies the configuration and opens the listeners,
// and returns the loop that serves them. An error stops the start.
type serving func(ctx context.Context, writer *engine.Engine) (loop, error)

// runDaemon composes the writer, the configured broker, the worker and dispatch
// over a migrated database and the host's ports, and runs them until ctx ends or
// one of them fails. deps holds the worker's host ports; the writer, the launcher
// and the git timeouts are filled in here, and so is the repo checkout when the
// host brings none. The process lock and the checks of the configuration are the
// caller's. open, when given, opens the listeners once recovery has committed.
func runDaemon(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	skillsCommit contract.GitSHA,
	transport http.RoundTripper,
	deps worker.Dependencies,
	open ...serving,
) error {
	if _, stub := deps.Systemd.(unbuilt); stub {
		// No unit can run, so nothing may be scheduled, given capacity or dispatched.
		return runAPI(ctx, db, cfg, skillsCommit, deps.Now, open)
	}
	capacity := &port{broker.Local(cfg.Broker)}
	writer := engine.NewWithBroker(db, cfg, skillsCommit, deps.Now, nil, capacity)
	loops := []loop{writer.Run}
	switch cfg.Broker {
	case contract.ConfigBrokerHostres:
		manager := hostres.New(hostres.StateFor(writer), cfg, transport)
		capacity.Broker = manager
		deps.Launcher = resolvedLauncher{Launcher: manager, executable: deps.HostresExecutable}
		loops = append(loops, manager.Run)
	case contract.ConfigBrokerNone, contract.ConfigBrokerFake:
		launcher, ok := capacity.Broker.(broker.Launcher)
		if !ok {
			return errors.New("faro: the " + string(cfg.Broker) + " broker cannot launch a unit")
		}
		deps.Launcher = launcher
	default:
		return errors.New("faro: unknown broker " + string(cfg.Broker))
	}
	// Recovery comes before anything is scheduled, dispatched or served, and the
	// worker's own read of ended runs before a listener is bound.
	if err := writer.Startup(ctx); err != nil {
		return err
	}
	deps.State = writer
	deps.GitTimeout = time.Duration(cfg.Timeouts.GitS) * time.Second
	deps.GitFetchTimeout = time.Duration(cfg.Timeouts.GitFetchS) * time.Second
	deps.Clones = nil
	deps.Repos = make(map[contract.Key]worker.RepoRemote, len(cfg.Repos))
	for _, repo := range cfg.Repos {
		deps.Clones = append(deps.Clones, repo.Path)
		deps.Repos[repo.ID] = worker.RepoRemote{ClonePath: repo.Path, Remote: repo.Remote}
	}
	if cfg.Git != nil {
		deps.GitCredentialHelper = cfg.Git.CredentialHelper
	}
	if deps.Checkout == nil {
		// Every run's workspace is read-only inside its own container, mounted
		// from a host path a linked worktree would still register against its
		// source clone: the independent checkout reads at its pin with that
		// clone absent or moved (ADR 0026, step 10b finding 2).
		deps.Checkout = worker.IndependentCheckout(deps.GitTimeout)
	}
	jobs := worker.New(deps)
	if err := jobs.Startup(ctx); err != nil {
		return err
	}
	for _, bind := range open {
		listeners, err := bind(ctx, writer)
		if err != nil {
			return err
		}
		loops = append(loops, listeners)
	}
	runner := dispatch.NewRunner(jobs.Handle)
	loops = append(loops, func(ctx context.Context) error {
		return runner.Serve(ctx, db, writer.ClaimCommandAttempt, deps.Now)
	})
	return together(ctx, loops)
}

// runAPI is the daemon while the worker's service manager is the unbuilt stub: the
// writer recovers interrupted dispatches, the API takes intake and answers reads,
// and nothing is scheduled, given capacity or dispatched, so a submitted task
// waits in the queue instead of entering a stage no unit can run.
func runAPI(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	skillsCommit contract.GitSHA,
	now func() time.Time,
	open []serving,
) error {
	writer := engine.New(db, cfg, skillsCommit, now, nil)
	if err := writer.Startup(ctx); err != nil {
		return err
	}
	loops := make([]loop, 0, len(open))
	for _, bind := range open {
		serve, err := bind(ctx, writer)
		if err != nil {
			return err
		}
		loops = append(loops, serve)
	}
	return together(ctx, loops)
}

// together runs the loops until the first of them returns, ends the others, waits
// for all of them and returns what the first one did.
func together(ctx context.Context, loops []loop) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		running sync.WaitGroup
		once    sync.Once
		first   error
	)
	for _, run := range loops {
		running.Go(func() {
			err := run(ctx)
			once.Do(func() { first = err })
			cancel()
		})
	}
	running.Wait()
	return first
}
