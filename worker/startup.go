package worker

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// Startup drops leftover pins, then removes the containers of runs that are not
// alive. Call it after the writer's startup and before dispatch. It leaves an
// ended run's files alone: the database is the record.
func (w *Worker) Startup(ctx context.Context) error {
	w.reconcilePins(ctx)
	if w.deps.AgentRuntime == nil {
		return nil
	}
	return w.deps.AgentRuntime.Sweep(ctx, w.containerOwned)
}

// containerOwned reports whether a named container's run is still alive:
// false for one this daemon or an earlier generation left behind, which Sweep
// then removes. A run no longer in the store is not alive; any other read
// failure fails Startup closed rather than authorize removing a container
// whose ownership it could not verify (INV-3).
func (w *Worker) containerOwned(ctx context.Context, run contract.UUID) (bool, error) {
	record, err := w.deps.State.StageRun(ctx, run)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch record.State {
	case contract.StageRunStateWaiting, contract.StageRunStateStarting,
		contract.StageRunStateRunning, contract.StageRunStateStopping:
		return true, nil
	case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return false, nil
	default:
		return false, errors.New("worker: unknown run state " + string(record.State))
	}
}
