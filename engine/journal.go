package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// This file is the durable side of a broker adapter: its reads, and its writes,
// each handing the adapter the facts of the transaction that applies them.

var _ broker.Journal = (*Engine)(nil)

// errStaleCursor rolls back an advance whose cursor moved.
var errStaleCursor = errors.New("engine: stale broker cursor")

// BrokerCursor returns the cursor row of a host, false when there is none yet.
func (e *Engine) BrokerCursor(ctx context.Context, hostID string) (broker.Cursor, bool, error) {
	row, err := store.New(e.db).BrokerCursor(ctx, hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return broker.Cursor{}, false, nil
	}
	if err != nil {
		return broker.Cursor{}, false, fmt.Errorf("engine: broker cursor: %w", err)
	}
	return broker.Cursor{
		HostID:     hostID,
		InstanceID: contract.UUID(row.InstanceID),
		Seq:        contract.Seq(row.Seq),
		Generation: int(row.HistoryGen),
	}, true, nil
}

// InitBrokerCursor creates the cursor row of a host seen for the first time,
// seeded at seq (default zero). An existing row is left exactly as it was.
func (e *Engine) InitBrokerCursor(ctx context.Context, hostID string, instance contract.UUID, seq ...contract.Seq) error {
	var at contract.Seq
	if len(seq) > 0 {
		at = seq[0]
	}
	return e.commit(ctx, func(w *writer) error {
		_, err := w.q.BrokerCursor(ctx, hostID)
		e.observe()
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return w.q.InitBrokerCursor(ctx, store.InitBrokerCursorParams{
			HostID: hostID, InstanceID: string(instance), Seq: int64(at), Now: string(e.timestamp()),
		})
	})
}

// BrokerRun returns the capacity state of one stage run.
func (e *Engine) BrokerRun(ctx context.Context, runID contract.UUID) (broker.Run, error) {
	var run capacityRun
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		var err error
		run, err = loadCapacityRun(ctx, store.New(tx), runID)
		return err
	})
	return run.Run, err
}

// OpenBrokerRuns returns every run with a reference that may still change.
func (e *Engine) OpenBrokerRuns(ctx context.Context) ([]broker.Run, error) {
	var runs []broker.Run
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		var err error
		runs, err = openRuns(ctx, store.New(tx))
		return err
	})
	return runs, err
}

func openRuns(ctx context.Context, q *store.Queries) ([]broker.Run, error) {
	ids, err := q.OpenBrokerRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: open broker runs: %w", err)
	}
	runs := make([]broker.Run, 0, len(ids))
	for _, id := range ids {
		run, err := loadCapacityRun(ctx, q, contract.UUID(id))
		if err != nil {
			return nil, err
		}
		runs = append(runs, run.Run)
	}
	return runs, nil
}

// RetainedBrokerRuns returns the ref-only record of every run with a reference
// recorded in generation, open or settled, without loading full broker.Run
// state or decoding any stored observation or start job (ADR 0031).
func (e *Engine) RetainedBrokerRuns(ctx context.Context, generation int) ([]broker.RetainedRef, error) {
	var refs []broker.RetainedRef
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		rows, err := store.New(tx).RetainedBrokerRuns(ctx, int64(generation))
		if err != nil {
			return fmt.Errorf("engine: retained broker runs: %w", err)
		}
		refs = make([]broker.RetainedRef, 0, len(rows))
		for _, row := range rows {
			ref, err := storedRef(row.BrokerRef.String)
			if err != nil {
				return fmt.Errorf("engine: retained broker runs: %w", err)
			}
			refs = append(refs, broker.RetainedRef{StageRunID: contract.UUID(row.ID), Ref: ref})
		}
		return nil
	})
	return refs, err
}

