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
	AccountInvocationUsageParams     = sqlcgen.AccountInvocationUsageParams
	AdvanceBrokerCursorParams        = sqlcgen.AdvanceBrokerCursorParams
	CloseRunCommandsParams           = sqlcgen.CloseRunCommandsParams
	CommandResultParams              = sqlcgen.CommandResultParams
	EventByIdempotencyKeyParams      = sqlcgen.EventByIdempotencyKeyParams
	EventsSinceParams                = sqlcgen.EventsSinceParams
	InitBrokerCursorParams           = sqlcgen.InitBrokerCursorParams
	InsertRefAlertKindParams         = sqlcgen.InsertRefAlertKindParams
	InsertRefCLIParams               = sqlcgen.InsertRefCLIParams
	InsertRefEffortParams            = sqlcgen.InsertRefEffortParams
	InsertRefEventKindParams         = sqlcgen.InsertRefEventKindParams
	InsertRefFailureClassParams      = sqlcgen.InsertRefFailureClassParams
	InsertRefOutcomeCodeParams       = sqlcgen.InsertRefOutcomeCodeParams
	InsertRefStageKindParams         = sqlcgen.InsertRefStageKindParams
	SetStageRunTranscriptPathParams  = sqlcgen.SetStageRunTranscriptPathParams
	SetNormalizedTranscriptParams    = sqlcgen.SetNormalizedTranscriptParams
	TranscriptNormalizeCandidatesRow = sqlcgen.TranscriptNormalizeCandidatesRow
	TerminalRunsEndedBeforeRow       = sqlcgen.TerminalRunsEndedBeforeRow
	InsertResultRoutingKeyParams     = sqlcgen.InsertResultRoutingKeyParams
	InsertResultSchemaParams         = sqlcgen.InsertResultSchemaParams
	ListTaskTextsParams              = sqlcgen.ListTaskTextsParams
	ListTasksRow                     = sqlcgen.ListTasksRow
	ListTasksParams                  = sqlcgen.ListTasksParams
	ResultRoutingKeyRegisteredParams = sqlcgen.ResultRoutingKeyRegisteredParams
	ResultSchemaDigestsRow           = sqlcgen.ResultSchemaDigestsRow
	TaskByIdempotencyKeyParams       = sqlcgen.TaskByIdempotencyKeyParams
	UpdateStageRunCapacityParams     = sqlcgen.UpdateStageRunCapacityParams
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

