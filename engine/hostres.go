package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// This file is the durable side of the leases component: its reads, and its writes
// fenced against the facts it observed before it talked to hostres (D-113).

// errStaleCursor rolls back an advance whose cursor moved.
var errStaleCursor = errors.New("engine: stale hostres cursor")

// HostresCursor returns the cursor row of a host, false when there is none yet.
func (e *Engine) HostresCursor(ctx context.Context, hostID string) (contract.HostresCursor, bool, error) {
	row, err := store.New(e.db).HostresCursor(ctx, hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return contract.HostresCursor{}, false, nil
	}
	if err != nil {
		return contract.HostresCursor{}, false, fmt.Errorf("engine: hostres cursor: %w", err)
	}
	return contract.HostresCursor{
		HostID:       hostID,
		InstanceID:   contract.UUID(row.InstanceID),
		Seq:          contract.Seq(row.Seq),
		HistoryGen:   int(row.HistoryGen),
		RescanNeeded: row.RescanNeeded == 1,
	}, true, nil
}

// HostresRun returns the hostres state of one stage run.
func (e *Engine) HostresRun(ctx context.Context, runID contract.UUID) (contract.HostresRun, error) {
	return hostresRun(ctx, store.New(e.db), string(runID))
}

// HostresRunByLease returns the run that recorded a lease, false when none did.
func (e *Engine) HostresRunByLease(ctx context.Context, leaseID contract.UUID) (contract.HostresRun, bool, error) {
	q := store.New(e.db)
	id, err := q.HostresRunByLease(ctx, nullable(&leaseID))
	if errors.Is(err, sql.ErrNoRows) {
		return contract.HostresRun{}, false, nil
	}
	if err != nil {
		return contract.HostresRun{}, false, fmt.Errorf("engine: run of lease %s: %w", leaseID, err)
	}
	run, err := hostresRun(ctx, q, id)
	return run, err == nil, err
}

// OpenHostresRuns returns every run whose recorded lease is still watched.
func (e *Engine) OpenHostresRuns(ctx context.Context) ([]contract.HostresRun, error) {
	q := store.New(e.db)
	rows, err := q.OpenLeases(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: open leases: %w", err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return hostresRuns(ctx, q, ids)
}

// UnresolvedHostresRuns returns every run with a submit intent and no recorded lease.
func (e *Engine) UnresolvedHostresRuns(ctx context.Context) ([]contract.HostresRun, error) {
	q := store.New(e.db)
	ids, err := q.UnresolvedHostresRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: unresolved intents: %w", err)
	}
	return hostresRuns(ctx, q, ids)
}

