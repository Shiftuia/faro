package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

const rejectedKindMaxRunes = 64

// Submit applies one internal input: a worker's stage_run.started or
// stage_run.ended, or a command.finished. The writer assigns its identity and seq
// and Submit returns once the outcome is committed; a persisted domain rejection
// completes the submission. A repeat of a recorded (command, kind, attempt) changes
// nothing. A report that does not belong to the command it names is an error and
// writes nothing, and so is a failed end of a run that is stopping for a capacity
// loss and reports another class. An unknown or schema-invalid input appends only
// its event.rejected (R-6).
func (e *Engine) Submit(ctx context.Context, input contract.EventRecord) error {
	in, err := e.readReport(input)
	if errors.Is(err, errUnreadable) {
		return e.rejectUnreadable(ctx, in.ev)
	}
	if err != nil {
		return err
	}
	return e.commit(ctx, func(w *writer) error {
		_, err := w.report(ctx, in.ev, in.payload)
		return err
	})
}

// SubmitRecovery applies the start and the end of a run that was found over
// before its start was recorded, in one transaction: the run is never seen
// started with nothing left to end it, and a retry is derived from both. The two
// reports name one command attempt. An unreadable or rejected one is an error and
// writes nothing, so a corrected pair of the same attempt still applies.
func (e *Engine) SubmitRecovery(ctx context.Context, started, ended contract.EventRecord) error {
	if started.Kind != contract.EventKindStageRunStarted || ended.Kind != contract.EventKindStageRunEnded ||
		!sameAttempt(started, ended) {
		return errors.New("engine: a recovery is the start and the end of one command attempt")
	}
	first, err := e.readReport(started)
	if err != nil {
		return err
	}
	second, err := e.readReport(ended)
	if err != nil {
		return err
	}
	return e.commit(ctx, func(w *writer) error {
		for _, in := range []readInput{first, second} {
			out, err := w.report(ctx, in.ev, in.payload)
			if err != nil {
				return err
			}
			if out.rejected != nil {
				return errors.New("engine: recovery " + string(in.ev.Kind) + " rejected: " + string(*out.rejected))
			}
		}
		return nil
	})
}

func sameAttempt(a, b contract.EventRecord) bool {
	return a.CausationID != nil && b.CausationID != nil && *a.CausationID == *b.CausationID &&
		a.CausationAttempt != nil && b.CausationAttempt != nil && *a.CausationAttempt == *b.CausationAttempt &&
		a.StageRunID != nil && b.StageRunID != nil && *a.StageRunID == *b.StageRunID
}

// errUnreadable marks an input that does not read back as an event: all it can
// leave is its rejection.
var errUnreadable = errors.New("engine: unreadable input")

// readInput is a report ready to apply.
type readInput struct {
	ev      contract.EventRecord
	payload any
}

// readReport gives a report its identity and decodes it strictly. An unreadable
// one comes back as it was, with errUnreadable.
func (e *Engine) readReport(input contract.EventRecord) (readInput, error) {
	input.ID = e.newID()
	input.Seq = 1 // a placeholder for validation; the append assigns the real one
	input.IdempotencyKey = nil
	input, ok := faithful(input)
	if !ok {
		return readInput{ev: input}, errUnreadable
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return readInput{}, fmt.Errorf("engine: encode input: %w", err)
	}
	ev, err := decodeStored[contract.EventRecord]("faro/event.v1", raw)
	if err != nil {
		return readInput{ev: input}, fmt.Errorf("%w: %w", errUnreadable, err)
	}
	payload, err := reportPayload(ev)
	if err != nil {
		return readInput{}, err
	}
	ts, err := store.CanonicalTS(string(ev.Ts))
	if err != nil {
		return readInput{}, err
	}
	ev.Ts = contract.Timestamp(ts)
	return readInput{ev: ev, payload: payload}, nil
}

