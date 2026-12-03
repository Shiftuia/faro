package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Shiftuia/faro/store/internal/sqlcgen"
)

// DBTX matches *sql.DB, *sql.Tx, and *sql.Conn.
type DBTX = sqlcgen.DBTX

// Parameter types of the queries that take a struct. Optional filters are
// nullable: the zero value means "no filter".
type (
	AccountInvocationUsageParams   = sqlcgen.AccountInvocationUsageParams
	AdvanceBrokerCursorParams      = sqlcgen.AdvanceBrokerCursorParams
	CloseRunCommandsParams         = sqlcgen.CloseRunCommandsParams
	CommandResultParams            = sqlcgen.CommandResultParams
	EventByIdempotencyKeyParams    = sqlcgen.EventByIdempotencyKeyParams
	EventsSinceParams              = sqlcgen.EventsSinceParams
	InitBrokerCursorParams         = sqlcgen.InitBrokerCursorParams
	ListTasksParams                = sqlcgen.ListTasksParams
	TaskByIdempotencyKeyParams     = sqlcgen.TaskByIdempotencyKeyParams
	UpdateStageRunCapacityParams   = sqlcgen.UpdateStageRunCapacityParams
)

// Queries exposes all sqlc-bound queries while enforcing CanonicalTS on every
// timestamp-bearing query boundary. The generated handle stays private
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

// HealthCounts returns event, due-outbox, and 24h imported-broker-warning counts.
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

// InsightRunTimes returns run durations and broker waits for runs ended within [from, to].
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

// InitBrokerCursor inserts the initial broker cursor row using canonical updated_at.
func (q *Queries) InitBrokerCursor(ctx context.Context, arg InitBrokerCursorParams) error {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return err
	}
	arg.Now = ts
	return q.gen.InitBrokerCursor(ctx, arg)
}

