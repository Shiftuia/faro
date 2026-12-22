package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// This file holds what only the writer can decide about a worker's report of a
// stage run, from the facts of the transaction that applies it: who may move the
// run now, and what its end records.

// A report refused with one of these writes nothing, not even a rejection, which
// would use up the command attempt: the reporter looks again, or yields.
var (
	errStopOwns = errors.New("engine: the run is stopping, so only its stop completes it")
	// errOvertaken refuses what was concluded before a newer fact committed.
	errOvertaken = errors.New("engine: the run's capacity changed since the report was concluded")
	errNotQuiet  = errors.New("engine: the run's unit is not recorded quiet")
	errCharged   = errors.New("engine: the run still holds or awaits capacity")
)

// runReport is a report of a stage run with the facts that decide it.
type runReport struct {
	ev  contract.EventRecord
	agg aggregate
	run capacityRun
	// record is the run's row in agg.
	record contract.StageRunRecord
	// stop marks a report of the run's stop_job, and restarted one of a start_job
	// attempt that follows the death of the daemon that claimed the run.
	stop      bool
	restarted bool
}

// prepareRunReport reads the run's task, capacity, stop and quiescence as they
// are now, and returns the apply step of its current attempt.
func (w *writer) prepareRunReport(
	ctx context.Context,
	ev contract.EventRecord,
	payload any,
	cmd store.GetCommandRow,
) (func() (outcome, error), error) {
	agg, err := w.loadTask(ctx, cmd.TaskID.String)
	if err != nil {
		return nil, err
	}
	id := contract.UUID(cmd.StageRunID.String)
	run, err := loadCapacityRun(ctx, w.q, id)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(agg.state.Runs, func(r task.Run) bool { return r.Record.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("engine: the command of run %s names another task", id)
	}
	kind := contract.CommandKind(cmd.Kind)
	r := runReport{
		ev: ev, agg: agg, run: run,
		record:    agg.state.Runs[i].Record,
		stop:      kind == contract.CommandKindStopJob,
		restarted: kind == contract.CommandKindStartJob && cmd.Attempts > 1,
	}
	switch p := payload.(type) {
	case contract.EventPayloadStageRunStarted:
		// A report that names no reservation was read before the run had one. And
		// outside a stop, none is taken while the run's request is out with no
		// reference bound: its answer could then no longer be recorded.
		overtaken := (p.BrokerRef == nil && len(run.Ref) != 0) ||
			(!r.stop && run.Pending && len(run.Ref) == 0)
		if err := w.holdToReservation(ctx, &r.agg, run.Run, &p); err != nil {
			return nil, err
		}
		return func() (outcome, error) {
			if err := r.owned(); err != nil {
				return outcome{}, err
			}
			if overtaken {
				return outcome{}, errOvertaken
			}
			return w.applyTask(ctx, r.ev, p, r.agg)
		}, nil
	case contract.EventPayloadStageRunUnitQuiesced:
		return func() (outcome, error) { return w.applyQuiesced(ctx, r) }, nil
	case contract.EventPayloadStageRunEnded:
		return func() (outcome, error) { return w.applyEnd(ctx, r, p) }, nil
	default:
		return nil, errors.New("engine: " + string(ev.Kind) + " is not a report of a stage run")
	}
}

// owned refuses a start_job that reports a run whose stop has committed: from
// then on the stop owns the run's completion.
func (r runReport) owned() error {
	if r.record.State == contract.StageRunStateStopping && !r.stop {
		return errStopOwns
	}
	return nil
}

// applyQuiesced records, once, that a run's unit is quiet for good. Only what ends
// a run without the evidence of a unit that finished says so: the run's stop, or a
// restarted daemon. No row changes: the event is the fact.
func (w *writer) applyQuiesced(ctx context.Context, r runReport) (outcome, error) {
	if err := r.owned(); err != nil {
		return outcome{}, err
	}
	// The fact has no members, and is stored as an object whatever was decoded.
	payload := contract.EventPayloadStageRunUnitQuiesced{}
	switch r.record.State {
	case contract.StageRunStateStarting, contract.StageRunStateRunning:
		if !r.restarted {
			return w.rejectInput(ctx, r.ev, payload, contract.RejectReasonInvalidTransition)
		}
	case contract.StageRunStateStopping:
	case contract.StageRunStateWaiting, contract.StageRunStateSucceeded, contract.StageRunStateFailed,
		contract.StageRunStateStopped:
		return w.rejectInput(ctx, r.ev, payload, contract.RejectReasonStaleRun)
	default:
		return outcome{}, errors.New("engine: unknown run state " + string(r.record.State))
	}
	if r.run.Quiesced {
		return outcome{}, nil
	}
	if _, err := w.appendInput(ctx, &r.ev, payload); err != nil {
		return outcome{}, err
	}
	w.releasable = true
	return outcome{seq: r.ev.Seq}, nil
}

// applyEnd ends a run on its worker's report. A stopping run ends only once its
// unit is recorded quiet and it no longer holds or awaits capacity. Neither fact
// stands in for the other: the broker can end a reservation while the unit still
// runs. A restarted daemon likewise ends a run only once its unit is recorded
// quiet, unless it collects a success, which proves that as any completion does.
func (w *writer) applyEnd(ctx context.Context, r runReport, ended contract.EventPayloadStageRunEnded) (outcome, error) {
	if err := r.owned(); err != nil {
		return outcome{}, err
	}
	// unproven marks an end that only a success may be without a quiet unit.
	unproven := false
	switch r.record.State {
	case contract.StageRunStateStarting, contract.StageRunStateRunning:
		unproven = r.restarted && !r.run.Quiesced
		// A request answered after this end commits has no run left to record it: the
		// worker read the run before the capacity pass sent it.
		if r.record.StartedAt == nil && r.run.Unanswered() {
			return outcome{}, errCharged
		}
	case contract.StageRunStateStopping:
		if !r.run.Quiesced {
			return outcome{}, errNotQuiet
		}
		if err := givenUp(r.run); err != nil {
			return outcome{}, err
		}
		if lossUnreported(r.record, ended) {
			return outcome{}, errOvertaken
		}
	case contract.StageRunStateWaiting, contract.StageRunStateSucceeded, contract.StageRunStateFailed,
		contract.StageRunStateStopped:
		// The aggregate rejects an end of a run that takes none.
		return w.applyTask(ctx, r.ev, ended, r.agg)
	default:
		return outcome{}, errors.New("engine: unknown run state " + string(r.record.State))
	}
	chosen, err := classify(r, ended)
	if err != nil {
		return outcome{}, err
	}
	if unproven && chosen.State != contract.TerminalStageRunStateSucceeded {
		return outcome{}, errNotQuiet
	}
	w.e.noteStartFailure(r.run, chosen)
	return w.applyEndFiling(ctx, r, chosen)
}

// givenUp checks that nothing of a stopping run's reservation is still charged or
// awaited: an unanswered request may yet be granted. Without one, a run never
// observed to have a reservation has nothing recorded to give up.
func givenUp(run capacityRun) error {
	if run.Pending {
		return errCharged
	}
	if run.Capacity == nil {
		return nil
	}
	switch run.Capacity.Status {
	case contract.BrokerStatusWaiting, contract.BrokerStatusHeld:
		return errCharged
	case contract.BrokerStatusLost, contract.BrokerStatusEnded:
		return nil
	default:
		return errors.New("engine: unknown broker status " + string(run.Capacity.Status))
	}
}

// lossUnreported reports a failure that a recorded capacity loss decides instead.
func lossUnreported(record contract.StageRunRecord, ended contract.EventPayloadStageRunEnded) bool {
	return ended.State == contract.TerminalStageRunStateFailed && ended.Failure != nil &&
		ended.Failure.Class != contract.FailureClassCapacityLost &&
		record.StopCause != nil && *record.StopCause == contract.StopCauseCapacityLost
}

// classify chooses what an end records. A reported result that does not fit its
// stage counts for nothing: the run's stop as it is now decides instead.
// Without one the report stands, and the aggregate records invalid output,
// whether or not the run was restarted (X-48).
func classify(r runReport, ended contract.EventPayloadStageRunEnded) (contract.EventPayloadStageRunEnded, error) {
	if ended.State != contract.TerminalStageRunStateSucceeded || ended.Result == nil {
		return ended, nil
	}
	fits, err := task.ResultFits(r.agg.graph, r.agg.state.Gates, r.agg.state.Runs, r.record.Stage, *ended.Result)
	if err != nil || fits {
		return ended, err
	}
	out := ended
	out.Result = nil
	fail := func(class contract.FailureClass) {
		// The signature names the run: each of these is its own incident.
		sum := sha256.Sum256([]byte("engine:" + string(class) + ":" + string(r.record.ID)))
		out.State = contract.TerminalStageRunStateFailed
		detail := "the result of a stopping run does not fit its stage"
		out.Failure = &contract.EventPayloadStageRunEndedFailure{
			Class: class, Signature: contract.SHA256(hex.EncodeToString(sum[:])), Detail: &detail,
			ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{},
		}
	}
	switch cause := r.record.StopCause; {
	case cause != nil:
		switch *cause {
		case contract.StopCauseCancel, contract.StopCauseHalted, contract.StopCauseNotPlaced:
			out.State = contract.TerminalStageRunStateStopped
		case contract.StopCauseCapacityLost:
			fail(contract.FailureClassCapacityLost)
		default:
			return ended, errors.New("engine: unknown stop cause " + string(*cause))
		}
	default:
		// X-48: a restarted run's own unfit result is no different from any
		// other run's: the aggregate records invalid output, never a forced
		// daemon_restart that would discard a result its own payload produced.
		return ended, nil
	}
	return out, nil
}
