package engine

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/notify"
	"github.com/Shiftuia/faro/store"
)

const (
	// landedOutcome is the outcome code a merging work type ends with; the digest counts it as landed.
	landedOutcome = "landed"
	// noAccountSubject is the subject of the one no_runnable_account alert: the whole queue.
	noAccountSubject = "queue"
	// digestWindow is how far back the digest counts ends and costs from its slot.
	digestWindow = 24 * time.Hour
	// digestMaxRunes is the digest.composed text bound.
	digestMaxRunes = 2000
)

// WatchChatSignals writes what only the chat sink takes: the day's digest once
// its slot has passed, and the start and clear of no_runnable_account. It is a
// no-op with no chat sink configured. Each runs in its own transaction, so a
// failure of one never holds back the other. The alert's evaluation reads the
// scheduler's snapshot, whose failure the scheduler itself already reports as
// fatal, so here it is logged and the pass goes on to send what is due.
func (e *Engine) WatchChatSignals(ctx context.Context) error {
	if e.Config().Notify.ChatSettings() == nil {
		return nil
	}
	digest := e.commit(ctx, func(w *writer) error { return w.composeDigest(ctx) })
	if err := e.commit(ctx, func(w *writer) error { return w.watchNoRunnableAccount(ctx) }); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "no_runnable_account_check_failed", "error", err.Error())
	}
	return digest
}

// composeDigest appends the day's digest.composed, with its chat notification,
// once the configured slot has passed on a local day that has none; a slot
// missed while Faro was down therefore goes out at the next start the same day,
// and a day gone by is never sent late.
func (w *writer) composeDigest(ctx context.Context) error {
	cfg := *w.cfg.Notify.ChatSettings()
	if cfg.DigestAt == "" || cfg.Timezone == "" {
		// A loaded config always carries both (the schema defaults them): only a hand-built one lacks them.
		return nil
	}
	loc, err := time.LoadLocation(cfg.Timezone)
	hour, minute, ok := contract.ParseDigestAt(cfg.DigestAt)
	if err != nil || !ok {
		return fmt.Errorf("engine: the chat digest slot %q %q is unusable", cfg.DigestAt, cfg.Timezone)
	}
	local := w.e.now().In(loc)
	slot := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	day := slot.Format(time.DateOnly)
	if local.Before(slot) {
		return nil
	}
	last, err := w.q.LastDigestDay(ctx)
	if err != nil {
		return fmt.Errorf("engine: last digest day: %w", err)
	}
	if last >= day {
		return nil
	}
	facts, err := w.digestFacts(ctx, slot.UTC(), cfg.StuckAfterH)
	if err != nil {
		return err
	}
	text := notify.RenderDigest(facts)
	if runes := []rune(text); len(runes) > digestMaxRunes {
		text = string(runes[:digestMaxRunes])
	}
	ev := contract.EventRecord{ID: w.e.newID(), Ts: w.e.timestamp(), Kind: contract.EventKindDigestComposed, Actor: systemActor}
	payload := contract.EventPayloadDigestComposed{Day: day, Text: text}
	ids, err := w.appendInput(ctx, &ev, payload)
	if err != nil {
		return err
	}
	return w.appendCommands(ctx, ev, nil, nil, ids, haltNotice{})
}

// digestFacts reads the digest's facts as of slot: the ends and costs of the 24
// hours before it, the tasks stuck longer than stuckAfterH hours at it and the
// accounts' quota.
func (w *writer) digestFacts(ctx context.Context, slot time.Time, stuckAfterH int) (notify.Digest, error) {
	until, after := slot.Format(canonicalUTCLayout), slot.Add(-digestWindow).Format(canonicalUTCLayout)
	d := notify.Digest{FellShort: map[string]int{}, Closed: map[string]int{}, Stuck: map[string][]contract.Seq{}, StuckAfterH: stuckAfterH}
	ends, err := w.q.DigestEnds(ctx, after, until)
	if err != nil {
		return d, fmt.Errorf("engine: digest ends: %w", err)
	}
	for _, end := range ends {
		code := end.OutcomeCode.String
		switch {
		case end.State == string(contract.TaskStateCancelled):
			d.Cancelled++
		case code == landedOutcome:
			d.Landed++
		case code == string(graph.FailedOutcome) || strings.HasSuffix(code, "_failed") || strings.HasSuffix(code, "_exhausted"):
			stage := "?"
			if end.CurrentStage.Valid {
				stage = end.CurrentStage.String
			}
			d.FellShort[stage]++
		default:
			// delivered, checked, succeeded, declined and any other code a work type declares.
			d.Closed[cmp.Or(code, "?")]++
		}
	}
	if d.CostUSD, d.Spent, err = w.digestCost(ctx, after, until); err != nil {
		return d, err
	}
	if err := w.digestStuck(ctx, &d, slot); err != nil {
		return d, err
	}
	d.Accounts, err = w.digestAccounts(ctx, slot)
	return d, err
}

