package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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
		HostID:     hostID,
		InstanceID: contract.UUID(row.InstanceID),
		Seq:        contract.Seq(row.Seq),
		HistoryGen: int(row.HistoryGen),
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
	runs := make([]contract.HostresRun, 0, len(rows))
	for _, row := range rows {
		run, err := hostresRun(ctx, q, row.ID)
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

// accepts reports whether a run may still submit or receive a grant.
func accepts(run contract.HostresRun) bool {
	starting := run.State == contract.StageRunStateStarting || run.State == contract.StageRunStateRunning
	return starting && !run.StopRequested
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
		if int(cursor.HistoryGen) != change.HistoryGen || run.LeaseID != "" || !held || (change.To != "" && !accepts(run)) {
			return nil
		}
		changed = true
		return w.setIntent(ctx, change.StageRunID, change.To, change.RequestID)
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// setIntent writes the submit intent of a run with no recorded lease; an empty
// session clears it.
func (w *writer) setIntent(ctx context.Context, runID, session contract.UUID, requestID string) error {
	arg := store.SetHostresIntentParams{ID: string(runID)}
	if session != "" {
		arg.SessionID = nullable(&session)
		arg.RequestID = nullable(&requestID)
	}
	n, err := w.q.SetHostresIntent(ctx, arg)
	return oneRow(n, err, "submit intent of run "+string(runID))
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
	return e.commit(ctx, func(w *writer) error {
		return w.observeLease(ctx, hostID, runID, observed)
	})
}

func (w *writer) observeLease(
	ctx context.Context,
	hostID string,
	runID contract.UUID,
	observed contract.EventPayloadStageRunLeaseObserved,
) error {
	revision := strconv.Itoa(observed.Lease.Rev)
	if observed.Lease.State == contract.HostresLeaseStateUnknown {
		revision = "not_found"
	}
	key := contract.IdempotencyKey("lease:" + strconv.Itoa(observed.HistoryGen) + ":" +
		string(observed.Lease.LeaseID) + ":" + revision)
	cursor, err := w.q.HostresCursor(ctx, hostID)
	if err != nil {
		return fmt.Errorf("engine: hostres cursor: %w", err)
	}
	_, found, err := w.prior(ctx, systemActor, key)
	if err != nil {
		return err
	}
	if int(cursor.HistoryGen) != observed.HistoryGen || found {
		w.e.observe()
		return nil
	}
	return w.applyRun(ctx, runID, contract.EventRecord{
		Kind: contract.EventKindStageRunLeaseObserved, IdempotencyKey: &key,
	}, observed)
}

// applyRun applies one of the engine's own inputs about a stage run to its task.
func (w *writer) applyRun(ctx context.Context, runID contract.UUID, ev contract.EventRecord, payload any) error {
	row, err := w.q.HostresRun(ctx, string(runID))
	if err != nil {
		return fmt.Errorf("engine: hostres run %s: %w", runID, err)
	}
	agg, err := w.loadTask(ctx, row.TaskID)
	if err != nil {
		return err
	}
	w.e.observe()
	taskID := contract.UUID(row.TaskID)
	ev.ID, ev.Ts, ev.Actor = w.e.newID(), w.e.timestamp(), systemActor
	ev.TaskID, ev.StageRunID = &taskID, &runID
	_, err = w.applyTask(ctx, ev, payload, agg)
	return err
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

// HandOffHostresGrant runs publish if the run still accepts the grant of this
// lease, inside the writer transaction that checked it: no cancel, history reset
// or newer lease view can commit between the check and the end of publish. It
// reports whether publish ran and succeeded.
func (e *Engine) HandOffHostresGrant(
	ctx context.Context,
	runID, leaseID, sessionID contract.UUID,
	publish func() error,
) (bool, error) {
	handed := false
	err := e.writeTx(ctx, func(db store.DBTX) error {
		run, err := hostresRun(ctx, store.New(db), string(runID))
		if err != nil {
			return err
		}
		e.observe()
		if !accepts(run) || run.Lease == nil || run.Lease.State != contract.HostresLeaseStateGranted ||
			run.LeaseID != leaseID || run.SessionID != sessionID {
			return nil
		}
		handed = true
		return publish()
	})
	return handed && err == nil, err
}

// ResetHostresHistory ends history observedGen after a rollback seen in it
// (D-132). One transaction starts the next generation, loses every lease and
// submit intent of the old one, requeueing their runs through the normal retry
// ladder, and raises hostres_history_reset. A generation already left behind
// changes nothing.
func (e *Engine) ResetHostresHistory(ctx context.Context, hostID string, observedGen int) error {
	return e.commit(ctx, func(w *writer) error {
		cursor, err := w.q.HostresCursor(ctx, hostID)
		if err != nil {
			return fmt.Errorf("engine: hostres cursor: %w", err)
		}
		e.observe()
		if int(cursor.HistoryGen) != observedGen {
			return nil
		}
		gen, now := observedGen+1, string(e.timestamp())
		n, err := w.q.ResetHostresHistory(ctx, store.ResetHostresHistoryParams{
			HostID: hostID, InstanceID: cursor.InstanceID, ExpectedGen: int64(observedGen), Now: now,
		})
		if err := oneRow(n, err, "hostres history of "+hostID); err != nil {
			return err
		}
		// Nothing of the old history is read again, so no rescan is ever due.
		n, err = w.q.MarkHostresRescanComplete(ctx, store.MarkHostresRescanCompleteParams{
			HostID: hostID, HistoryGen: int64(gen), Now: now,
		})
		if err := oneRow(n, err, "hostres history of "+hostID); err != nil {
			return err
		}
		open, err := w.q.OpenLeases(ctx)
		if err != nil {
			return fmt.Errorf("engine: open leases: %w", err)
		}
		ids, err := w.q.UnresolvedHostresRuns(ctx)
		if err != nil {
			return fmt.Errorf("engine: unresolved intents: %w", err)
		}
		for _, row := range open {
			ids = append(ids, row.ID)
		}
		for _, id := range ids {
			if err := w.loseHostresRun(ctx, hostID, id, gen); err != nil {
				return err
			}
		}
		return w.raiseAlert(ctx, contract.AlertKindHostresHistoryReset, hostID+":"+strconv.Itoa(gen))
	})
}

// loseHostresRun abandons what a run holds or awaits in the history before gen.
// A recorded lease becomes unknown, which stops a starting or running holder as
// lease_lost and ends the watch. An intent with no lease is cleared; a start
// still waiting on one never had a grant, hence no unit, and ends here as
// lease_lost. A stopping run keeps its stop, which finds nothing to release.
func (w *writer) loseHostresRun(ctx context.Context, hostID, id string, gen int) error {
	run, err := hostresRun(ctx, w.q, id)
	if err != nil {
		return err
	}
	// Nothing asks hostres about this again, so an outage about it ends here.
	if err := w.clearAlert(ctx, contract.AlertKindHostresUnreachable, id); err != nil {
		return err
	}
	if run.LeaseID != "" {
		lost := contract.HostresLease{LeaseID: run.LeaseID, SessionID: run.SessionID}
		if run.Lease != nil {
			lost = *run.Lease
		}
		lost.State = contract.HostresLeaseStateUnknown
		return w.observeLease(ctx, hostID, run.StageRunID, contract.EventPayloadStageRunLeaseObserved{
			HistoryGen: gen, Lease: lost,
		})
	}
	if err := w.setIntent(ctx, run.StageRunID, "", ""); err != nil || run.State != contract.StageRunStateStarting {
		return err
	}
	// The signature differs per loss, so repeated resets never trip the
	// same-failure breaker.
	sum := sha256.Sum256([]byte("hostres_history_reset:" + strconv.Itoa(gen) + ":" + id))
	return w.applyRun(ctx, run.StageRunID, contract.EventRecord{Kind: contract.EventKindStageRunEnded},
		contract.EventPayloadStageRunEnded{
			State: contract.TerminalStageRunStateFailed,
			Failure: &contract.EventPayloadStageRunEndedFailure{
				Class: contract.FailureClassLeaseLost, Signature: contract.SHA256(hex.EncodeToString(sum[:])),
				ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{},
			},
			Invocations: []contract.Invocation{},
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