// SwitchSubjects returns the subject of each active account_off and cli_off switch.
func (q *Queries) SwitchSubjects(ctx context.Context) ([]sqlcgen.SwitchSubjectsRow, error) {
	return q.gen.SwitchSubjects(ctx)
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

// InsightUsage returns raw per-invocation token and cost rows, with the usage insight's grouping values, of the
// runs ended within [from, to].
func (q *Queries) InsightUsage(ctx context.Context, from, to string) ([]sqlcgen.InsightUsageRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.gen.InsightUsage(ctx, sqlcgen.InsightUsageParams{FromTs: f, ToTs: t})
}

// InsightModels returns raw per-invocation rows of the agent runs ended within [from, to].
func (q *Queries) InsightModels(ctx context.Context, from, to string) ([]sqlcgen.InsightModelsRow, error) {
	f, t, err := canonicalRange(from, to)
	if err != nil {
		return nil, err
	}
	return q.gen.InsightModels(ctx, sqlcgen.InsightModelsParams{FromTs: f, ToTs: t})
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

// RetainedBrokerRuns returns every run's id and raw reference ever recorded,
// open or settled.
func (q *Queries) RetainedBrokerRuns(ctx context.Context) ([]sqlcgen.RetainedBrokerRunsRow, error) {
	return q.gen.RetainedBrokerRuns(ctx)
}

// RefEventKinds returns every registered event kind.
func (q *Queries) RefEventKinds(ctx context.Context) ([]string, error) {
	return q.gen.RefEventKinds(ctx)
}

// InsertRefEventKind registers one event kind.
func (q *Queries) InsertRefEventKind(ctx context.Context, arg InsertRefEventKindParams) error {
	return q.gen.InsertRefEventKind(ctx, arg)
}

// RefAlertKinds returns every registered alert kind.
func (q *Queries) RefAlertKinds(ctx context.Context) ([]string, error) {
	return q.gen.RefAlertKinds(ctx)
}

// InsertRefAlertKind registers one alert kind.
func (q *Queries) InsertRefAlertKind(ctx context.Context, arg InsertRefAlertKindParams) error {
	return q.gen.InsertRefAlertKind(ctx, arg)
}

// RefStageKinds returns every registered stage kind.
func (q *Queries) RefStageKinds(ctx context.Context) ([]string, error) {
	return q.gen.RefStageKinds(ctx)
}

// InsertRefStageKind registers one stage kind.
func (q *Queries) InsertRefStageKind(ctx context.Context, arg InsertRefStageKindParams) error {
	return q.gen.InsertRefStageKind(ctx, arg)
}

// RefFailureClasses returns every registered failure class.
func (q *Queries) RefFailureClasses(ctx context.Context) ([]string, error) {
	return q.gen.RefFailureClasses(ctx)
}

// InsertRefFailureClass registers one failure class.
func (q *Queries) InsertRefFailureClass(ctx context.Context, arg InsertRefFailureClassParams) error {
	return q.gen.InsertRefFailureClass(ctx, arg)
}

// RefCLIs returns every registered CLI.
func (q *Queries) RefCLIs(ctx context.Context) ([]string, error) { return q.gen.RefCLIs(ctx) }

// InsertRefCLI registers one CLI.
func (q *Queries) InsertRefCLI(ctx context.Context, arg InsertRefCLIParams) error {
	return q.gen.InsertRefCLI(ctx, arg)
}

// RefEfforts returns every registered effort.
func (q *Queries) RefEfforts(ctx context.Context) ([]string, error) { return q.gen.RefEfforts(ctx) }

// InsertRefEffort registers one effort.
func (q *Queries) InsertRefEffort(ctx context.Context, arg InsertRefEffortParams) error {
	return q.gen.InsertRefEffort(ctx, arg)
}

// RefOutcomeCodes returns every registered outcome code.
func (q *Queries) RefOutcomeCodes(ctx context.Context) ([]string, error) {
	return q.gen.RefOutcomeCodes(ctx)
}

// InsertRefOutcomeCode registers one outcome code.
func (q *Queries) InsertRefOutcomeCode(ctx context.Context, arg InsertRefOutcomeCodeParams) error {
	return q.gen.InsertRefOutcomeCode(ctx, arg)
}

// ResultSchemaDigests returns every registered result schema's id and sha256.
func (q *Queries) ResultSchemaDigests(ctx context.Context) ([]ResultSchemaDigestsRow, error) {
	return q.gen.ResultSchemaDigests(ctx)
}

// ResultSchemaByID returns one registered result schema's id, sha256 and bytes.
func (q *Queries) ResultSchemaByID(ctx context.Context, id string) (sqlcgen.ResultSchemaByIDRow, error) {
	return q.gen.ResultSchemaByID(ctx, id)
}

// InsertResultSchema registers one result schema.
func (q *Queries) InsertResultSchema(ctx context.Context, arg InsertResultSchemaParams) error {
	return q.gen.InsertResultSchema(ctx, arg)
}

// InsertResultRoutingKey registers one result schema's routing key.
func (q *Queries) InsertResultRoutingKey(ctx context.Context, arg InsertResultRoutingKeyParams) error {
	return q.gen.InsertResultRoutingKey(ctx, arg)
}

// FailureClassRegistered reports whether value is a registered failure class.
func (q *Queries) FailureClassRegistered(ctx context.Context, value string) (bool, error) {
	return q.gen.FailureClassRegistered(ctx, value)
}

// ResultRoutingKeyRegistered reports whether key is registered for schemaID.
func (q *Queries) ResultRoutingKeyRegistered(ctx context.Context, arg ResultRoutingKeyRegisteredParams) (bool, error) {
	return q.gen.ResultRoutingKeyRegistered(ctx, arg)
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

// ListTaskTexts returns the seq, title and brief of the tasks ListTasks would page for the same filters.
func (q *Queries) ListTaskTexts(ctx context.Context, arg ListTaskTextsParams) ([]sqlcgen.ListTaskTextsRow, error) {
	return q.gen.ListTaskTexts(ctx, arg)
}

// LabelsForTasks returns every label of the listed tasks. taskIDs is a JSON array of task ids.
func (q *Queries) LabelsForTasks(ctx context.Context, taskIDs string) ([]sqlcgen.TaskLabel, error) {
	return q.gen.LabelsForTasks(ctx, taskIDs)
}

// TaskIDBySeq returns the id of the task at seq, sql.ErrNoRows when none.
func (q *Queries) TaskIDBySeq(ctx context.Context, seq int64) (string, error) {
	return q.gen.TaskIDBySeq(ctx, seq)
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

// TaskRejectedWindows returns the rejected quota windows a task's ended runs reported.
func (q *Queries) TaskRejectedWindows(ctx context.Context, taskID string) ([]sqlcgen.TaskRejectedWindowsRow, error) {
	return q.gen.TaskRejectedWindows(ctx, taskID)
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

// RunsForTasks returns every run of the listed tasks, for their pipeline
// nodes and running_s totals, in one statement. taskIDs is a JSON array of
// task ids.
func (q *Queries) RunsForTasks(ctx context.Context, taskIDs string) ([]sqlcgen.RunsForTasksRow, error) {
	return q.gen.RunsForTasks(ctx, taskIDs)
}

// InvocationUsageForTasks returns every invocation of the listed tasks'
// runs, for their exact Go usage sums, in one statement. taskIDs is a JSON
// array of task ids.
func (q *Queries) InvocationUsageForTasks(ctx context.Context, taskIDs string) ([]sqlcgen.InvocationUsageForTasksRow, error) {
	return q.gen.InvocationUsageForTasks(ctx, taskIDs)
}

// DeclarationsForShas returns the declaration of every listed sha256, for a
// list read's pipeline nodes, in one statement however many pins are
// listed. shas is a JSON array of sha256 values.
func (q *Queries) DeclarationsForShas(ctx context.Context, shas string) ([]sqlcgen.DeclarationsForShasRow, error) {
	return q.gen.DeclarationsForShas(ctx, shas)
}

// WorkTypePinCounts returns, for every declaration some task pins, how many
// tasks pin it and how many of those are open, in one statement.
func (q *Queries) WorkTypePinCounts(ctx context.Context) ([]sqlcgen.WorkTypePinCountsRow, error) {
	return q.gen.WorkTypePinCounts(ctx)
}

// AccountInvocationUsage returns every invocation of an account-routed run
// that ended in the queue's 7-day usage window.
func (q *Queries) AccountInvocationUsage(ctx context.Context, arg AccountInvocationUsageParams) ([]sqlcgen.AccountInvocationUsageRow, error) {
	return q.gen.AccountInvocationUsage(ctx, arg)
}

// AccountLatestWindow returns the account's latest ended run that reported any
// usage windows, sql.ErrNoRows when none did.
func (q *Queries) AccountLatestWindow(ctx context.Context, account string) (sqlcgen.AccountLatestWindowRow, error) {
	return q.gen.AccountLatestWindow(ctx, sql.NullString{String: account, Valid: true})
}

// AccountLastSuccess returns when the account's newest run that ended succeeded ended; empty when none did.
func (q *Queries) AccountLastSuccess(ctx context.Context, account string) (string, error) {
	return q.gen.AccountLastSuccess(ctx, sql.NullString{String: account, Valid: true})
}

// AlertIDsBySubject returns the ids of every alert, open or cleared, of one kind and subject.
func (q *Queries) AlertIDsBySubject(ctx context.Context, kind, subject string) ([]string, error) {
	return q.gen.AlertIDsBySubject(ctx, sqlcgen.AlertIDsBySubjectParams{Kind: kind, Subject: subject})
}

// QuotaWindows returns the current state of every observed quota window.
func (q *Queries) QuotaWindows(ctx context.Context) ([]sqlcgen.QuotaWindow, error) {
	return q.gen.QuotaWindows(ctx)
}

// EventsSince returns a keyset page of events after a sequence.
func (q *Queries) EventsSince(ctx context.Context, arg EventsSinceParams) ([]sqlcgen.EventsSinceRow, error) {
	return q.gen.EventsSince(ctx, arg)
}

// OpenAlerts returns uncleared alerts.
func (q *Queries) OpenAlerts(ctx context.Context) ([]sqlcgen.OpenAlertsRow, error) {
	return q.gen.OpenAlerts(ctx)
}

// ActiveSwitches returns the active row of each switch kind and subject.
func (q *Queries) ActiveSwitches(ctx context.Context) ([]sqlcgen.ActiveSwitchesRow, error) {
	return q.gen.ActiveSwitches(ctx)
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

// LastSentNotificationAt returns the last done send of each notification template at or after since.
func (q *Queries) LastSentNotificationAt(ctx context.Context, since string) ([]sqlcgen.LastSentNotificationAtRow, error) {
	ts, err := CanonicalTS(since)
	if err != nil {
		return nil, err
	}
	return q.gen.LastSentNotificationAt(ctx, ts)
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

// StageRunInvocationNumbers returns a run's recorded invocation numbers, each
// naming its own raw CLI log pair inv-<n>.std{out,err}.
func (q *Queries) StageRunInvocationNumbers(ctx context.Context, stageRunID string) ([]int64, error) {
	return q.gen.StageRunInvocationNumbers(ctx, stageRunID)
}

// TranscriptRuns returns the ended runs with a run dir and where each records its transcript,
// the transcript migration's candidates.
func (q *Queries) TranscriptRuns(ctx context.Context) ([]sqlcgen.TranscriptRunsRow, error) {
	return q.gen.TranscriptRuns(ctx)
}

// StageRunStdouts returns the digest and size of each recorded invocation's raw stdout of a run.
func (q *Queries) StageRunStdouts(ctx context.Context, stageRunID string) ([]sqlcgen.StageRunStdoutsRow, error) {
	return q.gen.StageRunStdouts(ctx, stageRunID)
}

// SetStageRunTranscriptPath repoints a run's recorded transcript at its store object, only while
// it still records the path it was read at, and reports whether it did.
func (q *Queries) SetStageRunTranscriptPath(ctx context.Context, arg SetStageRunTranscriptPathParams) (bool, error) {
	n, err := q.gen.SetStageRunTranscriptPath(ctx, arg)
	return n == 1, err
}

// TranscriptNormalizeCandidates returns the ended agent runs with a run dir and an invocation, each with the
// normalizer version its normalized transcript has, the normalization's candidates.
func (q *Queries) TranscriptNormalizeCandidates(ctx context.Context) ([]sqlcgen.TranscriptNormalizeCandidatesRow, error) {
	return q.gen.TranscriptNormalizeCandidates(ctx)
}

// SetNormalizedTranscript records a run's normalized transcript, only on an ended run, and reports
// whether it did.
func (q *Queries) SetNormalizedTranscript(ctx context.Context, arg SetNormalizedTranscriptParams) (bool, error) {
	n, err := q.gen.SetNormalizedTranscript(ctx, arg)
	return n == 1, err
}

// RunsOfTasksClosedBefore returns the runs of a task that closed before the given time, for GC's
// out-ref sweep.
func (q *Queries) RunsOfTasksClosedBefore(ctx context.Context, before string) ([]string, error) {
	ts, err := CanonicalTS(before)
	if err != nil {
		return nil, err
	}
	return q.gen.RunsOfTasksClosedBefore(ctx, ts)
}

// TasksClosedBefore returns the tasks that closed before the given time, for GC's input sweep.
func (q *Queries) TasksClosedBefore(ctx context.Context, before string) ([]string, error) {
	ts, err := CanonicalTS(before)
	if err != nil {
		return nil, err
	}
	return q.gen.TasksClosedBefore(ctx, ts)
}

// ActiveStageRunCount returns the count of stage runs starting, running or stopping, the toolchain
// caches GC must not trim under.
func (q *Queries) ActiveStageRunCount(ctx context.Context) (int64, error) {
	return q.gen.ActiveStageRunCount(ctx)
}

// NotificationGate returns the gate and task facts a gate_opened notification renders.
func (q *Queries) NotificationGate(ctx context.Context, eventID string) (sqlcgen.NotificationGateRow, error) {
	return q.gen.NotificationGate(ctx, eventID)
}

// TaskNotifyRef returns the notify_ref of a task's spec, empty when it has none.
func (q *Queries) TaskNotifyRef(ctx context.Context, taskID string) (string, error) {
	return q.gen.TaskNotifyRef(ctx, taskID)
}

// NotificationEvent returns the kind and payload of a notification's about_event.
func (q *Queries) NotificationEvent(ctx context.Context, id string) (sqlcgen.NotificationEventRow, error) {
	return q.gen.NotificationEvent(ctx, id)
}

// AlertByID returns an alert's kind, subject and severity.
func (q *Queries) AlertByID(ctx context.Context, id string) (sqlcgen.AlertByIDRow, error) {
	return q.gen.AlertByID(ctx, id)
}

// NotificationTaskEnd returns the task and outcome facts a task_ended notification renders.
func (q *Queries) NotificationTaskEnd(ctx context.Context, taskID string) (sqlcgen.NotificationTaskEndRow, error) {
	return q.gen.NotificationTaskEnd(ctx, taskID)
}

// TaskInvocationCosts returns every invocation cost the task's stage runs reported.
func (q *Queries) TaskInvocationCosts(ctx context.Context, taskID string) ([]sql.NullString, error) {
	return q.gen.TaskInvocationCosts(ctx, taskID)
}

// NotificationBacklog returns the pending send_notification count and the oldest one's created_at.
func (q *Queries) NotificationBacklog(ctx context.Context) (sqlcgen.NotificationBacklogRow, error) {
	return q.gen.NotificationBacklog(ctx)
}

// LastNotificationResult returns the latest send_notification command.finished.
func (q *Queries) LastNotificationResult(ctx context.Context) (sqlcgen.LastNotificationResultRow, error) {
	return q.gen.LastNotificationResult(ctx)
}

// SchemaVersion reports how many of this build's forward migrations the
// database has applied, and whether its fingerprint is this build's full
// one, fp(n).
func SchemaVersion(ctx context.Context, tx DBTX) (int, bool, error) {
	files, err := migrationFiles(shippedMigrations())
	if err != nil {
		return 0, false, err
	}
	version, _, _, err := schemaState(ctx, tx)
	if err != nil {
		return 0, false, fmt.Errorf("store: schema version: %w", err)
	}
	for k := len(files); k >= 0; k-- {
		if int64(fingerprintPrefix(files, k)) == version {
			return k, k == len(files), nil
		}
	}
	return 0, false, nil
}

// DigestEnds returns the tasks that closed after the first bound and up to the second.
func (q *Queries) DigestEnds(ctx context.Context, after, until string) ([]sqlcgen.DigestEndsRow, error) {
	a, u, err := canonicalPair(after, until)
	if err != nil {
		return nil, err
	}
	return q.gen.DigestEnds(ctx, sqlcgen.DigestEndsParams{After: a, Until: u})
}

// DigestInvocationCosts returns the costs of the invocations that ended after the first bound and up to the second.
func (q *Queries) DigestInvocationCosts(ctx context.Context, after, until string) ([]sql.NullString, error) {
	a, u, err := canonicalPair(after, until)
	if err != nil {
		return nil, err
	}
	return q.gen.DigestInvocationCosts(ctx, sqlcgen.DigestInvocationCostsParams{After: a, Until: u})
}

func canonicalPair(after, until string) (string, string, error) {
	a, err := CanonicalTS(after)
	if err != nil {
		return "", "", err
	}
	u, err := CanonicalTS(until)
	return a, u, err
}

// DigestOpenTasks returns the queued, running and blocked tasks in seq order.
func (q *Queries) DigestOpenTasks(ctx context.Context) ([]sqlcgen.DigestOpenTasksRow, error) {
	return q.gen.DigestOpenTasks(ctx)
}

// DigestStageRuns returns the stage runs of every running or blocked task in creation order.
func (q *Queries) DigestStageRuns(ctx context.Context) ([]sqlcgen.DigestStageRunsRow, error) {
	return q.gen.DigestStageRuns(ctx)
}

// DigestClaims returns when each running task last entered running.
func (q *Queries) DigestClaims(ctx context.Context) ([]sqlcgen.DigestClaimsRow, error) {
	return q.gen.DigestClaims(ctx)
}

// DigestOpenGates returns when each task's oldest open gate opened.
func (q *Queries) DigestOpenGates(ctx context.Context) ([]sqlcgen.DigestOpenGatesRow, error) {
	return q.gen.DigestOpenGates(ctx)
}

// LastDigestDay returns the local day of the newest digest, empty when none.
func (q *Queries) LastDigestDay(ctx context.Context) (string, error) {
	return q.gen.LastDigestDay(ctx)
}