// reportPayload decodes the typed payload of a supported internal input.
func reportPayload(ev contract.EventRecord) (any, error) {
	raw, err := json.Marshal(ev.Payload)
	if err != nil {
		return nil, fmt.Errorf("engine: encode payload: %w", err)
	}
	var schema string
	switch ev.Kind {
	case contract.EventKindStageRunStarted:
		schema = "faro/event.v1#/$defs/payload/stage_run_started"
	case contract.EventKindStageRunEnded:
		schema = "faro/event.v1#/$defs/payload/stage_run_ended"
	case contract.EventKindCommandFinished:
		schema = "faro/event.v1#/$defs/payload/command_finished"
	case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindGateAnswered,
		contract.EventKindSwitchSet, contract.EventKindTaskClaimed, contract.EventKindStageRunAdmitted,
		contract.EventKindStageRunCapacityObserved, contract.EventKindConfigApplied, contract.EventKindAlertRaised,
		contract.EventKindAlertCleared, contract.EventKindBrokerEventImported, contract.EventKindTaskStateChanged,
		contract.EventKindStageRunCreated, contract.EventKindGateOpened, contract.EventKindGateClosed,
		contract.EventKindEventRejected:
		return nil, errors.New("engine: Submit does not accept " + string(ev.Kind))
	default:
		return nil, errors.New("engine: unknown event kind " + string(ev.Kind))
	}
	decoded, err := decode.Decode(schema, raw)
	if err != nil {
		return nil, fmt.Errorf("engine: %s: %w", schema, err)
	}
	// core.Apply takes payloads by value.
	switch p := decoded.(type) {
	case *contract.EventPayloadStageRunStarted:
		return *p, nil
	case *contract.EventPayloadStageRunEnded:
		return *p, nil
	case *contract.EventPayloadCommandFinished:
		return *p, nil
	default:
		return nil, errors.New("engine: " + schema + ": unexpected decoded type")
	}
}

func (e *Engine) rejectUnreadable(ctx context.Context, input contract.EventRecord) error {
	kind := []rune(string(input.Kind))
	if len(kind) == 0 {
		kind = []rune("unknown")
	}
	kind = kind[:min(len(kind), rejectedKindMaxRunes)]
	return e.commit(ctx, func(w *writer) error {
		ts := e.timestamp()
		if reported, err := store.CanonicalTS(string(input.Ts)); err == nil {
			ts = contract.Timestamp(reported)
		}
		ids, err := NewDerivedIDs(input.ID, ts)
		if err != nil {
			return err
		}
		// Nothing else of an unreadable input is trusted.
		in := contract.EventRecord{ID: input.ID, Ts: ts}
		rejection := rejectionOf(in, strings.ToValidUTF8(string(kind), "?"), contract.RejectReasonSchemaInvalid, ids)
		e.observe()
		_, err = w.appendDerived(ctx, []task.Derived{rejection})
		return err
	})
}

// report applies a command result inside the writer transaction. A repeat of a
// recorded one has the zero outcome.
func (w *writer) report(ctx context.Context, ev contract.EventRecord, payload any) (outcome, error) {
	var none outcome
	if ev.CausationKind == nil || *ev.CausationKind != contract.EventRecordCausationKindCommand ||
		ev.CausationID == nil || ev.CausationAttempt == nil {
		return none, errors.New("engine: " + string(ev.Kind) + " must name the command attempt it reports")
	}
	commandID, attempt := string(*ev.CausationID), int64(*ev.CausationAttempt)
	cmd, err := w.q.GetCommand(ctx, commandID)
	if errors.Is(err, sql.ErrNoRows) {
		return none, errors.New("engine: unknown command " + commandID)
	}
	if err != nil {
		return none, fmt.Errorf("engine: command %s: %w", commandID, err)
	}
	if !reportMatches(ev, payload, cmd) {
		return none, errors.New("engine: " + string(ev.Kind) + " does not match command " + commandID)
	}
	seen, err := w.q.CommandResultSeen(ctx, store.CommandResultSeenParams{
		CommandID: nullable(ev.CausationID),
		Kind:      string(ev.Kind),
		Attempt:   sql.NullInt64{Int64: attempt, Valid: true},
	})
	if err != nil {
		return none, fmt.Errorf("engine: command %s results: %w", commandID, err)
	}
	if seen {
		w.e.observe()
		return none, nil
	}
	// A rejection records the attempt as seen, so an attempt not yet claimed must not be recorded.
	if attempt > cmd.Attempts {
		return none, errors.New("engine: command " + commandID + " report names an unclaimed attempt")
	}
	apply, err := w.prepareReport(ctx, ev, payload, cmd)
	if err != nil {
		return none, err
	}
	w.e.observe()
	if attempt < cmd.Attempts {
		return w.rejectInput(ctx, ev, payload, contract.RejectReasonStaleAttempt)
	}
	return apply()
}

