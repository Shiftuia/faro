package engine

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/store"
)

// usageTick is the maintenance tick of the usage probes; the span between two probes of an account is
// quota.usage_probe_every_min, so a tick only decides which accounts are due.
const usageTick = time.Minute

// SetUsageProbers names the port each CLI's usage is asked through; a CLI with none keeps its turn observations
// alone. The composition root names the adapters, so the engine never names a CLI.
func (e *Engine) SetUsageProbers(probers map[contract.CLI]quota.Prober) {
	e.usageMu.Lock()
	defer e.usageMu.Unlock()
	e.usageProbers = maps.Clone(probers)
}

// ProbeUsage is one tick: every eligible account whose CLI has a prober and that was not tried within
// quota.usage_probe_every_min is asked for its usage, in config order. An attempt counts whether it answered or
// failed. A failed probe is logged and records nothing: the window's age shows the gap. An answer is one
// quota.probed event and its windows, stored as the observations of source probe.
func (e *Engine) ProbeUsage(ctx context.Context) error {
	e.usageMu.Lock()
	probers := e.usageProbers
	e.usageMu.Unlock()
	every := time.Duration(e.Config().Quota.UsageProbeEveryMin) * time.Minute
	if len(probers) == 0 || every <= 0 {
		return nil
	}
	var due []contract.Account
	now := e.now()
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		eligible, err := e.writer(tx).probeable(ctx)
		if err != nil {
			return err
		}
		e.usageMu.Lock()
		defer e.usageMu.Unlock()
		for _, id := range e.usageSchedule.Due(eligible, func(c contract.CLI) bool { return probers[c] != nil }, now, every) {
			i := slices.IndexFunc(eligible, func(a contract.Account) bool { return a.ID == id })
			due = append(due, eligible[i])
			e.usageSchedule = e.usageSchedule.Tried(id, now)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, a := range due {
		windows, err := probers[a.CLI].Usage(ctx, a)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.WarnContext(ctx, "quota_usage_probe_failed", "account_id", a.ID, "error", err.Error())
			continue
		}
		if err := e.commit(ctx, func(w *writer) error { return w.recordUsage(ctx, a.ID, windows) }); err != nil {
			return err
		}
	}
	return nil
}

// recordUsage appends the quota.probed input of an answer and stores each window as an observation at its time.
func (w *writer) recordUsage(ctx context.Context, account contract.Key, windows []contract.LimitWindow) error {
	ev := contract.EventRecord{ID: w.e.newID(), Ts: w.e.timestamp(), Kind: contract.EventKindQuotaProbed, Actor: systemActor}
	if _, err := w.appendInput(ctx, &ev, contract.EventPayloadQuotaProbed{AccountID: account, Windows: windows}); err != nil {
		return err
	}
	observedAt, err := store.CanonicalTS(string(ev.Ts))
	if err != nil {
		return err
	}
	for _, win := range windows {
		if err := w.observeWindow(ctx, account, win, observedAt, quotaOrigin{source: contract.QuotaSourceProbe}); err != nil {
			return fmt.Errorf("engine: usage of %s: %w", account, err)
		}
	}
	return nil
}

// RunUsageProbes probes at start and then every usageTick until ctx ends. A failed tick is logged, never ends the
// daemon: the next one tries again.
func (e *Engine) RunUsageProbes(ctx context.Context) error {
	tick := time.NewTicker(usageTick)
	defer tick.Stop()
	for {
		if err := e.ProbeUsage(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "quota_usage_probe_tick_failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
