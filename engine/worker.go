package engine

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// EndedRuns are the runs that are over and had a start_job, oldest first.
func (e *Engine) EndedRuns(ctx context.Context) ([]contract.UUID, error) {
	var out []contract.UUID
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		ids, err := store.New(tx).EndedJobRuns(ctx)
		for _, id := range ids {
			out = append(out, contract.UUID(id))
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("engine: ended runs: %w", err)
	}
	return out, nil
}

// OpenGateOn reports an open gate on the run: its owner may still inspect the run's workspace.
func (e *Engine) OpenGateOn(ctx context.Context, run contract.UUID) (bool, error) {
	var open bool
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		var err error
		open, err = store.New(tx).HasOpenGateOnRun(ctx, string(run))
		return err
	})
	if err != nil {
		return false, fmt.Errorf("engine: open gate on run: %w", err)
	}
	return open, nil
}
