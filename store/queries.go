package store

import (
	"context"
	"database/sql"

	"github.com/Shiftuia/faro/store/internal/sqlcgen"
)

// DBTX matches *sql.DB, *sql.Tx, and *sql.Conn.
type DBTX = sqlcgen.DBTX

// Queries exposes all sqlc-bound queries while enforcing CanonicalTS on every
// timestamp-bearing query boundary (D-116).
type Queries struct {
	*sqlcgen.Queries
}

// New binds Queries to the supplied transaction or database handle.
func New(db DBTX) *Queries {
	return &Queries{Queries: sqlcgen.New(db)}
}

// SwitchRows returns active switches and pause history strictly after since.
func (q *Queries) SwitchRows(ctx context.Context, since string) ([]sqlcgen.SwitchRowsRow, error) {
	ts, err := CanonicalTS(since)
	if err != nil {
		return nil, err
	}
	return q.Queries.SwitchRows(ctx, ts)
}

// NextDeadline returns the earliest deadline strictly after now across all owners.
func (q *Queries) NextDeadline(ctx context.Context, now string) (sql.NullString, error) {
	ts, err := CanonicalTS(now)
	if err != nil {
		return sql.NullString{}, err
	}
	raw, err := q.Queries.NextDeadline(ctx, ts)
	if err != nil {
		return sql.NullString{}, err
	}
	return nullStringFromAny(raw)
}

// DispatchableCommands returns up to maxRows pending outbox commands due at or before now.
func (q *Queries) DispatchableCommands(ctx context.Context, now string, maxRows int64) ([]sqlcgen.DispatchableCommandsRow, error) {
	ts, err := CanonicalTS(now)
	if err != nil {
		return nil, err
	}
	return q.Queries.DispatchableCommands(ctx, sqlcgen.DispatchableCommandsParams{
		Now:     ts,
		MaxRows: maxRows,
	})
}

// ClaimCommandAttempt atomically claims a pending outbox attempt with canonical dispatched_at.
func (q *Queries) ClaimCommandAttempt(ctx context.Context, id string, seenAttempts int64, now string) (int64, error) {
	ts, err := CanonicalTS(now)
	if err != nil {
		return 0, err
	}
	return q.Queries.ClaimCommandAttempt(ctx, sqlcgen.ClaimCommandAttemptParams{
		Now:          ts,
		ID:           id,
		SeenAttempts: seenAttempts,
	})
}

// HealthCounts returns event, due-outbox, and 24h imported-hostres-warning counts.
func (q *Queries) HealthCounts(ctx context.Context, now, dayAgo string) (sqlcgen.HealthCountsRow, error) {
	nowTS, dayTS, err := canonicalRange(now, dayAgo)
	if err != nil {
		return sqlcgen.HealthCountsRow{}, err
	}
	return q.Queries.HealthCounts(ctx, sqlcgen.HealthCountsParams{
		Now:    nowTS,
		DayAgo: dayTS,
	})
}

// InsightCost returns raw per-invocation token and cost rows ended within [from, to].
func (q *Queries) InsightCost(ctx context.Context, from, to string) ([]sqlcgen.InsightCostRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.Queries.InsightCost(ctx, sqlcgen.InsightCostParams{FromTs: f, ToTs: t})
}

// InsightRunTimes returns run durations and hostres waits for runs ended within [from, to].
func (q *Queries) InsightRunTimes(ctx context.Context, from, to string) ([]sqlcgen.InsightRunTimesRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.Queries.InsightRunTimes(ctx, sqlcgen.InsightRunTimesParams{FromTs: f, ToTs: t})
}

// InsightWaits returns claim/admit wait splits recorded within [from, to].
func (q *Queries) InsightWaits(ctx context.Context, from, to string) ([]sqlcgen.InsightWaitsRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.Queries.InsightWaits(ctx, sqlcgen.InsightWaitsParams{FromTs: f, ToTs: t})
}

// InsightFailureRate returns run counts grouped by stage kind and failure class within [from, to].
func (q *Queries) InsightFailureRate(ctx context.Context, from, to string) ([]sqlcgen.InsightFailureRateRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.Queries.InsightFailureRate(ctx, sqlcgen.InsightFailureRateParams{FromTs: f, ToTs: t})
}

// CloseRunCommands closes every open outbox row for a stage run using canonical done_at.
func (q *Queries) CloseRunCommands(ctx context.Context, arg sqlcgen.CloseRunCommandsParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.Queries.CloseRunCommands(ctx, arg)
}

// InitHostresCursor inserts the initial hostres cursor row using canonical updated_at.
func (q *Queries) InitHostresCursor(ctx context.Context, arg sqlcgen.InitHostresCursorParams) error {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return err
	}
	arg.Now = ts
	return q.Queries.InitHostresCursor(ctx, arg)
}

// AdvanceHostresCursor advances a fenced hostres cursor using canonical updated_at.
func (q *Queries) AdvanceHostresCursor(ctx context.Context, arg sqlcgen.AdvanceHostresCursorParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.Queries.AdvanceHostresCursor(ctx, arg)
}

// ResetHostresHistory performs a fenced hostres history reset using canonical updated_at.
func (q *Queries) ResetHostresHistory(ctx context.Context, arg sqlcgen.ResetHostresHistoryParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.Queries.ResetHostresHistory(ctx, arg)
}

// MarkHostresRescanComplete clears rescan_needed using canonical updated_at.
func (q *Queries) MarkHostresRescanComplete(ctx context.Context, arg sqlcgen.MarkHostresRescanCompleteParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.Queries.MarkHostresRescanComplete(ctx, arg)
}