// SetBrokerRef binds, moves or clears the reference of a run without an accepted
// observation. It reports false, writing nothing, when the history moved, the
// run has an observation, or change declines.
func (e *Engine) SetBrokerRef(
	ctx context.Context,
	hostID string,
	generation int,
	runID contract.UUID,
	change func(broker.Run) (contract.BrokerRef, bool),
) (bool, error) {
	changed := false
	err := e.commit(ctx, func(w *writer) error {
		cursor, err := w.q.BrokerCursor(ctx, hostID)
		if err != nil {
			return fmt.Errorf("engine: broker cursor: %w", err)
		}
		run, err := loadCapacityRun(ctx, w.q, runID)
		if err != nil {
			return err
		}
		e.observe()
		if int(cursor.HistoryGen) != generation || run.Capacity != nil {
			return nil
		}
		ref, ok := change(run.Run)
		if !ok {
			return nil
		}
		changed = true
		return w.swapRef(ctx, run.Run, ref)
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// swapRef replaces the reference read in this transaction; an empty one clears it.
func (w *writer) swapRef(ctx context.Context, run broker.Run, ref contract.BrokerRef) error {
	arg := store.SwapBrokerRefParams{ID: string(run.ID), BrokerRef: nullableRef(ref), Previous: nullableRef(run.Ref)}
	n, err := w.q.SwapBrokerRef(ctx, arg)
	return oneRow(n, err, "broker reference of run "+string(run.ID))
}

// ObserveCapacity applies the observation report returns as
// stage_run.capacity_observed. One read in another history, or already recorded
// under key, changes nothing.
func (e *Engine) ObserveCapacity(
	ctx context.Context,
	hostID string,
	generation int,
	runID contract.UUID,
	key contract.IdempotencyKey,
	report func(broker.Run) (broker.Observation, bool, error),
) error {
	return e.commit(ctx, func(w *writer) error {
		cursor, err := w.q.BrokerCursor(ctx, hostID)
		if err != nil {
			return fmt.Errorf("engine: broker cursor: %w", err)
		}
		_, found, err := w.prior(ctx, systemActor, key)
		if err != nil {
			return err
		}
		if int(cursor.HistoryGen) != generation || found {
			e.observe()
			return nil
		}
		run, err := loadCapacityRun(ctx, w.q, runID)
		if err != nil {
			return err
		}
		observed, ok, err := report(run.Run)
		if err != nil || !ok {
			e.observe()
			return err
		}
		return w.observeCapacity(ctx, run.Run, generation, key, observed)
	})
}

// AdvanceBrokerCursor moves the cursor from what the subscriber observed to one
// event's (instance, seq). A warning or alert is imported, once per host and event
// identity, with its notification in the same transaction. It reports false,
// writing nothing, when the cursor no longer matches.
func (e *Engine) AdvanceBrokerCursor(
	ctx context.Context,
	from broker.Cursor,
	instance contract.UUID,
	seq contract.Seq,
	imported *contract.BrokerEventRef,
) (bool, error) {
	if imported != nil {
		payload := contract.EventPayloadBrokerEventImported{Event: *imported}
		if err := validPayload[contract.EventPayloadBrokerEventImported](
			"faro/event.v1#/$defs/payload/broker_event_imported", payload); err != nil {
			return false, err
		}
	}
	err := e.commit(ctx, func(w *writer) error {
		e.observe()
		if err := w.moveCursor(ctx, from, instance, seq); err != nil || imported == nil {
			return err
		}
		key := contract.IdempotencyKey("broker:" + imported.HostID + ":" + string(imported.EventID))
		if _, found, err := w.prior(ctx, systemActor, key); err != nil || found {
			return err
		}
		ev := contract.EventRecord{
			ID: e.newID(), Ts: e.timestamp(), Kind: contract.EventKindBrokerEventImported,
			Actor: systemActor, IdempotencyKey: &key,
		}
		ids, err := w.appendInput(ctx, &ev, contract.EventPayloadBrokerEventImported{Event: *imported})
		if err != nil {
			return err
		}
		return w.appendCommands(ctx, ev, nil, nil, ids)
	})
	if errors.Is(err, errStaleCursor) {
		return false, nil
	}
	return err == nil, err
}

func (w *writer) moveCursor(
	ctx context.Context,
	from broker.Cursor,
	instance contract.UUID,
	seq contract.Seq,
) error {
	// The rebind runs even for an unchanged instance: it compares what the
	// subscriber observed.
	n, err := w.q.RebindBrokerInstance(ctx, store.RebindBrokerInstanceParams{
		HostID: from.HostID, HistoryGen: int64(from.Generation), InstanceID: string(instance),
		PreviousInstanceID: string(from.InstanceID), PreviousSeq: int64(from.Seq),
	})
	if err != nil {
		return fmt.Errorf("engine: rebind broker cursor: %w", err)
	}
	if n != 1 {
		return errStaleCursor
	}
	n, err = w.q.AdvanceBrokerCursor(ctx, store.AdvanceBrokerCursorParams{
		HostID: from.HostID, HistoryGen: int64(from.Generation), InstanceID: string(instance), Seq: int64(seq),
		Now: string(w.e.timestamp()),
	})
	if err != nil {
		return fmt.Errorf("engine: advance broker cursor: %w", err)
	}
	if n != 1 {
		return errStaleCursor
	}
	return nil
}

// ConfirmCapacity runs publish if accepted holds for the run, inside the writer
// transaction that read it: no cancel, history reset or newer observation can
// commit between the check and the end of publish. It reports whether publish
// ran and succeeded.
func (e *Engine) ConfirmCapacity(
	ctx context.Context,
	runID contract.UUID,
	accepted func(broker.Run) bool,
	publish func() error,
) (bool, error) {
	confirmed := false
	err := e.writeTx(ctx, func(db store.DBTX) error {
		run, err := loadCapacityRun(ctx, store.New(db), runID)
		if err != nil {
			return err
		}
		e.observe()
		if !accepted(run.Run) {
			return nil
		}
		confirmed = true
		return publish()
	})
	return confirmed && err == nil, err
}

// ResetBrokerHistory ends history observed of a host after a rollback seen in it.
// One transaction starts the next generation, settles every open run as lose
// says, requeueing their runs through the normal retry ladder, and raises
// broker_history_reset. A generation already left behind changes nothing.
func (e *Engine) ResetBrokerHistory(
	ctx context.Context,
	hostID string,
	observed int,
	lose func(broker.Run) (broker.Loss, bool, error),
) error {
	return e.commit(ctx, func(w *writer) error {
		cursor, err := w.q.BrokerCursor(ctx, hostID)
		if err != nil {
			return fmt.Errorf("engine: broker cursor: %w", err)
		}
		e.observe()
		if int(cursor.HistoryGen) != observed {
			return nil
		}
		gen, now := observed+1, string(e.timestamp())
		n, err := w.q.ResetBrokerHistory(ctx, store.ResetBrokerHistoryParams{
			HostID: hostID, InstanceID: cursor.InstanceID, ExpectedGen: int64(observed), Now: now,
		})
		if err := oneRow(n, err, "broker history of "+hostID); err != nil {
			return err
		}
		// Nothing of the old history is read again, so no rescan is ever due.
		n, err = w.q.MarkBrokerRescanComplete(ctx, store.MarkBrokerRescanCompleteParams{
			HostID: hostID, HistoryGen: int64(gen), Now: now,
		})
		if err := oneRow(n, err, "broker history of "+hostID); err != nil {
			return err
		}
		open, err := openRuns(ctx, w.q)
		if err != nil {
			return err
		}
		for _, run := range open {
			loss, affected, err := lose(run)
			if err != nil {
				return err
			}
			if !affected {
				continue
			}
			if err := w.loseRun(ctx, run, gen, loss); err != nil {
				return err
			}
		}
		return w.raiseAlert(ctx, contract.AlertKindBrokerHistoryReset, hostID+":"+strconv.Itoa(gen))
	})
}

// loseRun settles what a run holds or awaits in the history before gen. A
// reported loss stops a starting or running holder as capacity_lost and ends the
// watch. A request that was never observed is abandoned: a start still waiting on
// it never held capacity, hence has no unit, and ends here as capacity_lost. A
// stopping run keeps its stop, which finds nothing to release.
func (w *writer) loseRun(ctx context.Context, run broker.Run, gen int, loss broker.Loss) error {
	// Nothing asks the broker about this again, so an outage about it ends here.
	if err := w.clearAlert(ctx, contract.AlertKindBrokerUnreachable, string(run.ID)); err != nil {
		return err
	}
	if loss.Report != nil {
		_, found, err := w.prior(ctx, systemActor, loss.Key)
		if err != nil || found {
			return err
		}
		return w.observeCapacity(ctx, run, gen, loss.Key, *loss.Report)
	}
	if err := w.swapRef(ctx, run, nil); err != nil {
		return err
	}
	n, err := w.q.SetBrokerPending(ctx, store.SetBrokerPendingParams{ID: string(run.ID)})
	if err := oneRow(n, err, "request of run "+string(run.ID)); err != nil {
		return err
	}
	if run.State != contract.StageRunStateStarting {
		return nil
	}
	// The signature differs per loss, so repeated resets never trip the
	// same-failure breaker.
	sum := sha256.Sum256([]byte("broker_history_reset:" + strconv.Itoa(gen) + ":" + string(run.ID)))
	return w.applyRun(ctx, run, contract.EventRecord{Kind: contract.EventKindStageRunEnded},
		contract.EventPayloadStageRunEnded{
			State: contract.TerminalStageRunStateFailed,
			Failure: &contract.EventPayloadStageRunEndedFailure{
				Class: contract.FailureClassCapacityLost, Signature: contract.SHA256(hex.EncodeToString(sum[:])),
				ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{},
			},
			Invocations: []contract.Invocation{},
		}, nil)
}

// HoldOpenBrokerRuns passes use the open runs. use runs inside the writer
// transaction, so no new dependency can commit before it returns.
func (e *Engine) HoldOpenBrokerRuns(ctx context.Context, use func([]broker.Run) error) error {
	return e.writeTx(ctx, func(db store.DBTX) error {
		runs, err := openRuns(ctx, store.New(db))
		if err != nil {
			return err
		}
		e.observe()
		return use(runs)
	})
}
