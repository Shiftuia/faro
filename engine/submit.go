package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

const rejectedKindMaxRunes = 64

// Submit applies one internal input: a worker's stage_run.started,
// stage_run.unit_quiesced or stage_run.ended, or a command.finished. The writer
// assigns its identity and seq and Submit returns once the outcome is committed; a
// persisted domain rejection completes the submission. A repeat of an applied
// (command, kind, attempt) changes nothing, and a repeat of a rejected run report
// is an error, since nothing of it was applied. A report that does not belong to
// the command it names is an error and writes nothing, and so is a run report that
// the facts at commit no longer allow: its reporter looks again, or yields to the
// run's stop. An unknown or schema-invalid input appends only its event.rejected.
func (e *Engine) Submit(ctx context.Context, input contract.EventRecord) error {
	in, err := e.readReport(ctx, input)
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

// SubmitCompletion applies the end of a run together with the start it still
// owes, each as Submit applies it, in one transaction: a run that ends before its
// start is recorded commits both or neither. A start that is rejected leaves only
// its rejection. An end that is rejected is an error and writes nothing, so its
// command attempt stays open for another end. Both reports must come from one
// command attempt.
func (e *Engine) SubmitCompletion(ctx context.Context, started, ended contract.EventRecord) error {
	if started.Kind != contract.EventKindStageRunStarted || ended.Kind != contract.EventKindStageRunEnded ||
		!samePresent(started.StageRunID, ended.StageRunID) ||
		!samePresent(started.CausationID, ended.CausationID) ||
		!samePresent(started.CausationAttempt, ended.CausationAttempt) {
		return errors.New("engine: a completion is a start and an end of one command attempt")
	}
	reports := []contract.EventRecord{started, ended}
	read := make([]readInput, len(reports))
	for i, report := range reports {
		in, err := e.readReport(ctx, report)
		if errors.Is(err, errUnreadable) {
			return e.rejectUnreadable(ctx, in.ev)
		}
		if err != nil {
			return err
		}
		read[i] = in
	}
	return e.commit(ctx, func(w *writer) error {
		start, err := w.report(ctx, read[0].ev, read[0].payload)
		if err != nil || start.rejected != nil {
			return err
		}
		end, err := w.report(ctx, read[1].ev, read[1].payload)
		if err == nil && end.rejected != nil {
			// The error takes the start back with it.
			err = errors.New("engine: the end of a completion was rejected: " + string(*end.rejected))
		}
		return err
	})
}

// samePresent reports two members that are both there and equal.
func samePresent[T comparable](a, b *T) bool { return a != nil && b != nil && *a == *b }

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
func (e *Engine) readReport(ctx context.Context, input contract.EventRecord) (readInput, error) {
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
	registered, err := e.vocabularyRegistered(ctx, payload)
	if err != nil {
		return readInput{}, err
	}
	if !registered {
		return readInput{ev: input}, errUnreadable
	}
	ts, err := store.CanonicalTS(string(ev.Ts))
	if err != nil {
		return readInput{}, err
	}
	ev.Ts = contract.Timestamp(ts)
	return readInput{ev: ev, payload: payload}, nil
}

// vocabularyRegistered reports whether a stage_run.ended report's failure
// class and result routing key (for its schema) are registered: a decoded
// end report naming neither is schema-invalid exactly as a decode failure
// is, before the vocabulary ever opens (INV-3).
func (e *Engine) vocabularyRegistered(ctx context.Context, payload any) (bool, error) {
	ended, ok := payload.(contract.EventPayloadStageRunEnded)
	if !ok {
		return true, nil
	}
	q := store.New(e.db)
	if ended.Failure != nil {
		ok, err := q.FailureClassRegistered(ctx, string(ended.Failure.Class))
		if err != nil {
			return false, fmt.Errorf("engine: failure class %s: %w", ended.Failure.Class, err)
		}
		if !ok {
			return false, nil
		}
	}
	if ended.Result != nil {
		ok, err := q.ResultRoutingKeyRegistered(ctx, store.ResultRoutingKeyRegisteredParams{
			SchemaID: string(ended.Result.Schema), Key: string(ended.Result.RoutingKey),
		})
		if err != nil {
			return false, fmt.Errorf("engine: routing key %s of %s: %w", ended.Result.RoutingKey, ended.Result.Schema, err)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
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
	case contract.EventKindStageRunUnitQuiesced:
		schema = "faro/event.v1#/$defs/payload/stage_run_unit_quiesced"
	case contract.EventKindStageRunEnded:
		schema = "faro/event.v1#/$defs/payload/stage_run_ended"
	case contract.EventKindCommandFinished:
		schema = "faro/event.v1#/$defs/payload/command_finished"
	case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindGateAnswered,
		contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet, contract.EventKindTaskArchived,
		contract.EventKindSwitchSet, contract.EventKindTaskClaimed, contract.EventKindStageRunAdmitted,
		contract.EventKindStageRunCapacityObserved, contract.EventKindConfigApplied, contract.EventKindAlertRaised,
		contract.EventKindAlertCleared, contract.EventKindBrokerEventImported, contract.EventKindDigestComposed, contract.EventKindQuotaProbed, contract.EventKindTaskStateChanged,
		contract.EventKindStageRunCreated, contract.EventKindGateOpened, contract.EventKindGateClosed,
		contract.EventKindEventRejected, contract.EventKindStageRunBatched:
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
	case *contract.EventPayloadStageRunUnitQuiesced:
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
	rejected, err := w.q.CommandResult(ctx, store.CommandResultParams{
		CommandID: nullable(ev.CausationID),
		Kind:      string(ev.Kind),
		Attempt:   sql.NullInt64{Int64: attempt, Valid: true},
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return none, fmt.Errorf("engine: command %s results: %w", commandID, err)
	default:
		w.e.observe()
		// Only an applied report proves its transition. A refused result of an
		// operational command is complete as it is.
		if rejected && ev.Kind != contract.EventKindCommandFinished {
			return none, errors.New("engine: " + string(ev.Kind) + " of command " + commandID +
				" was rejected for this attempt, so nothing of it is applied")
		}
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

// prepareReport reads the facts that decide a report and returns the apply step.
func (w *writer) prepareReport(
	ctx context.Context,
	ev contract.EventRecord,
	payload any,
	cmd store.GetCommandRow,
) (func() (outcome, error), error) {
	finished, ok := payload.(contract.EventPayloadCommandFinished)
	if !ok {
		return w.prepareRunReport(ctx, ev, payload, cmd)
	}
	var matched any
	var notification *contract.CommandPayloadSendNotification
	switch {
	case contract.CommandKind(cmd.Kind) == contract.CommandKindRunMaintenance:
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
	case contract.CommandKind(cmd.Kind) == contract.CommandKindSendNotification:
		m, err := decodeStored[contract.CommandPayloadSendNotification](
			"faro/command.v1#/$defs/payload/send_notification", []byte(cmd.PayloadJson))
		if err != nil {
			return nil, err
		}
		matched, notification = &m, &m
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
		out, err := w.applyOps(ctx, ev, finished, ops.State{Switches: switches}, matched, closeCommand)
		if err != nil || out.rejected != nil || notification == nil {
			return out, err
		}
		if alertErr := w.reportNotificationHealth(ctx, finished, *notification); alertErr != nil {
			return outcome{}, alertErr
		}
		return out, nil
	}, nil
}

// reportNotificationHealth raises or clears notification_failed for the
// target in the same transaction as the command.finished it follows: a third
// failure in a row or a refusal raises it, and the next sent message clears it.
func (w *writer) reportNotificationHealth(
	ctx context.Context,
	finished contract.EventPayloadCommandFinished,
	notification contract.CommandPayloadSendNotification,
) error {
	if finished.Ok {
		return w.clearAlert(ctx, contract.AlertKindNotificationFailed, notification.Target)
	}
	refused := finished.Error.Code == contract.EventPayloadCommandFinishedErrorCodeRejected
	if refused || notification.FailedSends+1 >= 3 {
		return w.raiseAlert(ctx, contract.AlertKindNotificationFailed, notification.Target, nil)
	}
	return nil
}
