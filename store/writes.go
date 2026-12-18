package store

import (
	"context"
	"database/sql"

	"github.com/Shiftuia/faro/store/internal/sqlcgen"
)

// Parameter and row types of the writer queries.
type (
	ActiveStageRunsRow           = sqlcgen.ActiveStageRunsRow
	ClearAlertParams             = sqlcgen.ClearAlertParams
	ClientResultOutcomesParams   = sqlcgen.ClientResultOutcomesParams
	BrokerRunRow                 = sqlcgen.BrokerRunRow
	InsertAlertParams            = sqlcgen.InsertAlertParams
	InsightUsageRow              = sqlcgen.InsightUsageRow
	InsertQuotaObservationParams = sqlcgen.InsertQuotaObservationParams
	UpsertQuotaWindowParams      = sqlcgen.UpsertQuotaWindowParams
	QuotaWindow                  = sqlcgen.QuotaWindow
	SetBrokerPendingParams       = sqlcgen.SetBrokerPendingParams
	ObservedBrokerRefsRow        = sqlcgen.ObservedBrokerRefsRow
	SwapBrokerRefParams          = sqlcgen.SwapBrokerRefParams
	RebindBrokerInstanceParams   = sqlcgen.RebindBrokerInstanceParams
	EventByIdempotencyKeyRow     = sqlcgen.EventByIdempotencyKeyRow
	FinishCommandParams          = sqlcgen.FinishCommandParams
	GetCommandRow                = sqlcgen.GetCommandRow
	InsertCommandParams          = sqlcgen.InsertCommandParams
	InsertEventParams            = sqlcgen.InsertEventParams
	InsertGateParams             = sqlcgen.InsertGateParams
	InsertInvocationParams       = sqlcgen.InsertInvocationParams
	InsertStageRunParams         = sqlcgen.InsertStageRunParams
	InsertSwitchParams           = sqlcgen.InsertSwitchParams
	InsertTaskParams             = sqlcgen.InsertTaskParams
	InsertWorkTypeParams         = sqlcgen.InsertWorkTypeParams
	SetStageRunProcessParams     = sqlcgen.SetStageRunProcessParams
	SupersedeSwitchParams        = sqlcgen.SupersedeSwitchParams
	UpdateGateParams             = sqlcgen.UpdateGateParams
	UpdateStageRunParams         = sqlcgen.UpdateStageRunParams
	UpdateTaskParams             = sqlcgen.UpdateTaskParams
)

// canonical rewrites every timestamp in place through CanonicalTS.
func canonical(fields ...*string) error {
	for _, f := range fields {
		ts, err := CanonicalTS(*f)
		if err != nil {
			return err
		}
		*f = ts
	}
	return nil
}

// canonicalNull is canonical for nullable timestamps; NULL stays NULL.
func canonicalNull(fields ...*sql.NullString) error {
	for _, f := range fields {
		if !f.Valid {
			continue
		}
		if err := canonical(&f.String); err != nil {
			return err
		}
	}
	return nil
}

// InsertEvent appends one event and returns its writer seq.
func (q *Queries) InsertEvent(ctx context.Context, arg InsertEventParams) (int64, error) {
	if err := canonical(&arg.Ts); err != nil {
		return 0, err
	}
	return q.gen.InsertEvent(ctx, arg)
}

// EventPayload returns the stored payload of one event.
func (q *Queries) EventPayload(ctx context.Context, id string) (string, error) {
	return q.gen.EventPayload(ctx, id)
}

// LatestConfigApplied returns the payload of the newest config.applied event.
func (q *Queries) LatestConfigApplied(ctx context.Context) (string, error) {
	return q.gen.LatestConfigApplied(ctx)
}

// AccountObservedAt is when the newest usage window of an account was observed, "" when none was.
func (q *Queries) AccountObservedAt(ctx context.Context, account string) (string, error) {
	return q.gen.AccountObservedAt(ctx, account)
}

// FirstConfigAppliedAt is when the first config.applied event was recorded.
func (q *Queries) FirstConfigAppliedAt(ctx context.Context) (string, error) {
	return q.gen.FirstConfigAppliedAt(ctx)
}

