package store

import (
	"context"
	"database/sql"

	"github.com/Shiftuia/faro/store/internal/sqlcgen"
)

// DBTX matches *sql.DB, *sql.Tx, and *sql.Conn.
type DBTX = sqlcgen.DBTX

// Parameter types of the queries that take a struct. Optional filters are
// nullable: the zero value means "no filter".
type (
	AdvanceHostresCursorParams      = sqlcgen.AdvanceHostresCursorParams
	CloseRunCommandsParams          = sqlcgen.CloseRunCommandsParams
	CommandResultSeenParams         = sqlcgen.CommandResultSeenParams
	EventByIdempotencyKeyParams     = sqlcgen.EventByIdempotencyKeyParams
	EventsSinceParams               = sqlcgen.EventsSinceParams
	InitHostresCursorParams         = sqlcgen.InitHostresCursorParams
	ListTasksParams                 = sqlcgen.ListTasksParams
	MarkHostresRescanCompleteParams = sqlcgen.MarkHostresRescanCompleteParams
	ResetHostresHistoryParams       = sqlcgen.ResetHostresHistoryParams
	TaskByIdempotencyKeyParams      = sqlcgen.TaskByIdempotencyKeyParams
	UpdateStageRunLeaseParams       = sqlcgen.UpdateStageRunLeaseParams
)

// Queries exposes all sqlc-bound queries while enforcing CanonicalTS on every
// timestamp-bearing query boundary (D-116). The generated handle stays private
// so no caller can reach a query around that boundary; bind a transaction with
// New(tx).
type Queries struct {
	gen *sqlcgen.Queries
}

// New binds Queries to the supplied transaction or database handle.
func New(db DBTX) *Queries {
	return &Queries{gen: sqlcgen.New(db)}
}

// SwitchRows returns active switches and pause history strictly after since.
func (q *Queries) SwitchRows(ctx context.Context, since string) ([]sqlcgen.SwitchRowsRow, error) {
	ts, err := CanonicalTS(since)
	if err != nil {
		return nil, err
	}
	return q.gen.SwitchRows(ctx, ts)
}

