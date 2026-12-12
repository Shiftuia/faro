package step8_test

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	host "github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/maintenance"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

// runComposedDaemon runs the daemon's composition over the lab's database and host ports, built from the same
// exported parts serve composes: the writer over the configured broker (hostres through transport), the worker
// with the config's repo git and the independent checkout when the host brings none, the worker's startup after
// the writer's, then dispatch, maintenance and workspace release, until ctx ends or one part fails. Unlike the
// lab's boot, dispatch runs by itself. cmd/faro's serve tests pin the shipped binary's own wiring of these parts.
func runComposedDaemon(ctx context.Context, b *lab, transport http.RoundTripper, deps worker.Dependencies) error {
	cfg := b.cfg
	capacity := &brokerPort{broker.Local(cfg.Broker)}
	writer := engine.NewWithBroker(b.db, cfg, revision, deps.Now, nil, capacity)
	deps.CloneLocks = gitx.NewCloneLocks()
	gc := maintenance.New(b.db, cfg, deps.Now, deps.CloneLocks).WithAdmissionGate(writer)
	loops := []func(context.Context) error{writer.Run, dispatch.NewMaintenance(b.db, writer, gc, deps.Now).Serve}
	if cfg.Broker == contract.ConfigBrokerHostres {
		manager := host.New(host.StateFor(writer), cfg, transport)
		capacity.Broker, deps.Launcher = manager, manager
		loops = append(loops, manager.Run)
	} else {
		deps.Launcher = capacity.Broker.(broker.Launcher)
	}
	if err := writer.Startup(ctx); err != nil {
		return err
	}
	deps.State = writer
	deps.GitTimeout = time.Duration(cfg.Timeouts.GitS) * time.Second
	deps.GitFetchTimeout = time.Duration(cfg.Timeouts.GitFetchS) * time.Second
	deps.Repos, deps.Clones = shipped.Remotes(cfg), nil
	for _, repo := range cfg.Repos {
		deps.Clones = append(deps.Clones, repo.Path)
	}
	if deps.Checkout == nil {
		deps.Checkout = prepare.IndependentCheckout(deps.GitTimeout)
	}
	jobs := worker.New(deps)
	if err := jobs.Startup(ctx); err != nil {
		return err
	}
	runner := dispatch.NewRunner(jobs.Handle)
	loops = append(loops, func(ctx context.Context) error {
		return runner.Serve(ctx, b.db, writer.ClaimCommandAttempt, deps.Now)
	}, func(ctx context.Context) error {
		for {
			_ = jobs.ReleaseWorkspaces(ctx)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Minute):
			}
		}
	})
	return together(ctx, loops)
}

// together runs every loop until the first returns, then ends the others and returns what the first did.
func together(ctx context.Context, loops []func(context.Context) error) error {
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