// AccountProbes reports the newest submission and whether one is open among the tasks carrying a probe label.
func (q *Queries) AccountProbes(ctx context.Context, label string) (sqlcgen.AccountProbesRow, error) {
	return q.gen.AccountProbes(ctx, label)
}

// WorkTypeBySHA returns a pinned declaration.
func (q *Queries) WorkTypeBySHA(ctx context.Context, sha256 string) (string, error) {
	return q.gen.WorkTypeBySHA(ctx, sha256)
}

// InsertWorkType stores one declaration under its digest unless that digest is already stored.
func (q *Queries) InsertWorkType(ctx context.Context, arg InsertWorkTypeParams) error {
	return q.gen.InsertWorkType(ctx, arg)
}

// InsertTask creates a task row.
func (q *Queries) InsertTask(ctx context.Context, arg InsertTaskParams) error {
	if err := canonical(&arg.EnqueuedAt, &arg.CreatedAt, &arg.UpdatedAt); err != nil {
		return err
	}
	return q.gen.InsertTask(ctx, arg)
}

// UpdateTask rewrites a task's mutable columns.
func (q *Queries) UpdateTask(ctx context.Context, arg UpdateTaskParams) (int64, error) {
	if err := canonical(&arg.EnqueuedAt, &arg.UpdatedAt); err != nil {
		return 0, err
	}
	if err := canonicalNull(&arg.ClosedAt, &arg.ArchivedAt); err != nil {
		return 0, err
	}
	return q.gen.UpdateTask(ctx, arg)
}

// InsertTaskLabel gives a task a label it may already have.
func (q *Queries) InsertTaskLabel(ctx context.Context, taskID, label string) error {
	return q.gen.InsertTaskLabel(ctx, sqlcgen.InsertTaskLabelParams{TaskID: taskID, Label: label})
}

// DeleteTaskLabel takes a label from a task.
func (q *Queries) DeleteTaskLabel(ctx context.Context, taskID, label string) error {
	return q.gen.DeleteTaskLabel(ctx, sqlcgen.DeleteTaskLabelParams{TaskID: taskID, Label: label})
}

// TaskLabels returns a task's labels in ascending order.
func (q *Queries) TaskLabels(ctx context.Context, taskID string) ([]string, error) {
	return q.gen.TaskLabels(ctx, taskID)
}

// NextArchivableTask returns the oldest closed, unarchived task closed at or before cutoff.
func (q *Queries) NextArchivableTask(ctx context.Context, cutoff string) (string, error) {
	ts, err := CanonicalTS(cutoff)
	if err != nil {
		return "", err
	}
	return q.gen.NextArchivableTask(ctx, ts)
}

// InsertStageRun creates a stage run's identity columns.
func (q *Queries) InsertStageRun(ctx context.Context, arg InsertStageRunParams) error {
	if err := canonical(&arg.CreatedAt); err != nil {
		return err
	}
	if err := canonicalNull(&arg.RetryAfter); err != nil {
		return err
	}
	return q.gen.InsertStageRun(ctx, arg)
}

// UpdateStageRun rewrites a stage run's mutable columns.
func (q *Queries) UpdateStageRun(ctx context.Context, arg UpdateStageRunParams) (int64, error) {
	if err := canonicalNull(&arg.StartedAt, &arg.EndedAt); err != nil {
		return 0, err
	}
	return q.gen.UpdateStageRun(ctx, arg)
}

// SetStageRunProcess records the live process reported by stage_run.started.
func (q *Queries) SetStageRunProcess(ctx context.Context, arg SetStageRunProcessParams) (int64, error) {
	return q.gen.SetStageRunProcess(ctx, arg)
}

// InsertInvocation records one CLI invocation.
func (q *Queries) InsertInvocation(ctx context.Context, arg InsertInvocationParams) error {
	if err := canonical(&arg.StartedAt); err != nil {
		return err
	}
	if err := canonicalNull(&arg.EndedAt); err != nil {
		return err
	}
	return q.gen.InsertInvocation(ctx, arg)
}

