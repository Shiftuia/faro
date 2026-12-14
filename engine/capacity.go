package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/store"
)

// capacityRun is a run as a capacity pass sees it.
type capacityRun struct {
	broker.Run
	started      bool
	startClaimed bool
}

// wants reports whether a first request may still be made for the run. A started
// one could never carry its answer.
func (r capacityRun) wants() bool { return r.Accepts() && !r.started }

// returnable reports whether the run's capacity may be given back, since no unit
// of it can still run on it: the run is over, or it is stopping and its unit is
// recorded quiet.
func (r capacityRun) returnable() bool {
	switch r.State {
	case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return true
	case contract.StageRunStateStopping:
		return r.Quiesced
	case contract.StageRunStateWaiting, contract.StageRunStateStarting, contract.StageRunStateRunning:
		return false
	default:
		return false
	}
}

// neverCarried reports a run that is over and never recorded a reservation: core
// takes no first observation of it, so whatever its request obtained is only given
// back, and the request settled once the broker holds nothing.
func (r capacityRun) neverCarried() bool {
	switch r.State {
	case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return !r.started && r.Capacity == nil
	case contract.StageRunStateWaiting, contract.StageRunStateStarting, contract.StageRunStateRunning,
		contract.StageRunStateStopping:
		return false
	default:
		return false
	}
}

// errUnitMayRun leaves a request unanswered whose run can neither carry the
// reservation nor give it back yet.
var errUnitMayRun = errors.New("engine: the run cannot carry the reservation, and its unit may still run")

func loadCapacityRun(ctx context.Context, q *store.Queries, runID contract.UUID) (capacityRun, error) {
	var none capacityRun
	row, err := q.BrokerRun(ctx, string(runID))
	if err != nil {
		return none, fmt.Errorf("engine: capacity of run %s: %w", runID, err)
	}
	observation, err := storedObservation(row.BrokerRef, row.BrokerStatus, row.BrokerReason,
		row.BrokerVersion, row.BrokerSettled, row.BrokerWaitedMs, row.BrokerUsage)
	if err != nil {
		return none, fmt.Errorf("engine: capacity of run %s: %w", runID, err)
	}
	run := capacityRun{
		Run: broker.Run{
			ID:            contract.UUID(row.ID),
			TaskID:        contract.UUID(row.TaskID),
			TaskSeq:       contract.Seq(row.TaskSeq),
			State:         contract.StageRunState(row.State),
			Capacity:      observation,
			Pending:       row.BrokerPending == 1,
			StopRequested: row.StopRequested,
			Quiesced:      row.Quiesced,
		},
		started:      row.StartedAt.Valid,
		startClaimed: row.StartAttempts.Int64 > 0,
	}
	if row.BrokerRef.Valid {
		ref, err := storedRef(row.BrokerRef.String)
		if err != nil {
			return none, fmt.Errorf("engine: capacity of run %s: %w", runID, err)
		}
		run.Ref = ref
	}
	if row.StartPayloadJson.Valid {
		run.RequestID = contract.UUID(row.StartCommandID.String)
		start, err := decodeHistory[contract.CommandPayloadStartJob](
			"faro/command.v1#/$defs/payload/start_job", []byte(row.StartPayloadJson.String))
		if err != nil {
			return none, err
		}
		run.Job = &start.Job
	}
	return run, nil
}

// storedRef reads a stored reference: any JSON object, kept byte for byte.
func storedRef(raw string) (contract.BrokerRef, error) {
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") || !json.Valid([]byte(raw)) {
		return nil, errors.New("engine: the stored broker reference is not a JSON object")
	}
	return contract.BrokerRef(raw), nil
}

// storedObservation rebuilds the observation of a run's capacity columns, nil
// when none was accepted.
func storedObservation(
	ref, status, reason sql.NullString,
	version sql.NullInt64,
	settled int64,
	waitedMs sql.NullInt64,
	usage sql.NullString,
) (*contract.BrokerObservation, error) {
	if !status.Valid {
		return nil, nil
	}
	kept, err := storedRef(ref.String)
	if err != nil {
		return nil, err
	}
	observation := contract.BrokerObservation{
		Ref:      kept,
		Status:   contract.BrokerStatus(status.String),
		Reason:   optional[contract.BrokerReason](reason),
		Version:  int(version.Int64),
		Settled:  settled == 1,
		WaitedMs: optionalInt[int](waitedMs),
	}
	if usage.Valid {
		if err := json.Unmarshal([]byte(usage.String), &observation.Usage); err != nil {
			return nil, fmt.Errorf("engine: stored broker usage: %w", err)
		}
	}
	if err := validObservation(observation); err != nil {
		return nil, err
	}
	return &observation, nil
}

// validObservation refuses an observation the stored schemas would not read back.
func validObservation(observation contract.BrokerObservation) error {
	return validPayload[contract.BrokerObservation]("faro/common.v1#/$defs/broker_observation", observation)
}

