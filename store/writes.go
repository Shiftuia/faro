package store

import (
	"context"
	"database/sql"

	"github.com/Shiftuia/faro/store/internal/sqlcgen"
)

// Parameter and row types of the writer queries.
type (
	ActiveStageRunsRow          = sqlcgen.ActiveStageRunsRow
	ClearAlertParams            = sqlcgen.ClearAlertParams
	HostresRunRow               = sqlcgen.HostresRunRow
	InsertAlertParams           = sqlcgen.InsertAlertParams
	SetHostresIntentParams      = sqlcgen.SetHostresIntentParams
	RebindHostresInstanceParams = sqlcgen.RebindHostresInstanceParams
	EventByIdempotencyKeyRow    = sqlcgen.EventByIdempotencyKeyRow
	FinishCommandParams         = sqlcgen.FinishCommandParams
	GetCommandRow               = sqlcgen.GetCommandRow
	InsertCommandParams         = sqlcgen.InsertCommandParams
	InsertEventParams           = sqlcgen.InsertEventParams
	InsertGateParams            = sqlcgen.InsertGateParams
	InsertInvocationParams      = sqlcgen.InsertInvocationParams
	InsertStageRunParams        = sqlcgen.InsertStageRunParams
	InsertSwitchParams          = sqlcgen.InsertSwitchParams
	InsertTaskParams            = sqlcgen.InsertTaskParams
	SetStageRunProcessParams    = sqlcgen.SetStageRunProcessParams
	SupersedeSwitchParams       = sqlcgen.SupersedeSwitchParams
	UpdateGateParams            = sqlcgen.UpdateGateParams
	UpdateStageRunParams        = sqlcgen.UpdateStageRunParams
	UpdateTaskParams            = sqlcgen.UpdateTaskParams
)

// canonical rewrites every timestamp in place through CanonicalTS (D-116).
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

// WorkTypeBySHA returns a pinned declaration.
func (q *Queries) WorkTypeBySHA(ctx context.Context, sha256 string) (string, error) {
	return q.gen.WorkTypeBySHA(ctx, sha256)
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
	if err := canonicalNull(&arg.ClosedAt); err != nil {
		return 0, err
	}
	return q.gen.UpdateTask(ctx, arg)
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

// HostresRun returns one run's hostres identity, stored view and start_job payload.
func (q *Queries) HostresRun(ctx context.Context, id string) (HostresRunRow, error) {
	return q.gen.HostresRun(ctx, id)
}

// UnresolvedHostresRuns returns the runs holding a submit intent with no recorded lease.
func (q *Queries) UnresolvedHostresRuns(ctx context.Context) ([]string, error) {
	return q.gen.UnresolvedHostresRuns(ctx)
}

// HostresRunByLease returns the run that recorded a lease.
func (q *Queries) HostresRunByLease(ctx context.Context, leaseID sql.NullString) (string, error) {
	return q.gen.HostresRunByLease(ctx, leaseID)
}

// SetHostresIntent writes the submit intent of a run with no recorded lease.
func (q *Queries) SetHostresIntent(ctx context.Context, arg SetHostresIntentParams) (int64, error) {
	return q.gen.SetHostresIntent(ctx, arg)
}

// RebindHostresInstance moves the cursor to a newer daemon instance.
func (q *Queries) RebindHostresInstance(ctx context.Context, arg RebindHostresInstanceParams) (int64, error) {
	return q.gen.RebindHostresInstance(ctx, arg)
}

// ReferencedHostresSessions returns the sessions whose secret is still needed.
func (q *Queries) ReferencedHostresSessions(ctx context.Context) ([]sql.NullString, error) {
	return q.gen.ReferencedHostresSessions(ctx)
}

// InsertAlert opens an alert row.
func (q *Queries) InsertAlert(ctx context.Context, arg InsertAlertParams) error {
	return q.gen.InsertAlert(ctx, arg)
}

// ClearAlert closes an open alert row.
func (q *Queries) ClearAlert(ctx context.Context, arg ClearAlertParams) (int64, error) {
	return q.gen.ClearAlert(ctx, arg)
}
