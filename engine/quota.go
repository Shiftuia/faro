package engine

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

const (
	// defaultPool is the pool of a window whose observation names none.
	defaultPool = "default"
	// limitWindow is the window a limit failure names when its run reported no rejected window.
	limitWindow = "limit"
	// freshForS is how long after its observation a window's state counts as fresh.
	freshForS = 3600
)

// observeQuota folds an accepted end into the run's account: every window its CLI reported becomes an observation
// at the run's end, and a login that expired signs the account out. A usage probe (ProbeUsage) is the other way a
// window is learned.
func (w *writer) observeQuota(ctx context.Context, r runReport, ended contract.EventPayloadStageRunEnded) error {
	route := r.record.Route
	if route == nil {
		return nil
	}
	observedAt, err := store.CanonicalTS(string(r.ev.Ts))
	if err != nil {
		return err
	}
	endedAt, err := time.Parse(time.RFC3339Nano, observedAt)
	if err != nil {
		return fmt.Errorf("engine: quota end time %q: %w", observedAt, err)
	}
	for _, win := range reportedWindows(w.cfg, route, endedAt, ended) {
		if err := w.observeWindow(ctx, route.AccountID, win, observedAt, quotaOrigin{contract.QuotaSourceTurn, &r.record.ID}); err != nil {
			return err
		}
	}
	if ended.State == contract.TerminalStageRunStateFailed && ended.Failure != nil && ended.Failure.Class == contract.FailureClassAuth {
		return w.raiseAlert(ctx, contract.AlertKindAccountSignedOut, string(route.AccountID))
	}
	return nil
}

// reportedWindows is what an end tells about its account's windows: the ones its CLI reported, and for a limit
// failure that reported no rejected window the rejected window `limit` with the failure's reset, which is the
// account's default window when the CLI stated none (task.LimitResetsAt).
func reportedWindows(
	cfg contract.Config, route *contract.Route, endedAt time.Time, ended contract.EventPayloadStageRunEnded,
) []contract.LimitWindow {
	out := slices.Clone(ended.LimitWindows)
	if ended.State != contract.TerminalStageRunStateFailed || ended.Failure == nil || ended.Failure.Class != contract.FailureClassLimit {
		return out
	}
	rejected := slices.ContainsFunc(out, func(win contract.LimitWindow) bool {
		return win.Status != nil && *win.Status == contract.LimitWindowStatusRejected
	})
	if rejected {
		return out
	}
	status := contract.LimitWindowStatusRejected
	return append(out, contract.LimitWindow{
		Window: limitWindow, Status: &status, ResetsAt: task.LimitResetsAt(cfg, route, ended.Failure, endedAt),
	})
}

// quotaOrigin is where an observation came from: an ended run (source turn, with the run) or a usage probe (no run).
type quotaOrigin struct {
	source contract.QuotaSource
	run    *contract.UUID
}

func (w *writer) observeWindow(
	ctx context.Context, account contract.Key, win contract.LimitWindow, observedAt string, origin quotaOrigin,
) error {
	pool := defaultPool
	if win.Pool != nil {
		pool = *win.Pool
	}
	var used sql.NullFloat64
	if win.UsedPct != nil {
		v, err := strconv.ParseFloat(string(*win.UsedPct), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("engine: used_pct %q of window %s: unreadable", *win.UsedPct, win.Window)
		}
		used = sql.NullFloat64{Float64: v, Valid: true}
	}
	var resets sql.NullString
	if win.ResetsAt != nil {
		ts, err := store.CanonicalTS(string(*win.ResetsAt))
		if err != nil {
			return err
		}
		resets = sql.NullString{String: ts, Valid: true}
	}
	var status sql.NullString
	if win.Status != nil {
		status = sql.NullString{String: string(*win.Status), Valid: true}
	}
	source, run := string(origin.source), sql.NullString{}
	if origin.run != nil {
		run = sql.NullString{String: string(*origin.run), Valid: true}
	}
	if err := w.q.InsertQuotaObservation(ctx, store.InsertQuotaObservationParams{
		AccountID: string(account), Pool: pool, WindowName: win.Window, Status: status, UsedPct: used,
		ResetsAt: resets, ObservedAt: observedAt, Source: source, StageRunID: run,
	}); err != nil {
		return fmt.Errorf("engine: quota observation: %w", err)
	}
	if err := w.q.UpsertQuotaWindow(ctx, store.UpsertQuotaWindowParams{
		AccountID: string(account), Pool: pool, WindowName: win.Window, Status: status, UsedPct: used,
		ResetsAt: resets, ObservedAt: observedAt, Source: source, StageRunID: run,
	}); err != nil {
		return fmt.Errorf("engine: quota window: %w", err)
	}
	return nil
}