// InsertGate creates a gate row.
func (q *Queries) InsertGate(ctx context.Context, arg InsertGateParams) error {
	if err := canonical(&arg.OpenedAt); err != nil {
		return err
	}
	if err := canonicalNull(&arg.Deadline); err != nil {
		return err
	}
	return q.gen.InsertGate(ctx, arg)
}

// UpdateGate rewrites a gate's state and answer.
func (q *Queries) UpdateGate(ctx context.Context, arg UpdateGateParams) (int64, error) {
	if err := canonicalNull(&arg.ClosedAt); err != nil {
		return 0, err
	}
	return q.gen.UpdateGate(ctx, arg)
}

// GateTaskID returns the task owning a gate.
func (q *Queries) GateTaskID(ctx context.Context, id string) (string, error) {
	return q.gen.GateTaskID(ctx, id)
}

// LatestConfigAppliedEventID returns the id of the config.applied in force.
func (q *Queries) LatestConfigAppliedEventID(ctx context.Context) (string, error) {
	return q.gen.LatestConfigAppliedEventID(ctx)
}

// OpenOperatorMaintenanceCommand returns the oldest open run_maintenance row
// an operator queued of kind.
func (q *Queries) OpenOperatorMaintenanceCommand(ctx context.Context, kind string) (sqlcgen.OpenOperatorMaintenanceCommandRow, error) {
	return q.gen.OpenOperatorMaintenanceCommand(ctx, kind)
}

// InsertCommand appends a pending outbox row.
func (q *Queries) InsertCommand(ctx context.Context, arg InsertCommandParams) error {
	if err := canonical(&arg.CreatedAt); err != nil {
		return err
	}
	if err := canonicalNull(&arg.NotBefore); err != nil {
		return err
	}
	return q.gen.InsertCommand(ctx, arg)
}

// GetCommand returns one outbox row.
func (q *Queries) GetCommand(ctx context.Context, id string) (GetCommandRow, error) {
	return q.gen.GetCommand(ctx, id)
}

// FinishCommand closes an open command at the reported attempt.
func (q *Queries) FinishCommand(ctx context.Context, arg FinishCommandParams) (int64, error) {
	if err := canonical(&arg.Now); err != nil {
		return 0, err
	}
	return q.gen.FinishCommand(ctx, arg)
}

// InsertSwitch creates a switch row.
func (q *Queries) InsertSwitch(ctx context.Context, arg InsertSwitchParams) error {
	if err := canonical(&arg.CreatedAt); err != nil {
		return err
	}
	if err := canonicalNull(&arg.ExpiresAt); err != nil {
		return err
	}
	return q.gen.InsertSwitch(ctx, arg)
}

// SupersedeSwitch ends an active switch row.
func (q *Queries) SupersedeSwitch(ctx context.Context, arg SupersedeSwitchParams) (int64, error) {
	if err := canonical(&arg.Now); err != nil {
		return 0, err
	}
	return q.gen.SupersedeSwitch(ctx, arg)
}

// BrokerRun returns one run's capacity columns and start_job.
func (q *Queries) BrokerRun(ctx context.Context, id string) (BrokerRunRow, error) {
	return q.gen.BrokerRun(ctx, id)
}

// BrokerWork returns the runs a capacity pass has to look at.
func (q *Queries) BrokerWork(ctx context.Context) ([]string, error) {
	return q.gen.BrokerWork(ctx)
}

// EndedJobRuns returns the runs that are over and had a start_job.
func (q *Queries) EndedJobRuns(ctx context.Context) ([]string, error) {
	return q.gen.EndedJobRuns(ctx)
}

// EndedRwMainWorkspaces returns the ended runs whose start_job asked for an rw-main workspace, with the paths a
// release removes.
func (q *Queries) EndedRwMainWorkspaces(ctx context.Context) ([]sqlcgen.EndedRwMainWorkspacesRow, error) {
	return q.gen.EndedRwMainWorkspaces(ctx)
}

// SetReleaseFailed marks a run whose workspace release failed for good, so no pass offers it again.
func (q *Queries) SetReleaseFailed(ctx context.Context, id, failure string) error {
	return q.gen.SetReleaseFailed(ctx, sqlcgen.SetReleaseFailedParams{Error: sql.NullString{String: failure, Valid: true}, ID: id})
}