// AdvanceBrokerCursor advances a fenced broker cursor using canonical updated_at.
func (q *Queries) AdvanceBrokerCursor(ctx context.Context, arg AdvanceBrokerCursorParams) (int64, error) {
	ts, err := CanonicalTS(arg.Now)
	if err != nil {
		return 0, err
	}
	arg.Now = ts
	return q.gen.AdvanceBrokerCursor(ctx, arg)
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

// UpdateStageRunCapacity persists a run's accepted capacity observation.
func (q *Queries) UpdateStageRunCapacity(ctx context.Context, arg UpdateStageRunCapacityParams) (int64, error) {
	return q.gen.UpdateStageRunCapacity(ctx, arg)
}

// OpenBrokerRuns returns the runs whose broker reference may still change.
func (q *Queries) OpenBrokerRuns(ctx context.Context) ([]string, error) {
	return q.gen.OpenBrokerRuns(ctx)
}

// RetainedBrokerRuns returns every run's id and raw reference recorded in
// generation, open or settled.
func (q *Queries) RetainedBrokerRuns(ctx context.Context, generation int64) ([]sqlcgen.RetainedBrokerRunsRow, error) {
	return q.gen.RetainedBrokerRuns(ctx, sql.NullInt64{Int64: generation, Valid: true})
}

// BrokerCursor returns the cursor row of a host.
func (q *Queries) BrokerCursor(ctx context.Context, hostID string) (sqlcgen.BrokerCursorRow, error) {
	return q.gen.BrokerCursor(ctx, hostID)
}

// TaskByIdempotencyKey finds the task of an original submission.
func (q *Queries) TaskByIdempotencyKey(ctx context.Context, arg TaskByIdempotencyKeyParams) (sqlcgen.TaskByIdempotencyKeyRow, error) {
	return q.gen.TaskByIdempotencyKey(ctx, arg)
}

// EventByIdempotencyKey finds an actor's earlier write and any rejection of it.
func (q *Queries) EventByIdempotencyKey(ctx context.Context, arg EventByIdempotencyKeyParams) (sqlcgen.EventByIdempotencyKeyRow, error) {
	return q.gen.EventByIdempotencyKey(ctx, arg)
}

// CommandResult reports whether a command attempt's recorded result was rejected,
// and sql.ErrNoRows when it has none.
func (q *Queries) CommandResult(ctx context.Context, arg CommandResultParams) (bool, error) {
	return q.gen.CommandResult(ctx, arg)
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

// QueuedSummaries returns every queued task for the queue view.
func (q *Queries) QueuedSummaries(ctx context.Context) ([]sqlcgen.QueuedSummariesRow, error) {
	return q.gen.QueuedSummaries(ctx)
}

// QueueRuns returns every active run for the queue view.
func (q *Queries) QueueRuns(ctx context.Context) ([]sqlcgen.QueueRunsRow, error) {
	return q.gen.QueueRuns(ctx)
}

// AccountInvocationUsage returns every invocation of an account-routed run
// that ended in the queue's 7-day usage window.
func (q *Queries) AccountInvocationUsage(ctx context.Context, arg AccountInvocationUsageParams) ([]sqlcgen.AccountInvocationUsageRow, error) {
	return q.gen.AccountInvocationUsage(ctx, arg)
}

// AccountLatestWindows returns each account's latest ended run that reported
// any usage windows.
func (q *Queries) AccountLatestWindows(ctx context.Context) ([]sqlcgen.AccountLatestWindowsRow, error) {
	return q.gen.AccountLatestWindows(ctx)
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

// DueNotifications returns the pending send_notification rows due at or before now, in seq order.
func (q *Queries) DueNotifications(ctx context.Context, now string) ([]sqlcgen.DueNotificationsRow, error) {
	ts, err := CanonicalTS(now)
	if err != nil {
		return nil, err
	}
	return q.gen.DueNotifications(ctx, ts)
}

// LastSentNotificationAt returns the last done send of each notification template.
func (q *Queries) LastSentNotificationAt(ctx context.Context) ([]sqlcgen.LastSentNotificationAtRow, error) {
	return q.gen.LastSentNotificationAt(ctx)
}

// DueMaintenance returns the pending run_maintenance rows due at or before now, in seq order.
func (q *Queries) DueMaintenance(ctx context.Context, now string) ([]sqlcgen.DueMaintenanceRow, error) {
	ts, err := CanonicalTS(now)
	if err != nil {
		return nil, err
	}
	return q.gen.DueMaintenance(ctx, ts)
}

// MaintenanceCommand returns one run_maintenance command with its closing payload, if any.
func (q *Queries) MaintenanceCommand(ctx context.Context, id string) (sqlcgen.MaintenanceCommandRow, error) {
	return q.gen.MaintenanceCommand(ctx, id)
}

// EventCountUpTo returns the live event count up to a backup copy's own maximum seq.
func (q *Queries) EventCountUpTo(ctx context.Context, maxSeq int64) (int64, error) {
	return q.gen.EventCountUpTo(ctx, maxSeq)
}

// TerminalRunsEndedBefore returns terminal runs that ended before the given time.
func (q *Queries) TerminalRunsEndedBefore(ctx context.Context, before string) ([]sqlcgen.TerminalRunsEndedBeforeRow, error) {
	ts, err := CanonicalTS(before)
	if err != nil {
		return nil, err
	}
	return q.gen.TerminalRunsEndedBefore(ctx, ts)
}

// NotificationGate returns the gate and task facts a gate_opened notification renders.
func (q *Queries) NotificationGate(ctx context.Context, eventID string) (sqlcgen.NotificationGateRow, error) {
	return q.gen.NotificationGate(ctx, eventID)
}

// NotificationEvent returns the kind and payload of a notification's about_event.
func (q *Queries) NotificationEvent(ctx context.Context, id string) (sqlcgen.NotificationEventRow, error) {
	return q.gen.NotificationEvent(ctx, id)
}

// AlertByID returns an alert's kind, subject and severity.
func (q *Queries) AlertByID(ctx context.Context, id string) (sqlcgen.AlertByIDRow, error) {
	return q.gen.AlertByID(ctx, id)
}

// NotificationBacklog returns the pending send_notification count and the oldest one's created_at.
func (q *Queries) NotificationBacklog(ctx context.Context) (sqlcgen.NotificationBacklogRow, error) {
	return q.gen.NotificationBacklog(ctx)
}

// LastNotificationResult returns the latest send_notification command.finished.
func (q *Queries) LastNotificationResult(ctx context.Context) (sqlcgen.LastNotificationResultRow, error) {
	return q.gen.LastNotificationResult(ctx)
}

// SchemaVersion reports the applied migration version and whether the database
// carries this build's schema fingerprint.
func SchemaVersion(ctx context.Context, tx DBTX) (int, bool, error) {
	var version int64
	row := tx.QueryRowContext(ctx, "SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied = 1")
	if err := row.Scan(&version); err != nil {
		return 0, false, fmt.Errorf("store: schema version: %w", err)
	}
	return int(version), checkSchema(ctx, tx) == nil, nil
}