// digestCost is the window's cost rounded to whole dollars for the text, and
// whether the exact sum is above zero, which the rounding must not hide.
func (w *writer) digestCost(ctx context.Context, after, until string) (string, bool, error) {
	costs, err := w.q.DigestInvocationCosts(ctx, after, until)
	if err != nil {
		return "", false, fmt.Errorf("engine: digest costs: %w", err)
	}
	sum := decimal{mantissa: new(big.Int)}
	for _, c := range costs {
		value, err := parseDecimal(c.String)
		if err != nil {
			return "", false, err
		}
		sum = sum.plus(value)
	}
	return sum.wholeDollars(), sum.mantissa.Sign() > 0, nil
}

// digestStuck groups the tasks whose current stage, open gate or queued state
// began more than the threshold before slot. A stage counts from the task's
// latest entry into it, so a retry keeps the earlier start, and a task that
// cycled back or came back from the queue or a gate does not (its latest claim
// bounds the start); a blocked task counts by its open gate's age; backlog
// tasks are never listed.
func (w *writer) digestStuck(ctx context.Context, d *notify.Digest, slot time.Time) error {
	tasks, err := w.q.DigestOpenTasks(ctx)
	if err != nil {
		return fmt.Errorf("engine: digest open tasks: %w", err)
	}
	runs, err := w.q.DigestStageRuns(ctx)
	if err != nil {
		return fmt.Errorf("engine: digest stage runs: %w", err)
	}
	gates, err := w.q.DigestOpenGates(ctx)
	if err != nil {
		return fmt.Errorf("engine: digest open gates: %w", err)
	}
	claims, err := w.q.DigestClaims(ctx)
	if err != nil {
		return fmt.Errorf("engine: digest claims: %w", err)
	}
	claimedAt := map[string]string{}
	for _, c := range claims {
		claimedAt[c.TaskID] = c.ClaimedAt
	}
	runsOf := map[string][]string{}
	stagesOf := map[string][]string{}
	for _, r := range runs {
		runsOf[r.TaskID] = append(runsOf[r.TaskID], r.CreatedAt)
		stagesOf[r.TaskID] = append(stagesOf[r.TaskID], r.Stage)
	}
	gateOpened := map[string]string{}
	for _, g := range gates {
		gateOpened[g.TaskID] = g.OpenedAt
	}
	limit := time.Duration(d.StuckAfterH) * time.Hour
	for _, t := range tasks {
		group, since := "queued", t.EnqueuedAt
		switch {
		case t.State == string(contract.TaskStateQueued):
		case t.State == string(contract.TaskStateBlocked) && gateOpened[t.ID] != "":
			group, since = "gate", gateOpened[t.ID]
		default:
			group = t.CurrentStage.String
			if !t.CurrentStage.Valid {
				group = "?"
			}
			stages := stagesOf[t.ID]
			for i := len(stages) - 1; i >= 0 && stages[i] == group; i-- {
				since = runsOf[t.ID][i]
			}
			// A gate answer or a requeue put the task back in running: the time before it was not spent in the stage.
			if claimed := claimedAt[t.ID]; claimed > since {
				since = claimed
			}
		}
		at, err := time.Parse(time.RFC3339Nano, since)
		if err != nil {
			return fmt.Errorf("engine: digest task %d since %q: %w", t.Seq, since, err)
		}
		if slot.Sub(at) > limit {
			d.Stuck[group] = append(d.Stuck[group], contract.Seq(t.Seq))
		}
	}
	return nil
}

