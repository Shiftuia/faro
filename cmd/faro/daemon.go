package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/Shiftuia/faro/adapters/discord"
	"github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/adapters/sshnode"
	"github.com/Shiftuia/faro/adapters/webhook"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/daemon"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
)

// checkStartupIntegrity runs the same read-only check Engine.Startup opens
// with (INV-23), and that the MCP registry holds every server an open task
// names, so a refusal comes before registerVocabulary (called next, by the
// caller) writes anything: an incompatible task or a mismatched fingerprint
// must leave the database and the socket exactly as they were.
func checkStartupIntegrity(ctx context.Context, db *sql.DB, cfg contract.Config, registry mcp.Registry) error {
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		if err := store.CheckStartup(ctx, tx, cfg); err != nil {
			return err
		}
		return store.CheckMCPServers(ctx, tx, registry.Names())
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
	ctx context.Context, db *sql.DB, cfg contract.Config, skills engine.Roles, bodies []engine.WorkTypeBody,
) error {
	return engine.New(db, cfg, skills, time.Now, nil).ApplyConfig(ctx, build().Commit, bodies)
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
func notifyServing(db *sql.DB, cfg contract.Config, sinks dispatch.Sinks, now func() time.Time) daemon.Serving {
	return func(ctx context.Context, writer *engine.Engine) (daemon.Loop, error) {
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

// nodeServing is the serving that probes the configured nodes over ssh once a minute: the one place the ssh
// adapter is named, behind the writer's node.Prober port.
func nodeServing() daemon.Serving {
	return func(_ context.Context, writer *engine.Engine) (daemon.Loop, error) {
		writer.SetNodeProber(sshnode.New())
		return writer.RunNodeProbes, nil
	}
}

// usageServing is the serving that asks each account's CLI for its usage once an interval, through the writer's
// quota.Prober ports: the one place the usage adapters are named.
func usageServing() daemon.Serving {
	return func(_ context.Context, writer *engine.Engine) (daemon.Loop, error) {
		writer.SetUsageProbers(buildUsageProbers())
		return writer.RunUsageProbes, nil
	}
}

// runDaemon is daemon.Run, except that the unbuilt service-manager stub runs the API alone: no unit can
// run, so nothing may be scheduled, given capacity or dispatched.
func runDaemon(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	skills engine.Roles,
	transport http.RoundTripper,
	deps worker.Dependencies,
	open ...daemon.Serving,
) error {
	if _, stub := deps.Systemd.(unbuilt); stub {
		return daemon.RunAPI(ctx, db, cfg, skills, deps.Now, deps.Normalizers, open)
	}
	remote := func(writer *engine.Engine) daemon.Capacity {
		return hostres.New(hostres.StateFor(writer), cfg, transport)
	}
	return daemon.Run(ctx, db, cfg, skills, remote, deps, open...)
}