// HasOpenGateOnRun reports an open gate on the run.
func (q *Queries) HasOpenGateOnRun(ctx context.Context, run string) (bool, error) {
	return q.gen.HasOpenGateOnRun(ctx, sql.NullString{String: run, Valid: true})
}

// ObservedBrokerRefs returns a run's capacity observations that were not
// rejected, oldest first.
func (q *Queries) ObservedBrokerRefs(
	ctx context.Context,
	stageRunID sql.NullString,
) ([]ObservedBrokerRefsRow, error) {
	return q.gen.ObservedBrokerRefs(ctx, stageRunID)
}

// SettleRefusedRequest ends the capacity passes of a run whose request the broker
// refused for good.
func (q *Queries) SettleRefusedRequest(ctx context.Context, id string) (int64, error) {
	return q.gen.SettleRefusedRequest(ctx, id)
}

// SetBrokerPending sets or clears the mark of an unanswered capacity request.
func (q *Queries) SetBrokerPending(ctx context.Context, arg SetBrokerPendingParams) (int64, error) {
	return q.gen.SetBrokerPending(ctx, arg)
}

// SwapBrokerRef replaces a run's broker reference if it is still the one read.
func (q *Queries) SwapBrokerRef(ctx context.Context, arg SwapBrokerRefParams) (int64, error) {
	return q.gen.SwapBrokerRef(ctx, arg)
}

// RebindBrokerInstance moves the cursor to a newer broker instance.
func (q *Queries) RebindBrokerInstance(ctx context.Context, arg RebindBrokerInstanceParams) (int64, error) {
	return q.gen.RebindBrokerInstance(ctx, arg)
}

// TaskExists reports whether a task has been created.
func (q *Queries) TaskExists(ctx context.Context, id string) (bool, error) {
	return q.gen.TaskExists(ctx, id)
}

// ClientResultOutcomes lists a source's newest ended client-result tasks' outcome codes, newest first.
func (q *Queries) ClientResultOutcomes(ctx context.Context, arg ClientResultOutcomesParams) ([]string, error) {
	return q.gen.ClientResultOutcomes(ctx, arg)
}

// TaskNotifyOnEnd reports the effective notify_on_end intake recorded for a task.
func (q *Queries) TaskNotifyOnEnd(ctx context.Context, id string) (bool, error) {
	n, err := q.gen.TaskNotifyOnEnd(ctx, id)
	return n != 0, err
}

// InsertAlert opens an alert row.
func (q *Queries) InsertAlert(ctx context.Context, arg InsertAlertParams) error {
	return q.gen.InsertAlert(ctx, arg)
}

// ClearAlert closes an open alert row.
func (q *Queries) ClearAlert(ctx context.Context, arg ClearAlertParams) (int64, error) {
	return q.gen.ClearAlert(ctx, arg)
}

// InsertQuotaObservation stores one reported window in the history.
func (q *Queries) InsertQuotaObservation(ctx context.Context, arg InsertQuotaObservationParams) error {
	return q.gen.InsertQuotaObservation(ctx, arg)
}

// UpsertQuotaWindow makes an observation the window's state unless a newer one is.
func (q *Queries) UpsertQuotaWindow(ctx context.Context, arg UpsertQuotaWindowParams) error {
	return q.gen.UpsertQuotaWindow(ctx, arg)
}

// StrandedSince is when the stranded condition began, empty while it does not hold.
func (q *Queries) StrandedSince(ctx context.Context) (string, error) {
	return q.gen.StrandedSince(ctx)
}

// SetStrandedSince records the start of the stranded condition unless one is recorded.
func (q *Queries) SetStrandedSince(ctx context.Context, since string) error {
	return q.gen.SetStrandedSince(ctx, since)
}

// ClearStrandedSince forgets the start once the condition no longer holds.
func (q *Queries) ClearStrandedSince(ctx context.Context) error {
	return q.gen.ClearStrandedSince(ctx)
}