// digestAccounts lists each configured account with quota data, in config
// order: signed out, at a limit, or with its most used window that has not
// reset yet.
func (w *writer) digestAccounts(ctx context.Context, at time.Time) ([]notify.AccountUsage, error) {
	signedOut, err := w.signedOutAccounts(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := w.q.QuotaWindows(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: digest quota windows: %w", err)
	}
	lastSuccess, err := w.lastSuccesses(ctx)
	if err != nil {
		return nil, err
	}
	var out []notify.AccountUsage
	for _, a := range w.cfg.Routing.Accounts {
		usage := notify.AccountUsage{ID: string(a.ID), State: "ok", Pct: -1}
		_, signed := signedOut[a.ID]
		seen := false
		for _, row := range rows {
			if row.AccountID != string(a.ID) {
				continue
			}
			seen = true
			win, err := quotaWindow(row.WindowName, row.Status, row.UsedPct, row.ResetsAt, row.ObservedAt, row.StageRunID, lastSuccess[row.AccountID], at)
			if err != nil {
				return nil, err
			}
			switch {
			case blocks(win):
				usage.State = "limit"
			case resetPassed(win.ResetsAt, at) || !row.UsedPct.Valid:
			case int(math.Round(row.UsedPct.Float64)) > usage.Pct:
				usage.Pct, usage.Window = int(math.Round(row.UsedPct.Float64)), row.WindowName
			}
		}
		if signed {
			usage.State = "signed_out"
		}
		if seen || signed {
			out = append(out, usage)
		}
	}
	return out, nil
}

// watchNoRunnableAccount raises no_runnable_account once every waiting execute
// run has been without an account able to take it for longer than the
// configured delay, and clears it when some run can run or none waits. Work
// waiting on a busy account, a slot or a retry that is no quota wait will
// resume by itself and never counts. The delay runs from the start of the
// condition, recorded when it is first seen and kept while it holds, so a
// restart inside the delay, a task arriving or a quota window re-observed
// during the outage neither restarts nor loses the clock.
func (w *writer) watchNoRunnableAccount(ctx context.Context) error {
	delay := time.Duration(w.cfg.Notify.ChatSettings().NoAccountAfterMin) * time.Minute
	if delay < time.Minute {
		// Never zero in a loaded config (the schema bounds it from 1); only a hand-built one leaves it unset.
		return nil
	}
	now := w.e.now().UTC()
	snap, err := w.snapshot(ctx, contract.Timestamp(now.Format(canonicalUTCLayout)))
	if err != nil {
		return err
	}
	_, waits, err := queue.Evaluate(snap)
	if err != nil {
		return fmt.Errorf("engine: no_runnable_account: %w", err)
	}
	first, stranded, err := w.strandedSince(ctx, snap, waits, now)
	if err != nil {
		return err
	}
	since, stranded, err := w.strandedStart(ctx, first, stranded, now)
	if err != nil {
		return err
	}
	if !stranded {
		return w.clearAlert(ctx, contract.AlertKindNoRunnableAccount, noAccountSubject)
	}
	if now.Sub(since) > delay {
		return w.raiseAlert(ctx, contract.AlertKindNoRunnableAccount, noAccountSubject)
	}
	return nil
}

// strandedStart is the recorded start of the stranded condition. The first
// sighting records first (the moment the facts give: a switch set or a sign-in
// alert before it), never later than now; while the condition holds the record
// stays, and when it stops holding the record goes.
func (w *writer) strandedStart(ctx context.Context, first time.Time, stranded bool, now time.Time) (time.Time, bool, error) {
	if !stranded {
		return time.Time{}, false, w.q.ClearStrandedSince(ctx)
	}
	if err := w.q.SetStrandedSince(ctx, earlierOf(first, now).Format(canonicalUTCLayout)); err != nil {
		return time.Time{}, false, fmt.Errorf("engine: set stranded since: %w", err)
	}
	recorded, err := w.q.StrandedSince(ctx)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("engine: stranded since: %w", err)
	}
	since, err := time.Parse(time.RFC3339Nano, recorded)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("engine: stranded since %q: %w", recorded, err)
	}
	return since, true, nil
}