// observeCapacity applies one observation of a run's reservation. The reference
// it carries becomes the run's: an adapter may rewrite its own reference as the
// reservation changes, and it has just said this one is the run's.
func (w *writer) observeCapacity(
	ctx context.Context,
	run broker.Run,
	generation int,
	key contract.IdempotencyKey,
	observed contract.BrokerObservation,
) error {
	payload := contract.EventPayloadStageRunCapacityObserved{Generation: generation, Capacity: observed}
	if err := validPayload[contract.EventPayloadStageRunCapacityObserved](
		"faro/event.v1#/$defs/payload/stage_run_capacity_observed", payload); err != nil {
		return err
	}
	if declinedHost(run, observed) {
		w.e.noteHostDeclined()
	}
	return w.applyRun(ctx, run, contract.EventRecord{
		Kind: contract.EventKindStageRunCapacityObserved, IdempotencyKey: &key,
	}, payload, &observed.Ref)
}

// declinedHost reports the broker's decline of a check's grant-now request for host capacity: that request alone
// carries a wait timeout, so only it can end by one.
func declinedHost(run broker.Run, observed contract.BrokerObservation) bool {
	return run.Job != nil && run.Job.Kind == contract.StageKindCheck && run.Job.Placement != nil &&
		*run.Job.Placement == node.Host && observed.Status == contract.BrokerStatusLost &&
		observed.Reason != nil && *observed.Reason == contract.BrokerReasonTimeout
}

// applyRun applies one of the engine's own inputs about a stage run to its task.
// ref, when not nil, replaces the run's reference in the loaded aggregate; it is
// persisted only if the input changes the run's capacity.
func (w *writer) applyRun(
	ctx context.Context,
	run broker.Run,
	ev contract.EventRecord,
	payload any,
	ref *contract.BrokerRef,
) error {
	agg, err := w.loadTask(ctx, string(run.TaskID))
	if err != nil {
		return err
	}
	if ref != nil {
		for i := range agg.state.Runs {
			rec := &agg.state.Runs[i].Record
			if rec.ID != run.ID {
				continue
			}
			if rec.BrokerRef != nil {
				kept := *ref
				rec.BrokerRef = &kept
			}
			if rec.Capacity != nil {
				kept := *rec.Capacity
				kept.Ref = *ref
				rec.Capacity = &kept
			}
		}
	}
	w.e.observe()
	taskID, runID := run.TaskID, run.ID
	ev.ID, ev.Ts, ev.Actor = w.e.newID(), w.e.timestamp(), systemActor
	ev.TaskID, ev.StageRunID = &taskID, &runID
	_, err = w.applyTask(ctx, ev, payload, agg)
	return err
}

// ReconcileCapacity runs one synchronous pass of the broker port over the runs
// that need capacity or still hold some: it requests it for claimed starts,
// observes what is open, and releases it once a run is over, or once a stopping
// run's unit is recorded quiet. A failed exchange leaves its run for the next
// pass.
func (e *Engine) ReconcileCapacity(ctx context.Context) error {
	outcomes, err := e.reconcilePass(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, o := range outcomes {
		if o.err != nil {
			failures = append(failures, fmt.Errorf("engine: capacity of run %s: %w", o.runID, o.err))
		}
	}
	return errors.Join(failures...)
}

// capacityOutcome is one run's exchange with the broker during a capacity
// pass: err is nil on success, errors.Is(err, broker.ErrUnavailable) for a
// request the broker has not yet confirmed, anything else for a failure.
type capacityOutcome struct {
	runID contract.UUID
	err   error
}

// reconcilePass runs the exchange over every run that needs capacity or
// still holds some, keeping each one's outcome rather than only the fact that
// something failed: the capacity pass tells a request still unresolved,
// which is normal waiting, from a run whose exchange actually failed.
func (e *Engine) reconcilePass(ctx context.Context) ([]capacityOutcome, error) {
	if e.broker == nil {
		return nil, errors.New("engine: no broker is wired")
	}
	var ids []string
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		var err error
		ids, err = store.New(tx).BrokerWork(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("engine: capacity work: %w", err)
	}
	outcomes := make([]capacityOutcome, 0, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return outcomes, err
		}
		outcomes = append(outcomes, capacityOutcome{runID: contract.UUID(id), err: e.reconcileRun(ctx, contract.UUID(id))})
	}
	return outcomes, nil
}