func reportMatches(ev contract.EventRecord, payload any, cmd store.GetCommandRow) bool {
	kind := contract.CommandKind(cmd.Kind)
	if finished, ok := payload.(contract.EventPayloadCommandFinished); ok {
		return finished.CommandID == *ev.CausationID && string(finished.Kind) == cmd.Kind &&
			(ev.StageRunID == nil || string(*ev.StageRunID) == cmd.StageRunID.String) &&
			(ev.TaskID == nil || string(*ev.TaskID) == cmd.TaskID.String)
	}
	return (kind == contract.CommandKindStartJob || kind == contract.CommandKindStopJob) &&
		ev.StageRunID != nil && string(*ev.StageRunID) == cmd.StageRunID.String &&
		ev.TaskID != nil && string(*ev.TaskID) == cmd.TaskID.String
}

// prepareReport reads the facts the owning aggregate needs and returns the apply step.
func (w *writer) prepareReport(
	ctx context.Context,
	ev contract.EventRecord,
	payload any,
	cmd store.GetCommandRow,
) (func() (outcome, error), error) {
	finished, ok := payload.(contract.EventPayloadCommandFinished)
	if !ok {
		agg, err := w.loadTask(ctx, cmd.TaskID.String)
		if err != nil {
			return nil, err
		}
		if started, ok := payload.(contract.EventPayloadStageRunStarted); ok {
			err := w.holdToReservation(ctx, &agg, contract.UUID(cmd.StageRunID.String), &started)
			if err != nil {
				return nil, err
			}
			payload = started
		}
		return func() (outcome, error) {
			if ended, ok := payload.(contract.EventPayloadStageRunEnded); ok &&
				overtaken(agg, contract.UUID(cmd.StageRunID.String), ended) {
				return outcome{}, errOvertaken
			}
			return w.applyTask(ctx, ev, payload, agg)
		}, nil
	}
	var matched *contract.CommandPayloadRunMaintenance
	if contract.CommandKind(cmd.Kind) == contract.CommandKindRunMaintenance {
		m, err := decodeStored[contract.CommandPayloadRunMaintenance](
			"faro/command.v1#/$defs/payload/run_maintenance", []byte(cmd.PayloadJson))
		if err != nil {
			return nil, err
		}
		// A result of another kind does not belong to this command: an error that
		// leaves the attempt open for the genuine report.
		if result, _ := finished.Result.(map[string]any); finished.Ok && result["kind"] != string(m.Kind) {
			return nil, errors.New("engine: command " + string(*ev.CausationID) +
				" expects a result of maintenance kind " + string(m.Kind))
		}
		matched = &m
	}
	switches, err := w.switches(ctx, activeSwitchesOnly)
	if err != nil {
		return nil, err
	}
	// The row closes before a successor is queued: one scheduled command per kind is open.
	closeCommand := func() error {
		state := "done"
		if !finished.Ok {
			state = "failed"
		}
		n, err := w.q.FinishCommand(ctx, store.FinishCommandParams{
			ID:            string(*ev.CausationID),
			Attempts:      cmd.Attempts,
			State:         state,
			Now:           string(ev.Ts),
			ResultEventID: nullable(&ev.ID),
		})
		return oneRow(n, err, "command "+string(*ev.CausationID))
	}
	return func() (outcome, error) {
		return w.applyOps(ctx, ev, finished, ops.State{Switches: switches}, matched, closeCommand)
	}, nil
}

// errOvertaken refuses a failed end that was concluded before its run's capacity
// loss committed. Nothing is written, not even a rejection, which would use up
// the command attempt: the reporter looks again and reports the loss.
var errOvertaken = errors.New("engine: the run lost its capacity, which this end does not report")

// overtaken reports a failure that a recorded capacity loss decides instead.
func overtaken(agg aggregate, run contract.UUID, ended contract.EventPayloadStageRunEnded) bool {
	if ended.State != contract.TerminalStageRunStateFailed || ended.Failure == nil ||
		ended.Failure.Class == contract.FailureClassCapacityLost {
		return false
	}
	return slices.ContainsFunc(agg.state.Runs, func(r task.Run) bool {
		cause := r.Record.StopCause
		return r.Record.ID == run && r.Record.State == contract.StageRunStateStopping &&
			cause != nil && *cause == contract.StopCauseCapacityLost
	})
}