// strandedSince reports at least one waiting execute run and every one of them
// without a runnable account, and when that began as the facts show it, for the
// condition's first sighting: the latest of the moments the runs' accounts
// became unusable. An account is unusable when it
// is off, signed out, or, for a run in the backoff of a limit, still inside a
// window its CLI reported rejected.
func (w *writer) strandedSince(ctx context.Context, snap queue.Snapshot, waits queue.WaitMap, now time.Time) (time.Time, bool, error) {
	signedOut, err := w.signedOutAccounts(ctx)
	if err != nil {
		return time.Time{}, false, err
	}
	// Read only when a run waits in a limit's backoff: a tick with nothing waiting reads neither table.
	var rows []store.QuotaWindow
	var lastSuccess map[string]string
	var since time.Time
	for id, run := range snap.Runs {
		if run.State != contract.ActiveStageRunStateWaiting || run.Kind != contract.StageKindExecute {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, string(run.CreatedAt))
		if err != nil {
			return time.Time{}, false, fmt.Errorf("engine: stage run %s created %q: %w", id, run.CreatedAt, err)
		}
		blocked := false
		for _, wait := range waits[id] {
			if wait.Kind == contract.WaitKindAccountOff {
				for _, account := range wait.Accounts {
					at, blocked = laterOf(at, offSince(snap, account)), true
				}
			}
			if wait.Kind == contract.WaitKindAccountSignedOut {
				for _, account := range wait.Accounts {
					raised, err := time.Parse(time.RFC3339Nano, string(signedOut[account]))
					if err != nil {
						return time.Time{}, false, fmt.Errorf("engine: account %s signed out at %q: %w", account, signedOut[account], err)
					}
					at, blocked = laterOf(at, raised), true
				}
			}
		}
		if !blocked && run.Route != nil && slices.ContainsFunc(waits[id], func(wait contract.Wait) bool { return wait.Kind == contract.WaitKindRetryBackoff }) {
			if lastSuccess == nil {
				if rows, err = w.q.QuotaWindows(ctx); err != nil {
					return time.Time{}, false, fmt.Errorf("engine: no_runnable_account quota windows: %w", err)
				}
				if lastSuccess, err = w.lastSuccesses(ctx); err != nil {
					return time.Time{}, false, err
				}
			}
			seen, exhausted, err := exhaustedSince(rows, lastSuccess, run.Route.AccountID, now)
			if err != nil {
				return time.Time{}, false, err
			}
			at, blocked = laterOf(at, seen), exhausted
		}
		if !blocked {
			return time.Time{}, false, nil
		}
		since = laterOf(since, at)
	}
	return since, !since.IsZero(), nil
}

// offSince is when the oldest active switch that has the account off was set:
// the account itself or its whole CLI.
func offSince(snap queue.Snapshot, account contract.Key) time.Time {
	var cli contract.Key
	for _, a := range snap.Config.Routing.Accounts {
		if a.ID == account {
			cli = contract.Key(a.CLI)
		}
	}
	var since time.Time
	for _, sw := range snap.Switches {
		subject := contract.Key(sw.Subject)
		hits := sw.Kind == contract.SwitchKindAccountOff && subject == account || sw.Kind == contract.SwitchKindCLIOff && subject == cli
		if !hits || sw.SupersededAt != nil || sw.Value == nil || *sw.Value != 1 {
			continue
		}
		if at, err := time.Parse(time.RFC3339Nano, string(sw.CreatedAt)); err == nil && (since.IsZero() || at.Before(since)) {
			since = at
		}
	}
	return since
}

// exhaustedSince reports the account inside a rejected window that has not
// reset and was not observed before the account's last success, and when the oldest such window was observed.
func exhaustedSince(rows []store.QuotaWindow, lastSuccess map[string]string, account contract.Key, now time.Time) (time.Time, bool, error) {
	var since time.Time
	for _, row := range rows {
		if row.AccountID != string(account) {
			continue
		}
		win, err := quotaWindow(row.WindowName, row.Status, row.UsedPct, row.ResetsAt, row.ObservedAt, row.StageRunID, lastSuccess[row.AccountID], now)
		if err != nil {
			return time.Time{}, false, err
		}
		if !blocks(win) {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, row.ObservedAt)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("engine: quota window %s observed %q: %w", row.WindowName, row.ObservedAt, err)
		}
		if since.IsZero() || at.Before(since) {
			since = at
		}
	}
	return since, !since.IsZero(), nil
}

func earlierOf(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// alertKindOf is the kind of the alert an alert.raised or alert.cleared input
// raises or clears, for the sinks that take only some alerts; "" for any other input.
func (w *writer) alertKindOf(ctx context.Context, in contract.EventRecord) (contract.AlertKind, error) {
	if in.Kind == contract.EventKindAlertRaised {
		kind, _ := in.Payload["kind"].(string)
		return contract.AlertKind(kind), nil
	}
	if in.Kind != contract.EventKindAlertCleared {
		return "", nil
	}
	id, _ := in.Payload["alert_id"].(string)
	row, err := w.q.AlertByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("engine: alert %s: %w", id, err)
	}
	return contract.AlertKind(row.Kind), nil
}