// signedOutAccounts maps each account whose account_signed_out alert is open to when it was raised.
func (w *writer) signedOutAccounts(ctx context.Context) (map[contract.Key]contract.Timestamp, error) {
	rows, err := w.q.OpenAlerts(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: open alerts: %w", err)
	}
	out := map[contract.Key]contract.Timestamp{}
	for _, a := range rows {
		if a.Kind == string(contract.AlertKindAccountSignedOut) {
			out[contract.Key(a.Subject)] = contract.Timestamp(a.RaisedAt)
		}
	}
	return out, nil
}

// lastSuccesses maps each configured account that has one to the end of its newest run that ended succeeded. One
// indexed lookup per account keeps the read flat however long the run history grows.
func (w *writer) lastSuccesses(ctx context.Context) (map[string]string, error) {
	out := make(map[string]string, len(w.cfg.Routing.Accounts))
	for _, a := range w.cfg.Routing.Accounts {
		ended, err := w.q.AccountLastSuccess(ctx, string(a.ID))
		if err != nil {
			return nil, fmt.Errorf("engine: quota last success of %s: %w", a.ID, err)
		}
		if ended != "" {
			out[string(a.ID)] = ended
		}
	}
	return out, nil
}

// Quota reads every configured account's pools and windows as of now.
func Quota(ctx context.Context, db *sql.DB, cfg contract.Config, now contract.Timestamp) (contract.Quota, error) {
	at, err := time.Parse(time.RFC3339Nano, string(now))
	if err != nil {
		return contract.Quota{}, fmt.Errorf("engine: quota time: %w", err)
	}
	out := contract.Quota{Schema: "faro.api.v1.quota", ComputedAt: now, Accounts: []contract.QuotaAccount{}}
	err = store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := readEngine(cfg).writer(tx)
		signedOut, err := w.signedOutAccounts(ctx)
		if err != nil {
			return err
		}
		rows, err := w.q.QuotaWindows(ctx)
		if err != nil {
			return fmt.Errorf("engine: quota windows: %w", err)
		}
		lastSuccess, err := w.lastSuccesses(ctx)
		if err != nil {
			return err
		}
		for _, a := range cfg.Routing.Accounts {
			acc := contract.QuotaAccount{AccountID: a.ID, CLI: a.CLI, State: contract.QuotaAccountStateOk, Pools: []contract.QuotaPool{}}
			if since, ok := signedOut[a.ID]; ok {
				acc.State, acc.SignedOutSince = contract.QuotaAccountStateSignedOut, &since
			}
			success := lastSuccess[string(a.ID)]
			if success != "" {
				ts := contract.Timestamp(success)
				acc.LastSuccessAt = &ts
			}
			for _, row := range rows {
				if row.AccountID != string(a.ID) {
					continue
				}
				win, err := quotaWindow(row, success, at)
				if err != nil {
					return err
				}
				if n := len(acc.Pools); n == 0 || string(acc.Pools[n-1].Pool) != row.Pool {
					acc.Pools = append(acc.Pools, contract.QuotaPool{Pool: contract.QuotaName(row.Pool), Windows: []contract.QuotaWindow{}})
				}
				pool := &acc.Pools[len(acc.Pools)-1]
				pool.Windows = append(pool.Windows, win)
				if blocks(win) && (pool.BlockedUntil == nil || later(*win.ResetsAt, *pool.BlockedUntil)) {
					pool.BlockedUntil = win.ResetsAt
				}
			}
			out.Accounts = append(out.Accounts, acc)
		}
		return nil
	})
	if err != nil {
		return contract.Quota{}, fmt.Errorf("engine: quota: %w", err)
	}
	return out, nil
}

