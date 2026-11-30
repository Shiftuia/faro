package engine

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// NothingPrepared records the worker's word that a stopping run has nothing
// prepared and never will, so no start report precedes its release.
func (e *Engine) NothingPrepared(_ context.Context, run contract.UUID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.unprepared[run] {
		e.unprepared[run] = true
		signal(e.due)
	}
	return nil
}

func (e *Engine) isUnprepared(run contract.UUID) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.unprepared[run]
}

func (e *Engine) forgetUnprepared(run contract.UUID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.unprepared, run)
}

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
