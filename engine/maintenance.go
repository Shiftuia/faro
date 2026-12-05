package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// maintenanceCommandSchema is the schema of GET /v1/maintenance/{id} and the
// answer of POST /v1/maintenance.
const maintenanceCommandSchema = "faro.api.v1.maintenance_command"

// logMaintenanceTrigger records the actor of an operator's trigger: no event
// does, since the request carries no idempotency key of its own.
func logMaintenanceTrigger(ctx context.Context, actor contract.Actor, kind contract.MaintenanceKind, commandID contract.UUID) {
	slog.InfoContext(ctx, "maintenance_requested",
		"actor_kind", actor.Kind, "actor_id", actor.ID, "kind", kind, "command_id", commandID)
}

// RequestMaintenance queues one run_maintenance command of kind, triggered by
// an operator, inside one writer transaction, or returns the open (pending or
// dispatched) one of that kind an operator already queued: two concurrent
// triggers still settle on one command. created_at comes from the engine
// clock and not_before is left NULL; no event records the trigger, so actor
// is only logged.
func (e *Engine) RequestMaintenance(
	ctx context.Context,
	actor contract.Actor,
	kind contract.MaintenanceKind,
) (contract.MaintenanceCommand, bool, error) {
	var doc contract.MaintenanceCommand
	reused := false
	err := e.commit(ctx, func(w *writer) error {
		open, err := w.q.OpenOperatorMaintenanceCommand(ctx, string(kind))
		found := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("engine: open maintenance command: %w", err)
		}
		w.e.observe()
		if found {
			reused = true
			doc = contract.MaintenanceCommand{
				Schema: maintenanceCommandSchema, CommandID: contract.UUID(open.ID), Kind: kind,
				State: contract.MaintenanceCommandState(open.State), CreatedAt: contract.Timestamp(open.CreatedAt),
			}
			return nil
		}
		causeID, err := w.q.LatestConfigAppliedEventID(ctx)
		if err != nil {
			return fmt.Errorf("engine: latest config.applied: %w", err)
		}
		id, now := e.newID(), e.timestamp()
		record := contract.CommandRecord{
			Schema: "faro.command.v1", ID: id, Kind: contract.CommandKindRunMaintenance,
			CreatedAt: now, CausedByEvent: contract.UUID(causeID),
		}
		payload := contract.CommandPayloadRunMaintenance{Kind: kind, Trigger: contract.CommandPayloadRunMaintenanceTriggerOperator}
		if err := w.insertCommand(ctx, record, payload); err != nil {
			return err
		}
		logMaintenanceTrigger(ctx, actor, kind, id)
		doc = contract.MaintenanceCommand{
			Schema: maintenanceCommandSchema, CommandID: id, Kind: kind,
			State: contract.MaintenanceCommandStatePending, CreatedAt: now,
		}
		return nil
	})
	if err != nil {
		return contract.MaintenanceCommand{}, false, err
	}
	return doc, reused, nil
}

// BeginCacheTrim takes the writer's turn and reports whether no stage run is active, checked
// atomically with every stage-run admission (run-isolation: "GC bounds the module caches"): once
// true, the scheduler admits no waiting execute or check run until EndCacheTrim.
func (e *Engine) BeginCacheTrim(ctx context.Context) (bool, error) {
	exclusive := false
	err := e.writeTx(ctx, func(db store.DBTX) error {
		active, err := store.New(db).ActiveStageRunCount(ctx)
		if err != nil {
			return fmt.Errorf("engine: active stage runs: %w", err)
		}
		if active == 0 {
			e.cacheTrim.Store(true)
			exclusive = true
		}
		return nil
	})
	return exclusive, err
}

// EndCacheTrim ends the window BeginCacheTrim opened and wakes the scheduler, so a run it deferred
// is reconsidered at once rather than at the next unrelated commit.
func (e *Engine) EndCacheTrim() {
	e.cacheTrim.Store(false)
	signal(e.wake)
}

// MaintenanceCommandRead reads one run_maintenance command for GET
// /v1/maintenance/{id}: its envelope and the command.finished payload that
// closed it, if any. It reports false for an id that names no run_maintenance
// command, so an id of another kind is not_found like an unknown one.
func MaintenanceCommandRead(ctx context.Context, db *sql.DB, id contract.UUID) (contract.MaintenanceCommand, bool, error) {
	var doc contract.MaintenanceCommand
	found := false
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		row, err := store.New(tx).MaintenanceCommand(ctx, string(id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		doc = contract.MaintenanceCommand{
			Schema: maintenanceCommandSchema, CommandID: id, Kind: contract.MaintenanceKind(row.Kind),
			State: contract.MaintenanceCommandState(row.State), CreatedAt: contract.Timestamp(row.CreatedAt),
		}
		if row.FinishedPayloadJson.Valid {
			finished, err := decodeStored[contract.EventPayloadCommandFinished](
				"faro/event.v1#/$defs/payload/command_finished", []byte(row.FinishedPayloadJson.String))
			if err != nil {
				return err
			}
			doc.Finished = &finished
		}
		return nil
	})
	if err != nil {
		return contract.MaintenanceCommand{}, false, fmt.Errorf("engine: maintenance command %s: %w", id, err)
	}
	return doc, found, nil
}