func (e *Engine) reconcileRun(ctx context.Context, runID contract.UUID) error {
	var run capacityRun
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		var err error
		run, err = loadCapacityRun(ctx, store.New(tx), runID)
		return err
	})
	if err != nil || run.Job == nil {
		return err
	}
	if len(run.Ref) == 0 {
		return e.requestCapacity(ctx, run)
	}
	held := run.Capacity == nil || run.Capacity.Status == contract.BrokerStatusWaiting ||
		run.Capacity.Status == contract.BrokerStatusHeld
	ask := e.broker.Observe
	// A stopping run stays charged while its unit may still run.
	if run.returnable() && held {
		ask = e.broker.Release
	}
	observed, err := ask(ctx, runID, run.Ref)
	if errors.Is(err, broker.ErrRefused) {
		return e.recordRefusal(ctx, runID, run.Ref)
	}
	if err != nil {
		return err
	}
	_, err = e.recordCapacity(ctx, runID, run.Ref, observed)
	return err
}

// requestCapacity asks for the capacity of a run without a reference. The
// request is marked before it is sent, so an unanswered one is repeated, under
// the same identity, even once the run no longer wants it.
func (e *Engine) requestCapacity(ctx context.Context, run capacityRun) error {
	if !run.Pending {
		if !run.wants() || !run.startClaimed {
			return nil
		}
		marked, err := e.markRequest(ctx, run.ID)
		if err != nil || !marked {
			return err
		}
	}
	observed, err := e.broker.Request(ctx, broker.Request{
		RunID: run.ID, RequestID: run.RequestID, Capacity: run.Job.Capacity,
	})
	if errors.Is(err, broker.ErrRefused) {
		return e.recordRefusal(ctx, run.ID, run.Ref)
	}
	if err != nil {
		return err
	}
	// An ended, settled answer without a reference says that nothing was ever
	// held: there is no observation to record, only the mark to clear.
	nothingHeld := observed.Status == contract.BrokerStatusEnded && observed.Settled && len(observed.Ref) == 0
	if !nothingHeld {
		carried, err := e.recordCapacity(ctx, run.ID, nil, observed)
		if err != nil || carried {
			return err
		}
		// The run ended, or its unit is quiet for good: give the reservation back.
		if !observed.Settled {
			_, err := e.broker.Release(ctx, run.ID, observed.Ref)
			if err != nil && !errors.Is(err, broker.ErrRefused) {
				return err
			}
		}
	}
	return e.commit(ctx, func(w *writer) error {
		e.observe()
		_, err := w.q.SetBrokerPending(ctx, store.SetBrokerPendingParams{ID: string(run.ID)})
		return err
	})
}

// recordRefusal applies the broker's definitive refusal of a run's request,
// answered about reference asked. The broker holds nothing for the run, so a
// start still waiting on it fails as spawn_error, and no pass asks again. A run
// with an accepted observation holds a reservation, which no refusal ends.
func (e *Engine) recordRefusal(ctx context.Context, runID contract.UUID, asked contract.BrokerRef) error {
	return e.commit(ctx, func(w *writer) error {
		run, err := loadCapacityRun(ctx, w.q, runID)
		if err != nil {
			return err
		}
		e.observe()
		if run.Capacity != nil || !slices.Equal(run.Ref, asked) {
			return nil
		}
		switch run.State {
		case contract.StageRunStateStarting:
			if err := w.failRefused(ctx, run.Run); err != nil {
				return err
			}
		case contract.StageRunStateWaiting, contract.StageRunStateRunning:
			// Neither has a request that a refusal could end.
			return errors.New("engine: the broker refused a request of a " + string(run.State) + " run")
		case contract.StageRunStateStopping, contract.StageRunStateSucceeded, contract.StageRunStateFailed,
			contract.StageRunStateStopped:
			// The run ends, or ended, on its own path.
		default:
			return errors.New("engine: unknown run state " + string(run.State))
		}
		n, err := w.q.SettleRefusedRequest(ctx, string(runID))
		return oneRow(n, err, "refused request of run "+string(runID))
	})
}

// failRefused ends a start that never ran because its request was refused. Every
// refusal has one signature, so repeated ones trip the same-failure breaker.
func (w *writer) failRefused(ctx context.Context, run broker.Run) error {
	sum := sha256.Sum256([]byte("broker_request_refused"))
	return w.applyRun(ctx, run, contract.EventRecord{Kind: contract.EventKindStageRunEnded},
		contract.EventPayloadStageRunEnded{
			State: contract.TerminalStageRunStateFailed,
			Failure: &contract.EventPayloadStageRunEndedFailure{
				Class: contract.FailureClassSpawnError, Signature: contract.SHA256(hex.EncodeToString(sum[:])),
				ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{},
			},
			Invocations: []contract.Invocation{},
		}, nil)
}

// markRequest commits the intent to request capacity, if the run still wants it.
func (e *Engine) markRequest(ctx context.Context, runID contract.UUID) (bool, error) {
	marked := false
	err := e.commit(ctx, func(w *writer) error {
		run, err := loadCapacityRun(ctx, w.q, runID)
		if err != nil {
			return err
		}
		e.observe()
		if !run.wants() || len(run.Ref) != 0 {
			return nil
		}
		n, err := w.q.SetBrokerPending(ctx, store.SetBrokerPendingParams{ID: string(runID), Pending: 1})
		marked = true
		return oneRow(n, err, "request of run "+string(runID))
	})
	return marked && err == nil, err
}

