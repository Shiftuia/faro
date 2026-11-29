package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// capacityRun is a run as a capacity pass sees it.
type capacityRun struct {
	broker.Run
	// pending marks a request that was sent and is not answered yet.
	pending      bool
	started      bool
	startClaimed bool
	stopClaimed  bool
}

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
			Generation:    int(row.BrokerGeneration.Int64),
			StopRequested: row.StopRequested,
		},
		pending:      row.BrokerPending == 1,
		started:      row.StartedAt.Valid,
		startClaimed: row.StartAttempts.Int64 > 0,
		stopClaimed:  row.StopClaimed,
	}
	if row.BrokerRef.Valid {
		ref, err := storedRef(row.BrokerRef.String)
		if err != nil {
			return none, fmt.Errorf("engine: capacity of run %s: %w", runID, err)
		}
		run.Ref = ref
	}
	if row.StartPayloadJson.Valid {
		start, err := decodeStored[contract.CommandPayloadStartJob](
			"faro/command.v1#/$defs/payload/start_job", []byte(row.StartPayloadJson.String))
		if err != nil {
			return none, err
		}
		run.Job = &start.Job
		run.RequestID = contract.UUID(row.StartCommandID.String)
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
	return w.applyRun(ctx, run, contract.EventRecord{
		Kind: contract.EventKindStageRunCapacityObserved, IdempotencyKey: &key,
	}, payload, &observed.Ref)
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
// observes what is open, and releases it once a run is over or its stop is
// claimed. A failed exchange leaves its run for the next pass.
func (e *Engine) ReconcileCapacity(ctx context.Context) error {
	if e.broker == nil {
		return errors.New("engine: no broker is wired")
	}
	var ids []string
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		var err error
		ids, err = store.New(tx).BrokerWork(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("engine: capacity work: %w", err)
	}
	var failures []error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := e.reconcileRun(ctx, contract.UUID(id)); err != nil {
			failures = append(failures, fmt.Errorf("engine: capacity of run %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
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
	over := run.State != contract.StageRunStateWaiting && run.State != contract.StageRunStateStarting &&
		run.State != contract.StageRunStateRunning && run.State != contract.StageRunStateStopping
	settling := over || (run.State == contract.StageRunStateStopping && run.stopClaimed)
	held := run.Capacity == nil || run.Capacity.Status == contract.BrokerStatusWaiting ||
		run.Capacity.Status == contract.BrokerStatusHeld
	ask := e.broker.Observe
	if settling && held {
		ask = e.broker.Release
	}
	observed, err := ask(ctx, runID, run.Ref)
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
	if !run.pending {
		if !run.Accepts() || !run.startClaimed {
			return nil
		}
		marked, err := e.markRequest(ctx, run.ID)
		if err != nil || !marked {
			return err
		}
	}
	observed, err := e.broker.Request(ctx, broker.Request{
		RunID: run.ID, RequestID: run.RequestID, Profile: run.Job.ResourceProfile,
	})
	if err != nil {
		return err
	}
	carried, err := e.recordCapacity(ctx, run.ID, nil, observed)
	if err != nil || carried {
		return err
	}
	// The run ended before the answer: give the reservation back.
	if !observed.Settled {
		if _, err := e.broker.Release(ctx, run.ID, observed.Ref); err != nil {
			return err
		}
	}
	return e.commit(ctx, func(w *writer) error {
		e.observe()
		_, err := w.q.SetBrokerPending(ctx, store.SetBrokerPendingParams{ID: string(run.ID)})
		return err
	})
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
		if !run.Accepts() || len(run.Ref) != 0 {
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
// reservation at all.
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
		unresolved := !run.started &&
			(run.State == contract.StageRunStateStarting || run.State == contract.StageRunStateStopping)
		if len(run.Ref) == 0 && !unresolved {
			e.observe()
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

// reportedRef is the reference a start report is applied with. A report naming
// the run's reservation under an earlier form of its reference, or the same JSON
// written differently, names the current one.
func (w *writer) reportedRef(
	ctx context.Context,
	runID contract.UUID,
	reported contract.BrokerRef,
) (contract.BrokerRef, error) {
	run, err := loadCapacityRun(ctx, w.q, runID)
	if err != nil || len(run.Ref) == 0 {
		return reported, err
	}
	want, err := canonicalRef(reported)
	if err != nil {
		return nil, err
	}
	current, err := canonicalRef(run.Ref)
	if err != nil || current == want {
		return run.Ref, err
	}
	if run.Capacity == nil {
		return reported, nil
	}
	earlier, err := w.q.ObservedBrokerRefs(ctx, nullable(&runID))
	if err != nil {
		return nil, fmt.Errorf("engine: observed references of run %s: %w", runID, err)
	}
	for _, raw := range earlier {
		one, err := canonicalRef(contract.BrokerRef(raw))
		if err != nil {
			return nil, err
		}
		if one == want {
			return run.Ref, nil
		}
	}
	return reported, nil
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
