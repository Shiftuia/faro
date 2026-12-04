package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/store"
)

// MaintenanceFailure is the maintenance adapter's answer to a backup or GC it
// could not complete: an unusable backup_dir or another write failure is
// unavailable; a failed restore check is internal.
type MaintenanceFailure struct {
	Code   contract.EventPayloadCommandFinishedErrorCode
	Detail string
}

func (f *MaintenanceFailure) Error() string { return string(f.Code) + ": " + f.Detail }

// MaintenanceRunner executes one run_maintenance command and returns its
// typed result, or a *MaintenanceFailure naming why it could not.
type MaintenanceRunner interface {
	Run(ctx context.Context, payload contract.CommandPayloadRunMaintenance) (contract.MaintenanceResult, error)
}

// MaintenanceWriter is the writer port Maintenance claims attempts and
// submits their outcome through; *engine.Engine satisfies it.
type MaintenanceWriter interface {
	ClaimCommandAttempt(ctx context.Context, id string, seen int64, now string) (int64, error)
	Submit(ctx context.Context, input contract.EventRecord) error
}

// maintenanceDispatchActor names the process that runs maintenance commands,
// distinct from the worker that reports stage runs.
var maintenanceDispatchActor = contract.Actor{Kind: contract.ActorKindSystem, ID: "engine"}

// Maintenance runs due run_maintenance commands one at a time, in seq order:
// claim through the writer, run, then submit the command.finished (INV-16), so
// a crash after the claim but before the record runs it again. A row an
// operator's trigger queued and one an older binary's scheduler left run just
// the same.
type Maintenance struct {
	db  *sql.DB
	w   MaintenanceWriter
	run MaintenanceRunner
	now func() time.Time
}

// NewMaintenance builds Maintenance over db, claiming and recording through w
// and executing through run.
func NewMaintenance(db *sql.DB, w MaintenanceWriter, run MaintenanceRunner, now func() time.Time) *Maintenance {
	return &Maintenance{db: db, w: w, run: run, now: now}
}

// Once claims and runs every due run_maintenance row. The due rows are read in
// full before any claim, so no read holds a connection the writer needs.
func (s *Maintenance) Once(ctx context.Context) error {
	now, err := store.CanonicalTS(s.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	q := store.New(s.db)
	due, err := q.DueMaintenance(ctx, now)
	if err != nil {
		return fmt.Errorf("dispatch: due maintenance: %w", err)
	}
	for _, row := range due {
		decoded, err := decode.Decode("faro/command.v1#/$defs/payload/run_maintenance", []byte(row.PayloadJson))
		if err != nil {
			return fmt.Errorf("dispatch: command %s payload: %w", row.ID, err)
		}
		payload := *decoded.(*contract.CommandPayloadRunMaintenance)
		claimed, err := s.w.ClaimCommandAttempt(ctx, row.ID, row.Attempts, now)
		if err != nil {
			return fmt.Errorf("dispatch: claim %s: %w", row.ID, err)
		}
		if claimed != 1 {
			continue
		}
		if err := s.runClaimed(ctx, row.ID, row.Attempts+1, now, payload); err != nil {
			return err
		}
	}
	return nil
}

// Serve claims and runs due maintenance commands in repeated passes, a second
// apart, until ctx ends. A failed pass is logged, never fatal: the next pass
// or the next daemon tries again.
func (s *Maintenance) Serve(ctx context.Context) error {
	ticker := time.NewTicker(serveInterval)
	defer ticker.Stop()
	for {
		if err := s.Once(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "maintenance_pass_failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// runClaimed runs and records the result of one claimed attempt.
func (s *Maintenance) runClaimed(
	ctx context.Context,
	id string,
	attempt int64,
	now string,
	payload contract.CommandPayloadRunMaintenance,
) error {
	result, runErr := s.run.Run(ctx, payload)
	finished := contract.EventPayloadCommandFinished{
		CommandID: contract.UUID(id), Kind: contract.EventPayloadCommandFinishedKindRunMaintenance,
	}
	// A Runner may return a partial result alongside its error: kept here so a
	// failed gc's command.finished still names what it removed.
	if result.Kind != "" {
		finished.Result = result
	}
	if runErr == nil {
		finished.Ok = true
	} else {
		finished.Error = maintenanceCommandErrorOf(runErr)
	}
	raw, err := json.Marshal(finished)
	if err != nil {
		return fmt.Errorf("dispatch: encode command.finished: %w", err)
	}
	var wirePayload contract.EventRecordPayload
	if err := json.Unmarshal(raw, &wirePayload); err != nil {
		return fmt.Errorf("dispatch: encode command.finished: %w", err)
	}
	causationKind := contract.EventRecordCausationKindCommand
	causationID := contract.UUID(id)
	attemptInt := int(attempt)
	ev := contract.EventRecord{
		Schema: "faro.event.v1", Kind: contract.EventKindCommandFinished, Ts: contract.Timestamp(now),
		Actor: maintenanceDispatchActor, CausationID: &causationID, CausationKind: &causationKind,
		CausationAttempt: &attemptInt, Payload: wirePayload,
	}
	return s.w.Submit(ctx, ev)
}

// maintenanceCommandErrorOf maps a Runner's answer to the command.finished
// error: a *MaintenanceFailure names its own code, a context deadline is a
// timeout, anything else internal with no detail to keep an adapter's own
// wording out of the stored event.
func maintenanceCommandErrorOf(err error) *contract.EventPayloadCommandFinishedError {
	var failure *MaintenanceFailure
	switch {
	case errors.As(err, &failure):
		return &contract.EventPayloadCommandFinishedError{Code: failure.Code, Detail: label(failure.Detail), Retryable: true}
	case errors.Is(err, context.DeadlineExceeded):
		return &contract.EventPayloadCommandFinishedError{Code: contract.EventPayloadCommandFinishedErrorCodeTimeout, Retryable: true}
	default:
		return &contract.EventPayloadCommandFinishedError{Code: contract.EventPayloadCommandFinishedErrorCodeInternal, Retryable: true}
	}
}
