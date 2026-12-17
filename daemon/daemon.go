// Package daemon composes the writer, the configured broker, the worker and dispatch over a migrated
// database and the host's ports: the one composition `faro serve` runs and the acceptance suites exercise.
package daemon

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/maintenance"
	"github.com/Shiftuia/faro/transcripts"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

// port stands for the broker an adapter provides: the writer and the adapter each
// need the other, so the writer is built over this and the adapter put in it.
type port struct{ broker.Broker }

// Capacity is the capacity broker of the configured remote adapter: it launches the units it granted and runs its
// own loop. The adapter is the caller's to name (only the composition root may), so Run takes it built.
type Capacity interface {
	broker.Broker
	broker.Launcher
	Run(context.Context) error
}

// Remote builds the adapter over the writer once it exists, for a configuration whose broker is hostres.
type Remote func(writer *engine.Engine) Capacity

// Loop runs one part of the daemon until its context ends.
type Loop func(context.Context) error

// Serving is what the process adds once recovery has committed and before
// anything is dispatched: each one builds on the writer to add one thing the
// daemon runs alongside it, such as the listeners or the notifications
// dispatch loop, and returns the Loop that runs it. An error stops the start.
type Serving func(ctx context.Context, writer *engine.Engine) (Loop, error)

// Run composes the writer, the configured broker, the worker and dispatch
// over a migrated database and the host's ports, and runs them until ctx ends or
// one of them fails. deps holds the worker's host ports; the writer, the launcher
// and the git timeouts are filled in here, and so is the repo checkout when the
// host brings none. The process lock and the checks of the configuration are the
// caller's. open, when given, opens the listeners once recovery has committed.
func Run(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	roles engine.Roles,
	remote Remote,
	deps worker.Dependencies,
	open ...Serving,
) error {
	capacity := &port{broker.Local(cfg.Broker)}
	writer := engine.NewWithBroker(db, cfg, roles, deps.Now, nil, capacity)
	writer.SetProbedCLIs(worker.UsageReportingCLIs(deps.Runners))
	writer.SetMCPCLIs(worker.MCPCLIs(deps.Runners))
	// The worker and GC share one clone-lock registry: a prune never runs while the worker is
	// still fetching, checking out or removing a pin of the same clone.
	deps.CloneLocks = gitx.NewCloneLocks()
	cacheGC := maintenance.New(db, cfg, deps.Now, deps.CloneLocks).WithAdmissionGate(writer).WithTranscriptRecorder(writer).
		WithNormalizers(deps.Normalizers)
	loops := []Loop{writer.Run, dispatch.NewMaintenance(db, writer, cacheGC, deps.Now).Serve}
	switch cfg.Broker {
	case contract.ConfigBrokerHostres:
		if remote == nil {
			return errors.New("faro: the hostres broker needs its adapter")
		}
		manager := remote(writer)
		capacity.Broker = manager
		deps.Launcher = manager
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
	// worker's own read of ended runs before a listener is bound. The caller
	// already checked startup integrity and registered the build's reference
	// rows over a writer of its own, before this one existed, so recovery here
	// finds every value it needs.
	if err := writer.Startup(ctx); err != nil {
		return err
	}
	deps.State = writer
	withRepoGit(cfg, &deps)
	if deps.Checkout == nil {
		// Every run's workspace is read-only inside its own container, mounted
		// from a host path a linked worktree would still register against its
		// source clone: the independent checkout reads at its pin with that
		// clone absent or moved (ADR 0026).
		deps.Checkout = prepare.IndependentCheckout(deps.GitTimeout)
	}
	jobs := worker.New(deps)
	if err := jobs.Startup(ctx); err != nil {
		return err
	}
	writer.SetIntakeGuard(repoContractGuard(cfg, jobs))
	for _, bind := range open {
		listeners, err := bind(ctx, writer)
		if err != nil {
			return err
		}
		loops = append(loops, listeners)
	}
	loops = append(loops, releaseLoop(jobs))
	runner := dispatch.NewRunner(jobs.Handle)
	loops = append(loops, func(ctx context.Context) error {
		return runner.Serve(ctx, db, writer.ClaimCommandAttempt, deps.Now)
	})
	return together(ctx, loops)
}

// releaseEvery is how often the worker looks for workspaces whose gate was answered or whose task
// ended: an end releases its own run's, so only a gated run waits for this.
const releaseEvery = time.Minute

// releaseLoop runs ReleaseWorkspaces at start and then every releaseEvery until ctx ends. A failed
// pass is logged by the worker per run, never ends the daemon: GC is the safety net.
func releaseLoop(jobs *worker.Worker) Loop {
	return func(ctx context.Context) error {
		tick := time.NewTicker(releaseEvery)
		defer tick.Stop()
		for {
			if err := jobs.ReleaseWorkspaces(ctx); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "faro_workspace_release_failed", "error", err.Error())
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
		}
	}
}