// NextDeadline returns the earliest deadline strictly after now across all owners.
func (q *Queries) NextDeadline(ctx context.Context, now string) (sql.NullString, error) {
	ts, err := CanonicalTS(now)
	if err != nil {
		return sql.NullString{}, err
	}
	raw, err := q.gen.NextDeadline(ctx, ts)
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
	return q.gen.DispatchableCommands(ctx, sqlcgen.DispatchableCommandsParams{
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
	return q.gen.ClaimCommandAttempt(ctx, sqlcgen.ClaimCommandAttemptParams{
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
	return q.gen.HealthCounts(ctx, sqlcgen.HealthCountsParams{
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
	return q.gen.InsightCost(ctx, sqlcgen.InsightCostParams{FromTs: f, ToTs: t})
}

// InsightRunTimes returns run durations and hostres waits for runs ended within [from, to].
func (q *Queries) InsightRunTimes(ctx context.Context, from, to string) ([]sqlcgen.InsightRunTimesRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.gen.InsightRunTimes(ctx, sqlcgen.InsightRunTimesParams{FromTs: f, ToTs: t})
}

// InsightWaits returns claim/admit wait splits recorded within [from, to].
func (q *Queries) InsightWaits(ctx context.Context, from, to string) ([]sqlcgen.InsightWaitsRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.gen.InsightWaits(ctx, sqlcgen.InsightWaitsParams{FromTs: f, ToTs: t})
}

// InsightFailureRate returns run counts grouped by stage kind and failure class within [from, to].
func (q *Queries) InsightFailureRate(ctx context.Context, from, to string) ([]sqlcgen.InsightFailureRateRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.gen.InsightFailureRate(ctx, sqlcgen.InsightFailureRateParams{FromTs: f, ToTs: t})
}

// CloseRunCommands closes every open outbox row for a stage run using canonical done_at.
func (q *Queries) CloseRunCommands(ctx context.Context, arg CloseRunCommandsParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.gen.CloseRunCommands(ctx, arg)
}

// InitHostresCursor inserts the initial hostres cursor row using canonical updated_at.
func (q *Queries) InitHostresCursor(ctx context.Context, arg InitHostresCursorParams) error {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return err
	}
	arg.Now = ts
	return q.gen.InitHostresCursor(ctx, arg)
}

// AdvanceHostresCursor advances a fenced hostres cursor using canonical updated_at.
func (q *Queries) AdvanceHostresCursor(ctx context.Context, arg AdvanceHostresCursorParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.gen.AdvanceHostresCursor(ctx, arg)
}

// ResetHostresHistory performs a fenced hostres history reset using canonical updated_at.
func (q *Queries) ResetHostresHistory(ctx context.Context, arg ResetHostresHistoryParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.gen.ResetHostresHistory(ctx, arg)
}

// MarkHostresRescanComplete clears rescan_needed using canonical updated_at.
func (q *Queries) MarkHostresRescanComplete(ctx context.Context, arg MarkHostresRescanCompleteParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.gen.MarkHostresRescanComplete(ctx, arg)
}

// QueuedTasks returns claim candidates in base order.
func (q *Queries) QueuedTasks(ctx context.Context) ([]sqlcgen.QueuedTasksRow, error) {
	return q.gen.QueuedTasks(ctx)
}

// ActiveStageRuns returns every active stage run for scheduling.
func (q *Queries) ActiveStageRuns(ctx context.Context) ([]sqlcgen.ActiveStageRunsRow, error) {
	return q.gen.ActiveStageRuns(ctx)
}

// OpenGateDeadlines returns dated open gates in opening order.
func (q *Queries) OpenGateDeadlines(ctx context.Context) ([]sqlcgen.OpenGateDeadlinesRow, error) {
	return q.gen.OpenGateDeadlines(ctx)
}

// RequeueDispatchedCommands returns interrupted dispatched commands to pending.
func (q *Queries) RequeueDispatchedCommands(ctx context.Context) error {
	return q.gen.RequeueDispatchedCommands(ctx)
}

// OpenMaintenance returns open scheduled maintenance commands.
func (q *Queries) OpenMaintenance(ctx context.Context) ([]sqlcgen.OpenMaintenanceRow, error) {
	return q.gen.OpenMaintenance(ctx)
}

// UpdateStageRunLease persists a run's accepted lease projection.
func (q *Queries) UpdateStageRunLease(ctx context.Context, arg UpdateStageRunLeaseParams) (int64, error) {
	return q.gen.UpdateStageRunLease(ctx, arg)
}

// OpenLeases returns recorded leases that are still open.
func (q *Queries) OpenLeases(ctx context.Context) ([]sqlcgen.OpenLeasesRow, error) {
	return q.gen.OpenLeases(ctx)
}

// HostresCursor returns the cursor row of a host.
func (q *Queries) HostresCursor(ctx context.Context, hostID string) (sqlcgen.HostresCursorRow, error) {
	return q.gen.HostresCursor(ctx, hostID)
}

// TaskByIdempotencyKey finds the task of an original submission.
func (q *Queries) TaskByIdempotencyKey(ctx context.Context, arg TaskByIdempotencyKeyParams) (sqlcgen.TaskByIdempotencyKeyRow, error) {
	return q.gen.TaskByIdempotencyKey(ctx, arg)
}

// EventByIdempotencyKey finds an actor's earlier write and any rejection of it.
func (q *Queries) EventByIdempotencyKey(ctx context.Context, arg EventByIdempotencyKeyParams) (sqlcgen.EventByIdempotencyKeyRow, error) {
	return q.gen.EventByIdempotencyKey(ctx, arg)
}

// CommandResultSeen reports whether a command attempt already has a result.
func (q *Queries) CommandResultSeen(ctx context.Context, arg CommandResultSeenParams) (bool, error) {
	return q.gen.CommandResultSeen(ctx, arg)
}

// ListTasks returns a keyset page of tasks, newest first.
func (q *Queries) ListTasks(ctx context.Context, arg ListTasksParams) ([]sqlcgen.ListTasksRow, error) {
	return q.gen.ListTasks(ctx, arg)
}

// GetTask returns one task with its work type.
func (q *Queries) GetTask(ctx context.Context, id string) (sqlcgen.GetTaskRow, error) {
	return q.gen.GetTask(ctx, id)
}

// TaskStageRuns returns a task's stage runs.
func (q *Queries) TaskStageRuns(ctx context.Context, taskID string) ([]sqlcgen.StageRun, error) {
	return q.gen.TaskStageRuns(ctx, taskID)
}

// TaskInvocations returns a task's invocations.
func (q *Queries) TaskInvocations(ctx context.Context, taskID string) ([]sqlcgen.Invocation, error) {
	return q.gen.TaskInvocations(ctx, taskID)
}

// GetStageRun returns one stage run.
func (q *Queries) GetStageRun(ctx context.Context, id string) (sqlcgen.StageRun, error) {
	return q.gen.GetStageRun(ctx, id)
}

// StageRunInvocations returns a stage run's invocations.
func (q *Queries) StageRunInvocations(ctx context.Context, stageRunID string) ([]sqlcgen.Invocation, error) {
	return q.gen.StageRunInvocations(ctx, stageRunID)
}

// TaskGates returns a task's gates in opening order.
func (q *Queries) TaskGates(ctx context.Context, taskID string) ([]sqlcgen.Gate, error) {
	return q.gen.TaskGates(ctx, taskID)
}

// TaskTimelineEvents returns a task's timeline events.
func (q *Queries) TaskTimelineEvents(ctx context.Context, taskID sql.NullString) ([]sqlcgen.TaskTimelineEventsRow, error) {
	return q.gen.TaskTimelineEvents(ctx, taskID)
}

// TaskTotals returns the raw usage rows of a task.
func (q *Queries) TaskTotals(ctx context.Context, taskID string) ([]sqlcgen.TaskTotalsRow, error) {
	return q.gen.TaskTotals(ctx, taskID)
}

// QueueRuns returns every active run for the queue view.
func (q *Queries) QueueRuns(ctx context.Context) ([]sqlcgen.QueueRunsRow, error) {
	return q.gen.QueueRuns(ctx)
}

// EventsSince returns a keyset page of events after a sequence.
func (q *Queries) EventsSince(ctx context.Context, arg EventsSinceParams) ([]sqlcgen.Event, error) {
	return q.gen.EventsSince(ctx, arg)
}

// OpenAlerts returns uncleared alerts.
func (q *Queries) OpenAlerts(ctx context.Context) ([]sqlcgen.OpenAlertsRow, error) {
	return q.gen.OpenAlerts(ctx)
}

// LastMaintenance returns the latest successful run of each maintenance kind.
func (q *Queries) LastMaintenance(ctx context.Context) ([]sqlcgen.LastMaintenanceRow, error) {
	return q.gen.LastMaintenance(ctx)
}
