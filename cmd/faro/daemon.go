package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Shiftuia/faro/adapters/discord"
	"github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/adapters/webhook"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/maintenance"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

// checkStartupIntegrity runs the same read-only check Engine.Startup opens
// with (INV-23), so a refusal comes before registerVocabulary (called next,
// by the caller) writes anything: an incompatible task or a mismatched
// fingerprint must leave the database and the socket exactly as they were.
func checkStartupIntegrity(ctx context.Context, db *sql.DB, cfg contract.Config) error {
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		return store.CheckStartup(ctx, tx, cfg)
	})
	if err != nil {
		return fmt.Errorf("engine: startup: %w", err)
	}
	return nil
}

// registerVocabulary runs ApplyConfig over a writer of its own, before
// runDaemon builds the real one: the build's reference rows then register in
// the config.applied transaction before Engine.Startup's own recovery ever
// runs, without runDaemon or Engine.Startup needing to know about work-type
// bodies.
func registerVocabulary(
	ctx context.Context, db *sql.DB, cfg contract.Config, skillsCommit contract.GitSHA, bodies []engine.WorkTypeBody,
) error {
	return engine.New(db, cfg, skillsCommit, time.Now, nil).ApplyConfig(ctx, revision(), bodies)
}

// buildNotifier composes the configured chat Notifier adapter, refusing an
// unreadable or invalid webhook file before anything starts (INV-3); nil with
// no error when notify.target is null.
func buildNotifier(cfg contract.Config) (dispatch.Notifier, error) {
	if cfg.Notify.Discord == nil {
		return nil, nil
	}
	n, err := discord.New(string(cfg.Notify.Discord.WebhookURLFile), time.Duration(cfg.Timeouts.HTTPS)*time.Second)
	if err != nil {
		return nil, &codedError{codeSchemaInvalid, fmt.Errorf("notify.discord.webhook_url_file: %w", err)}
	}
	return n, nil
}

// buildAgentNotifier composes the optional agent sink's signed-webhook
// Notifier, refusing an unsafe secret file or bad URL before anything starts
// (INV-3); nil with no error when no agent sink is configured.
func buildAgentNotifier(cfg contract.Config) (dispatch.Notifier, error) {
	if cfg.Notify.Agent == nil {
		return nil, nil
	}
	n, err := webhook.New(cfg.Notify.Agent.URL, string(cfg.Notify.Agent.SecretFile), time.Duration(cfg.Timeouts.HTTPS)*time.Second, time.Now)
	if err != nil {
		return nil, &codedError{codeSchemaInvalid, fmt.Errorf("notify.agent.secret_file: %w", err)}
	}
	return n, nil
}

// notifyServing is the serving that dispatches notifications over the
// daemon's own writer once it exists, built from the caller's single
// buildNotifier and buildAgentNotifier calls. With neither sink configured,
// it still runs one pass before anything else is dispatched, so a pending or
// retried row naming a sink this daemon no longer builds ends
// failed(rejected) instead of waiting on a sink that will never come back;
// no continuous loop runs beyond that pass.
func notifyServing(db *sql.DB, cfg contract.Config, sinks dispatch.Sinks, now func() time.Time) serving {
	return func(ctx context.Context, writer *engine.Engine) (loop, error) {
		notifications := dispatch.NewNotifications(db, writer, sinks, cfg, now)
		if sinks.Chat == nil && sinks.Agent == nil {
			if err := notifications.Once(ctx); err != nil {
				return nil, err
			}
			return func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, nil
		}
		return notifications.Serve, nil
	}
}

// port stands for the broker an adapter provides: the writer and the adapter each
// need the other, so the writer is built over this and the adapter put in it.
type port struct{ broker.Broker }

// loop runs one part of the daemon until its context ends.
type loop func(context.Context) error

// serving is what the process adds once recovery has committed and before
// anything is dispatched: each one builds on the writer to add one thing the
// daemon runs alongside it, such as the listeners or the notifications
// dispatch loop, and returns the loop that runs it. An error stops the start.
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
	// The worker and GC share one clone-lock registry: a prune never runs while the worker is
	// still fetching, checking out or removing a pin of the same clone.
	deps.CloneLocks = gitx.NewCloneLocks()
	cacheGC := maintenance.New(db, cfg, deps.Now, deps.CloneLocks).WithAdmissionGate(writer)
	loops := []loop{writer.Run, dispatch.NewMaintenance(db, writer, cacheGC, deps.Now).Serve}
	switch cfg.Broker {
	case contract.ConfigBrokerHostres:
		manager := hostres.New(hostres.StateFor(writer), cfg, transport)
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
	writer.SetIntakeGuard(repoContractGuard(cfg.Repos, jobs))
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
func releaseLoop(jobs *worker.Worker) loop {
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

// repoContractGuard is intake's read of each task repo's contract at its main branch: an unusable one, a check
// timeout among its faults, refuses the task naming the repo before any agent work (task 7548).
func repoContractGuard(repos []contract.ConfigReposElem, jobs *worker.Worker) engine.IntakeGuard {
	return func(ctx context.Context, ids []contract.Key) string {
		for _, id := range ids {
			for _, repo := range repos {
				if repo.ID != id {
					continue
				}
				if why := jobs.RepoContractRefusal(ctx, repo); why != "" {
					return why
				}
			}
		}
		return ""
	}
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
	// No run is dispatched here, but intake still reads each task repo's contract, through a worker used for its git alone.
	guardDeps := worker.Dependencies{Now: now}
	withRepoGit(cfg, &guardDeps)
	writer.SetIntakeGuard(repoContractGuard(cfg.Repos, worker.New(guardDeps)))
	// The caller already checked startup integrity and registered the build's
	// reference rows over a writer of its own; see runDaemon.
	if err := writer.Startup(ctx); err != nil {
		return err
	}
	loops := make([]loop, 0, len(open)+1)
	cacheGC := maintenance.New(db, cfg, now, nil).WithAdmissionGate(writer)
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