// recordCapacity applies a broker's answer to the question asked about reference
// asked (empty for a first request), if that is still the run's question and the
// answer is newer. It reports false when the run can no longer carry the
// reservation at all and it may go back, and fails with errUnitMayRun while it
// may not.
func (e *Engine) recordCapacity(
	ctx context.Context,
	runID contract.UUID,
	asked contract.BrokerRef,
	observed contract.BrokerObservation,
) (bool, error) {
	if err := validObservation(observed); err != nil {
		return false, err
	}
	carried := false
	err := e.commit(ctx, func(w *writer) error {
		run, err := loadCapacityRun(ctx, w.q, runID)
		if err != nil {
			return err
		}
		if !slices.Equal(run.Ref, asked) {
			// Someone recorded a reference while this call was out.
			e.observe()
			carried = len(run.Ref) != 0
			return nil
		}
		if run.neverCarried() && observed.Status == contract.BrokerStatusEnded && observed.Settled {
			e.observe()
			carried = true
			n, err := w.q.SettleRefusedRequest(ctx, string(runID))
			return oneRow(n, err, "abandoned request of run "+string(runID))
		}
		unresolved := !run.started &&
			(run.State == contract.StageRunStateStarting || run.State == contract.StageRunStateStopping)
		if len(run.Ref) == 0 && !unresolved {
			e.observe()
			if !run.returnable() {
				return errUnitMayRun
			}
			return nil
		}
		carried = true
		if run.Capacity != nil && observed.Version <= run.Capacity.Version {
			e.observe()
			return nil
		}
		key := contract.IdempotencyKey("capacity:" + strconv.Itoa(run.Generation) + ":" + string(runID) + ":" +
			strconv.Itoa(observed.Version))
		if _, found, err := w.prior(ctx, systemActor, key); err != nil || found {
			e.observe()
			return err
		}
		return w.observeCapacity(ctx, run.Run, run.Generation, key, observed)
	})
	return carried && err == nil, err
}

// holdToReservation makes a start report answer to the run's reservation. The
// loaded run gets the current reference, observed or not, so that core refuses a
// report naming anything else; a report naming the reservation is rewritten to
// that reference.
func (w *writer) holdToReservation(
	ctx context.Context,
	agg *aggregate,
	run broker.Run,
	report *contract.EventPayloadStageRunStarted,
) error {
	if len(run.Ref) == 0 {
		return nil
	}
	current := run.Ref
	for i := range agg.state.Runs {
		if rec := &agg.state.Runs[i].Record; rec.ID == run.ID && rec.BrokerRef == nil {
			rec.BrokerRef = &current
		}
	}
	if report.BrokerRef == nil {
		return nil
	}
	named, err := w.namesReservation(ctx, run, *report.BrokerRef)
	if named {
		report.BrokerRef = &current
	}
	return err
}

// namesReservation reports whether reported is the run's current reference, or an
// earlier form of it that an observation faro adopted carried. References compare
// as JSON values, since a report is encoded anew on its way here.
func (w *writer) namesReservation(ctx context.Context, run broker.Run, reported contract.BrokerRef) (bool, error) {
	want, err := canonicalRef(reported)
	if err != nil {
		return false, err
	}
	current, err := canonicalRef(run.Ref)
	if err != nil || current == want {
		return err == nil, err
	}
	observations, err := w.q.ObservedBrokerRefs(ctx, nullable(&run.ID))
	if err != nil {
		return false, fmt.Errorf("engine: observed references of run %s: %w", run.ID, err)
	}
	var adopted store.ObservedBrokerRefsRow
	for i, o := range observations {
		// The rule core adopts by: only a higher (generation, version) replaces.
		if i > 0 && (o.Generation < adopted.Generation ||
			(o.Generation == adopted.Generation && o.Version <= adopted.Version)) {
			continue
		}
		adopted = o
		one, err := canonicalRef(contract.BrokerRef(o.BrokerRef))
		if err != nil {
			return false, err
		}
		if one == want {
			return true, nil
		}
	}
	return false, nil
}

// canonicalRef is one spelling of a reference's JSON, for comparing two.
func canonicalRef(ref contract.BrokerRef) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(ref))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return "", fmt.Errorf("engine: broker reference: %w", err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("engine: broker reference: %w", err)
	}
	return string(raw), nil
}

// validPayload refuses a document the stored schema would not read back.
func validPayload[T any](schema string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("engine: encode %s: %w", schema, err)
	}
	_, err = decodeStored[T](schema, raw)
	return err
}