func quotaWindow(row store.QuotaWindow, lastSuccess string, now time.Time) (contract.QuotaWindow, error) {
	seen, err := time.Parse(time.RFC3339Nano, row.ObservedAt)
	if err != nil {
		return contract.QuotaWindow{}, fmt.Errorf("engine: quota window %s: %w", row.WindowName, err)
	}
	win := contract.QuotaWindow{
		Window: contract.QuotaName(row.WindowName), Status: optional[contract.LimitWindowStatus](row.Status),
		ResetsAt: optional[contract.Timestamp](row.ResetsAt), ObservedAt: contract.Timestamp(row.ObservedAt),
		Source: contract.QuotaSource(row.Source), StageRunID: optional[contract.UUID](row.StageRunID),
		AgeS: int(max(now.Sub(seen)/time.Second, 0)),
	}
	if row.UsedPct.Valid {
		pct := contract.Decimal(strconv.FormatFloat(row.UsedPct.Float64, 'f', -1, 64))
		win.UsedPct = &pct
	}
	switch {
	case win.Status == nil || resetPassed(win.ResetsAt, now) || superseded(win, lastSuccess):
		win.Freshness = contract.QuotaWindowFreshnessUnknown
	case win.AgeS <= freshForS:
		win.Freshness = contract.QuotaWindowFreshnessFresh
	default:
		win.Freshness = contract.QuotaWindowFreshnessStale
	}
	return win, nil
}

// resetPassed reports a reset at or before now: the window has started over since it was observed.
func resetPassed(resets *contract.Timestamp, now time.Time) bool {
	if resets == nil {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, string(*resets))
	return err == nil && !at.After(now)
}

// superseded reports a rejection observed before the account's last successful turn: the account has worked since,
// so the rejection no longer holds. Timestamps are canonical and sort as text; an equal time keeps the rejection, as
// a successful run may itself report one.
func superseded(win contract.QuotaWindow, lastSuccess string) bool {
	return win.Status != nil && *win.Status == contract.LimitWindowStatusRejected && string(win.ObservedAt) < lastSuccess
}

// blocks reports a rejected window with a stated reset that still holds: freshness is unknown once the reset has
// passed or a later success superseded the rejection, so this is the one owner of that reading.
func blocks(win contract.QuotaWindow) bool {
	return win.Status != nil && *win.Status == contract.LimitWindowStatusRejected && win.ResetsAt != nil &&
		win.Freshness != contract.QuotaWindowFreshnessUnknown
}

// later compares two canonical timestamps, which sort as text.
func later(a, b contract.Timestamp) bool { return a > b }

// SignIn clears an account's account_signed_out alert on the owner's word, so the router uses the account again. A
// refusal records nothing: no alert.cleared event stands for an alert that stays open.
func (e *Engine) SignIn(
	ctx context.Context, actor contract.Actor, account contract.Key, req contract.SignedInRequest,
) (contract.Accepted, error) {
	ev := contract.EventRecord{Kind: contract.EventKindAlertCleared, Actor: actor, IdempotencyKey: &req.IdempotencyKey}
	// The writer's transaction holds the pool's only connection, so the alerts this account ever had are read first.
	ids, err := store.New(e.db).AlertIDsBySubject(ctx, string(contract.AlertKindAccountSignedOut), string(account))
	if err != nil {
		return contract.Accepted{}, fmt.Errorf("engine: alerts of account %s: %w", account, err)
	}
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		p, err := decodeStored[contract.EventPayloadAlertCleared]("faro/event.v1#/$defs/payload/alert_cleared", []byte(prior.PayloadJson))
		return slices.Contains(ids, string(p.AlertID)), err
	}
	return e.keyed(ctx, ev, contract.ErrorCodeNotFound, same, func(w *writer, ev contract.EventRecord) (func() (outcome, error), error) {
		if !slices.ContainsFunc(w.cfg.Routing.Accounts, func(a contract.Account) bool { return a.ID == account }) {
			return nil, refuse(contract.ErrorCodeNotFound, "no such account")
		}
		state, open, err := w.alerts(ctx, contract.AlertKindAccountSignedOut, string(account))
		if err != nil {
			return nil, err
		}
		if open == "" {
			return nil, refuse(contract.ErrorCodeInvalidTransition, "the account is not signed out")
		}
		payload := contract.EventPayloadAlertCleared{AlertID: open}
		return func() (outcome, error) {
			return w.applyOps(ctx, ev, payload, state, nil, func() error {
				n, err := w.q.ClearAlert(ctx, store.ClearAlertParams{ID: string(open), ClearedEventID: nullable(&ev.ID)})
				return oneRow(n, err, "alert "+string(open))
			})
		}, nil
	})
}
