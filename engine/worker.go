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
