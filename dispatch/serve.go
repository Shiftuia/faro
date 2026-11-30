package dispatch

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// serveInterval bounds how late Serve sees a command that became due.
const serveInterval = time.Second

// noLimit selects every due command: one of a kind Serve leaves pending must not
// crowd the job commands out of a limited selection.
const noLimit = -1

// Serve claims the due job commands in repeated passes and sends each on its own
// goroutine, until ctx ends; it returns once every send has. Commands of other
// kinds stay pending for what will execute them. A pass or a send that fails is
// logged.
func (r *Runner) Serve(ctx context.Context, db *sql.DB, claim Claim, now func() time.Time) error {
	var sends sync.WaitGroup
	defer sends.Wait()
	send := func(cmd contract.CommandRecord, attempt int64) error {
		sends.Go(func() {
			if err := r.Send(ctx, cmd, attempt); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "command_failed", "command_id", string(cmd.ID), "error", err.Error())
			}
		})
		return nil
	}
	ticker := time.NewTicker(serveInterval)
	defer ticker.Stop()
	for {
		due, err := store.CanonicalTS(now().UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		if err := pass(ctx, db, due, noLimit, isJob, claim, send); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "dispatch_pass_failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// isJob reports the kinds a Runner serves: those that act on a stage run's unit.
func isJob(kind contract.CommandKind) bool {
	switch kind {
	case contract.CommandKindStartJob, contract.CommandKindStopJob:
		return true
	case contract.CommandKindRunMaintenance, contract.CommandKindSendNotification:
		return false
	default:
		return false
	}
}