func hostresRuns(ctx context.Context, q *store.Queries, ids []string) ([]contract.HostresRun, error) {
	runs := make([]contract.HostresRun, 0, len(ids))
	for _, id := range ids {
		run, err := hostresRun(ctx, q, id)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

func hostresRun(ctx context.Context, q *store.Queries, id string) (contract.HostresRun, error) {
	row, err := q.HostresRun(ctx, id)
	if err != nil {
		return contract.HostresRun{}, fmt.Errorf("engine: hostres run %s: %w", id, err)
	}
	run := contract.HostresRun{
		StageRunID:    contract.UUID(row.ID),
		State:         contract.StageRunState(row.State),
		StopRequested: row.StopRequested,
		SessionID:     contract.UUID(row.HostresSessionID.String),
		RequestID:     row.HostresRequestID.String,
		LeaseID:       contract.UUID(row.HostresLeaseID.String),
		LeaseGen:      int(row.LeaseGen.Int64),
	}
	if row.LeaseJson.Valid {
		lease, err := decodeStored[contract.HostresLease]("faro/common.v1#/$defs/hostres_lease", []byte(row.LeaseJson.String))
		if err != nil {
			return contract.HostresRun{}, err
		}
		run.Lease = &lease
	}
	if row.StartPayloadJson.Valid {
		start, err := decodeStored[contract.CommandPayloadStartJob](
			"faro/command.v1#/$defs/payload/start_job", []byte(row.StartPayloadJson.String))
		if err != nil {
			return contract.HostresRun{}, err
		}
		run.Job = &start.Job
	}
	return run, nil
}

// InitHostresCursor creates the cursor row of a host seen for the first time.
func (e *Engine) InitHostresCursor(ctx context.Context, hostID string, instance contract.UUID) error {
	return e.commit(ctx, func(w *writer) error {
		_, err := w.q.HostresCursor(ctx, hostID)
		e.observe()
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return w.q.InitHostresCursor(ctx, store.InitHostresCursorParams{
			HostID: hostID, InstanceID: string(instance), Now: string(e.timestamp()),
		})
	})
}

// SetHostresIntent persists a submit intent before it is sent, or moves or clears
// it. It reports false, writing nothing, when what the caller observed changed.
func (e *Engine) SetHostresIntent(ctx context.Context, change contract.HostresIntentChange) (bool, error) {
	changed := false
	err := e.commit(ctx, func(w *writer) error {
		cursor, err := w.q.HostresCursor(ctx, change.HostID)
		if err != nil {
			return fmt.Errorf("engine: hostres cursor: %w", err)
		}
		run, err := hostresRun(ctx, w.q, string(change.StageRunID))
		if err != nil {
			return err
		}
		e.observe()
		held := run.SessionID == change.From && (change.From == "" || run.RequestID == change.RequestID)
		accepts := (run.State == contract.StageRunStateStarting || run.State == contract.StageRunStateRunning) &&
			!run.StopRequested
		if int(cursor.HistoryGen) != change.HistoryGen || run.LeaseID != "" || !held || (change.To != "" && !accepts) {
			return nil
		}
		arg := store.SetHostresIntentParams{ID: string(change.StageRunID)}
		if change.To != "" {
			arg.SessionID = nullable(&change.To)
			arg.RequestID = nullable(&change.RequestID)
		}
		n, err := w.q.SetHostresIntent(ctx, arg)
		changed = n == 1
		return oneRow(n, err, "submit intent of run "+string(change.StageRunID))
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// ObserveHostresLease applies one fetched lease view as stage_run.lease_observed.
// A view read in another history, or already recorded, changes nothing.
func (e *Engine) ObserveHostresLease(
	ctx context.Context,
	hostID string,
	runID contract.UUID,
	observed contract.EventPayloadStageRunLeaseObserved,
) error {
	if err := validPayload[contract.EventPayloadStageRunLeaseObserved](
		"faro/event.v1#/$defs/payload/stage_run_lease_observed", observed); err != nil {
		return err
	}
	revision := strconv.Itoa(observed.Lease.Rev)
	if observed.Lease.State == contract.HostresLeaseStateUnknown {
		revision = "not_found"
	}
	key := contract.IdempotencyKey("lease:" + strconv.Itoa(observed.HistoryGen) + ":" +
		string(observed.Lease.LeaseID) + ":" + revision)
	return e.commit(ctx, func(w *writer) error {
		cursor, err := w.q.HostresCursor(ctx, hostID)
		if err != nil {
			return fmt.Errorf("engine: hostres cursor: %w", err)
		}
		_, found, err := w.prior(ctx, systemActor, key)
		if err != nil {
			return err
		}
		if int(cursor.HistoryGen) != observed.HistoryGen || found {
			e.observe()
			return nil
		}
		row, err := w.q.HostresRun(ctx, string(runID))
		if err != nil {
			return fmt.Errorf("engine: hostres run %s: %w", runID, err)
		}
		agg, err := w.loadTask(ctx, row.TaskID)
		if err != nil {
			return err
		}
		e.observe()
		taskID := contract.UUID(row.TaskID)
		_, err = w.applyTask(ctx, contract.EventRecord{
			ID: e.newID(), Ts: e.timestamp(), Kind: contract.EventKindStageRunLeaseObserved,
			TaskID: &taskID, StageRunID: &runID, Actor: systemActor, IdempotencyKey: &key,
		}, observed, agg)
		return err
	})
}

// AdvanceHostresCursor moves the cursor from what the subscriber observed to one
// event's (instance, seq). A warning or alert is imported, once per host and event
// identity, with its notification in the same transaction. It reports false,
// writing nothing, when the cursor no longer matches.
func (e *Engine) AdvanceHostresCursor(
	ctx context.Context,
	from contract.HostresCursor,
	instance contract.UUID,
	seq contract.Seq,
	imported *contract.HostresEventRef,
) (bool, error) {
	if imported != nil {
		payload := contract.EventPayloadHostresEventImported{Event: *imported}
		if err := validPayload[contract.EventPayloadHostresEventImported](
			"faro/event.v1#/$defs/payload/hostres_event_imported", payload); err != nil {
			return false, err
		}
	}
	err := e.commit(ctx, func(w *writer) error {
		e.observe()
		if err := w.moveCursor(ctx, from, instance, seq); err != nil || imported == nil {
			return err
		}
		key := contract.IdempotencyKey("hostres:" + imported.HostID + ":" + string(imported.EventID))
		if _, found, err := w.prior(ctx, systemActor, key); err != nil || found {
			return err
		}
		ev := contract.EventRecord{
			ID: e.newID(), Ts: e.timestamp(), Kind: contract.EventKindHostresEventImported,
			Actor: systemActor, IdempotencyKey: &key,
		}
		ids, err := w.appendInput(ctx, &ev, contract.EventPayloadHostresEventImported{Event: *imported})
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
	from contract.HostresCursor,
	instance contract.UUID,
	seq contract.Seq,
) error {
	// The rebind runs even for an unchanged instance: it compares what the
	// subscriber observed.
	n, err := w.q.RebindHostresInstance(ctx, store.RebindHostresInstanceParams{
		HostID: from.HostID, HistoryGen: int64(from.HistoryGen), InstanceID: string(instance),
		PreviousInstanceID: string(from.InstanceID), PreviousSeq: int64(from.Seq),
	})
	if err != nil {
		return fmt.Errorf("engine: rebind hostres cursor: %w", err)
	}
	if n != 1 {
		return errStaleCursor
	}
	n, err = w.q.AdvanceHostresCursor(ctx, store.AdvanceHostresCursorParams{
		HostID: from.HostID, HistoryGen: int64(from.HistoryGen), InstanceID: string(instance), Seq: int64(seq),
		Now: string(w.e.timestamp()),
	})
	if err != nil {
		return fmt.Errorf("engine: advance hostres cursor: %w", err)
	}
	if n != 1 {
		return errStaleCursor
	}
	return nil
}

// ResetHostresHistory starts a new history generation with a rescan due, unless
// observedGen is already behind.
func (e *Engine) ResetHostresHistory(ctx context.Context, hostID string, observedGen int) error {
	return e.commit(ctx, func(w *writer) error {
		cursor, err := w.q.HostresCursor(ctx, hostID)
		if err != nil {
			return fmt.Errorf("engine: hostres cursor: %w", err)
		}
		e.observe()
		_, err = w.q.ResetHostresHistory(ctx, store.ResetHostresHistoryParams{
			HostID: hostID, InstanceID: cursor.InstanceID, ExpectedGen: int64(observedGen), Now: string(e.timestamp()),
		})
		return err
	})
}

// CompleteHostresRescan clears the rescan obligation of one history generation.
func (e *Engine) CompleteHostresRescan(ctx context.Context, hostID string, gen int) error {
	return e.commit(ctx, func(w *writer) error {
		e.observe()
		_, err := w.q.MarkHostresRescanComplete(ctx, store.MarkHostresRescanCompleteParams{
			HostID: hostID, HistoryGen: int64(gen), Now: string(e.timestamp()),
		})
		return err
	})
}

// RetireHostresSessions passes retire those of the sessions whose secret no run
// needs. retire runs inside the writer transaction, so no new need can commit
// before the secret is gone.
func (e *Engine) RetireHostresSessions(
	ctx context.Context,
	sessions []contract.UUID,
	retire func([]contract.UUID) error,
) error {
	return e.writeTx(ctx, func(db store.DBTX) error {
		rows, err := store.New(db).ReferencedHostresSessions(ctx)
		if err != nil {
			return fmt.Errorf("engine: referenced hostres sessions: %w", err)
		}
		var free []contract.UUID
		for _, id := range sessions {
			if !slices.ContainsFunc(rows, func(r sql.NullString) bool { return r.String == string(id) }) {
				free = append(free, id)
			}
		}
		e.observe()
		if len(free) == 0 {
			return nil
		}
		return retire(free)
	})
}

// validPayload refuses an input payload the stored schema would not read back.
func validPayload[T any](schema string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("engine: encode %s: %w", schema, err)
	}
	_, err = decodeStored[T](schema, raw)
	return err
}