// withRepoGit fills the worker's git settings and configured repos from cfg.
func withRepoGit(cfg contract.Config, deps *worker.Dependencies) {
	deps.GitTimeout = time.Duration(cfg.Timeouts.GitS) * time.Second
	deps.GitFetchTimeout = time.Duration(cfg.Timeouts.GitFetchS) * time.Second
	deps.Clones = nil
	deps.Repos = make(map[contract.Key]prepare.RepoRemote, len(cfg.Repos))
	for _, repo := range cfg.Repos {
		deps.Clones = append(deps.Clones, repo.Path)
		deps.Repos[repo.ID] = prepare.RepoRemote{ClonePath: repo.Path, Remote: repo.Remote}
	}
	if cfg.Git != nil {
		deps.GitCredentialHelper = cfg.Git.CredentialHelper
	}
}

// repoContractGuard is the read of each task repo's contract at its main branch at intake and release: an unusable
// one, a check timeout among its faults, refuses the task naming the repo before any queue time or agent work (tasks
// 7548, 18372). It also returns each repo's model_data_use ceiling for the task to snapshot (ADR 0037). A work type that needs [dev] settings also needs them to resolve against the config's images.
func repoContractGuard(cfg contract.Config, jobs *worker.Worker) engine.IntakeGuard {
	servesDev := func(declared *contract.RepoContract, id contract.Key) error {
		return prepare.ServesDev(declared, id, func(toolchain string) bool { _, ok := cfg.Images[toolchain]; return ok })
	}
	return func(ctx context.Context, ids []contract.Key, needsDev bool) ([]*contract.DataUse, string) {
		var serves func(*contract.RepoContract, contract.Key) error
		if needsDev {
			serves = servesDev
		}
		ceilings := make([]*contract.DataUse, 0, len(ids))
		for _, id := range ids {
			// A repo the config does not hold has no contract to read: it counts as no ceiling.
			var ceiling *contract.DataUse
			for _, repo := range cfg.Repos {
				if repo.ID != id {
					continue
				}
				c, why := jobs.ReadIntakeContract(ctx, repo, serves)
				if why != "" {
					return nil, why
				}
				ceiling = c
			}
			ceilings = append(ceilings, ceiling)
		}
		return ceilings, ""
	}
}

// RunAPI is the daemon while the worker's service manager is the unbuilt stub: the
// writer recovers interrupted dispatches, the API takes intake and answers reads,
// and nothing is scheduled, given capacity or dispatched, so a submitted task
// waits in the queue instead of entering a stage no unit can run.
func RunAPI(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	roles engine.Roles,
	now func() time.Time,
	normalizers map[contract.CLI]transcripts.Normalizer,
	open []Serving,
) error {
	writer := engine.New(db, cfg, roles, now, nil)
	// No run is dispatched here, but intake still reads each task repo's contract, through a worker used for its git alone.
	guardDeps := worker.Dependencies{Now: now}
	withRepoGit(cfg, &guardDeps)
	writer.SetIntakeGuard(repoContractGuard(cfg, worker.New(guardDeps)))
	// The caller already checked startup integrity and registered the build's
	// reference rows over a writer of its own; see Run.
	if err := writer.Startup(ctx); err != nil {
		return err
	}
	loops := make([]Loop, 0, len(open)+1)
	cacheGC := maintenance.New(db, cfg, now, nil).WithAdmissionGate(writer).WithTranscriptRecorder(writer).
		WithNormalizers(normalizers)
	loops = append(loops, dispatch.NewMaintenance(db, writer, cacheGC, now).Serve)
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
func together(ctx context.Context, loops []Loop) error {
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
