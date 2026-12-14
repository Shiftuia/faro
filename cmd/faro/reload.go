package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/daemon"
	"github.com/Shiftuia/faro/engine"
)

// reloader re-reads faro.toml on SIGHUP (`systemctl reload faro`): the running configuration with the
// file's accounts, routing and roles passes the validation serve starts with, and only then replaces the
// engine's one configuration holder, for the next input; a stage run keeps the job it was given. Every
// other field is compared, reported and left as it is. No failure of a reload ends the daemon.
type reloader struct {
	path string
	// started is the configuration of the file as validated at start, before roots were resolved:
	// the baseline restart-only fields are compared with, since those never change.
	started contract.Config
	// writer is the engine whose holder every reader shares; set when the serving binds.
	writer atomic.Pointer[engine.Engine]
}

func newReloader(path string, started contract.Config) *reloader {
	return &reloader{path: path, started: started}
}

// config is the configuration in force: the engine's once it exists, the one started with until then.
func (r *reloader) config(initial contract.Config) func() contract.Config {
	return func() contract.Config {
		if w := r.writer.Load(); w != nil {
			return w.Config()
		}
		return initial
	}
}

// serving registers for SIGHUP before any listener is bound, so a signal sent as soon as the
// socket answers is never the default action that ends the process.
func (r *reloader) serving() daemon.Serving {
	return func(_ context.Context, writer *engine.Engine) (daemon.Loop, error) {
		r.writer.Store(writer)
		hup := make(chan os.Signal, 1)
		signal.Notify(hup, syscall.SIGHUP)
		return func(ctx context.Context) error {
			defer signal.Stop(hup)
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-hup:
					r.reload(ctx, writer)
				}
			}
		}, nil
	}
}

// reload applies the file as it is now, or logs why not and keeps the old configuration.
func (r *reloader) reload(ctx context.Context, writer *engine.Engine) {
	if err := r.apply(ctx, writer); err != nil {
		slog.ErrorContext(ctx, "config_reload_failed", "error", err.Error())
	}
}

func (r *reloader) apply(ctx context.Context, writer *engine.Engine) error {
	data, err := os.ReadFile(r.path)
	if err != nil {
		return fmt.Errorf("faro: read %s: %w", r.path, err)
	}
	running := writer.Config()
	// The file is checked as the daemon will run it: the running configuration with the file's live
	// parts, so a restart-only edit (the broker, the agent-skills path, a notify sink) can neither fail
	// the reload nor reach a component built from it; the edit is only reported.
	var restart []string
	ok, err := validateServeAs(ctx, r.path, data, func(next contract.Config) (contract.Config, error) {
		var merged contract.Config
		var err error
		merged, restart, err = config.Reload(r.started, running, next)
		return merged, err
	})
	if err != nil {
		return err
	}
	bodies := make([]engine.WorkTypeBody, 0, len(ok.types))
	for _, t := range ok.types {
		bodies = append(bodies, engine.WorkTypeBody{Ref: t.Ref, JSON: t.JSON, Schemas: t.Schemas})
	}
	sum, err := writer.Reload(ctx, ok.cfg, ok.skillsCommit, revision(), bodies)
	if err != nil {
		return err
	}
	if len(restart) > 0 {
		slog.WarnContext(ctx, "config_reload_needs_restart", "fields", strings.Join(restart, ","))
	}
	slog.InfoContext(ctx, "config_reloaded", "config_sha256", string(sum))
	return nil
}
