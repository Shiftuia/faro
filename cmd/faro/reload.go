package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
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
	// last is the outcome of the newest read of the file, replaced whole by each; the health read serves it.
	last atomic.Pointer[contract.HealthConfigLastRead]
}

// newReloader records the read of data, the bytes of path the daemon started on, as outcome started.
func newReloader(path string, started contract.Config, data []byte) *reloader {
	r := &reloader{path: path, started: started}
	r.record(data, contract.HealthConfigLastReadOutcomeStarted, nil, nil)
	return r
}

// record replaces the last read; data nil is a file that could not be read.
func (r *reloader) record(data []byte, outcome contract.HealthConfigLastReadOutcome, restart []string, failure error) {
	read := contract.HealthConfigLastRead{
		At:            contract.Timestamp(time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")),
		Outcome:       outcome,
		RestartFields: append([]string{}, restart...),
	}
	if data != nil {
		sum := sha256.Sum256(data)
		digest := contract.SHA256(hex.EncodeToString(sum[:]))
		read.SHA256 = &digest
	}
	if failure != nil {
		msg := failure.Error()
		read.Error = &msg
	}
	r.last.Store(&read)
}

// health is the config block of the health read: the digest of the configuration in force, which a
// rejected file leaves as it was, and the last read of the file.
func (r *reloader) health(initial contract.Config) func() (contract.HealthConfig, error) {
	current := r.config(initial)
	return func() (contract.HealthConfig, error) {
		live, err := engine.ConfigSHA256(current())
		if err != nil {
			return contract.HealthConfig{}, err
		}
		return contract.HealthConfig{LiveSHA256: live, LastRead: *r.last.Load()}, nil
	}
}

// catalog is the model catalog in force: the engine's once it exists, the one started with until then.
func (r *reloader) catalog(initial pricing.Catalog) func() pricing.Catalog {
	return func() pricing.Catalog {
		if w := r.writer.Load(); w != nil {
			return w.Catalog()
		}
		return initial
	}
}

// mcp is the MCP registry in force, like catalog.
func (r *reloader) mcp(initial mcp.Registry) func() mcp.Registry {
	return func() mcp.Registry {
		if w := r.writer.Load(); w != nil {
			return w.MCPRegistry()
		}
		return initial
	}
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
// socket answers is never the default action that ends the process. It hands the engine the catalog and MCP
// registry the process started with, so the one holder of each in force exists before anything is scheduled or read.
func (r *reloader) serving(initial pricing.Catalog, registry mcp.Registry) daemon.Serving {
	return func(_ context.Context, writer *engine.Engine) (daemon.Loop, error) {
		writer.SetCatalog(initial)
		writer.SetMCPRegistry(registry)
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

// reload applies the file as it is now, or logs why not and keeps the old configuration; either way the
// outcome is the last read the health read serves.
func (r *reloader) reload(ctx context.Context, writer *engine.Engine) {
	data, err := os.ReadFile(r.path)
	if err != nil {
		err = fmt.Errorf("faro: read %s: %w", r.path, err)
		r.record(nil, contract.HealthConfigLastReadOutcomeFailed, nil, err)
		slog.ErrorContext(ctx, "config_reload_failed", "error", err.Error())
		return
	}
	restart, err := r.apply(ctx, writer, data)
	if err != nil {
		r.record(data, contract.HealthConfigLastReadOutcomeFailed, nil, err)
		slog.ErrorContext(ctx, "config_reload_failed", "error", err.Error())
		return
	}
	if len(restart) > 0 {
		r.record(data, contract.HealthConfigLastReadOutcomeNeedsRestart, restart, nil)
		return
	}
	r.record(data, contract.HealthConfigLastReadOutcomeReloaded, nil, nil)
}

// apply validates and applies data, returning the restart-only fields it left as they run.
func (r *reloader) apply(ctx context.Context, writer *engine.Engine, data []byte) ([]string, error) {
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
		return nil, err
	}
	bodies := make([]engine.WorkTypeBody, 0, len(ok.types))
	for _, t := range ok.types {
		bodies = append(bodies, engine.WorkTypeBody{Ref: t.Ref, JSON: t.JSON, Schemas: t.Schemas})
	}
	sum, err := writer.Reload(ctx, ok.cfg, ok.catalog, ok.registry, build().Commit, bodies)
	if err != nil {
		return nil, err
	}
	if len(restart) > 0 {
		slog.WarnContext(ctx, "config_reload_needs_restart", "fields", strings.Join(restart, ","))
	}
	slog.InfoContext(ctx, "config_reloaded", "config_sha256", string(sum))
	return restart, nil
}
