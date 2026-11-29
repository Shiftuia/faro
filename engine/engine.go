package engine

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/store"
)

const canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"

// Engine is Faro's single writer. Every input it applies reads its facts, runs
// the owning pure aggregate and persists state, derived events and outbox rows
// inside one BEGIN IMMEDIATE transaction (NFR-9, D-114).
type Engine struct {
	db                *sql.DB
	cfg               contract.Config
	agentSkillsCommit contract.GitSHA
	now               func() time.Time
	afterRead         func()
	// wake holds at most one pending "something committed" signal for Run.
	wake chan struct{}
}

// New binds an engine to a migrated database, the applied configuration and its
// agent-skills commit. afterRead, when not nil, observes every read/apply boundary:
// it runs synchronously, inside the writer transaction, after the facts that
// determine an outcome are read and before the outcome is applied.
func New(db *sql.DB, cfg contract.Config, agentSkillsCommit contract.GitSHA, now func() time.Time, afterRead func()) *Engine {
	return &Engine{
		db:                db,
		cfg:               cfg,
		agentSkillsCommit: agentSkillsCommit,
		now:               now,
		afterRead:         afterRead,
		wake:              make(chan struct{}, 1),
	}
}

// Startup runs recovery once the process holds its lock and before anything is
// served, scheduled or dispatched: the configuration integrity check, then the
// requeue of interrupted dispatches, which keeps their attempts.
func (e *Engine) Startup(ctx context.Context) error {
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		return store.CheckStartup(ctx, tx, e.cfg)
	})
	if err != nil {
		return fmt.Errorf("engine: startup: %w", err)
	}
	return e.commit(ctx, func(w *writer) error {
		return w.q.RequeueDispatchedCommands(ctx)
	})
}

// ClaimCommandAttempt claims one pending outbox attempt for dispatch and returns
// the affected row count once committed; 0 means the selection is stale.
func (e *Engine) ClaimCommandAttempt(ctx context.Context, id string, seen int64, now string) (int64, error) {
	var claimed int64
	err := store.WriteTx(ctx, e.db, func(db store.DBTX) error {
		n, err := store.New(db).ClaimCommandAttempt(ctx, id, seen, now)
		claimed = n
		return err
	})
	if err != nil {
		return 0, err
	}
	return claimed, nil
}

// Schedule applies one scheduling decision per transaction, all at the same
// sampled time, until the evaluator has nothing left to decide (FR-105).
func (e *Engine) Schedule(ctx context.Context) error {
	_, err := e.drain(ctx)
	return err
}

// Run schedules to a fixed point, then sleeps until a commit or the earliest
// deadline strictly after the sampled time, until ctx ends.
func (e *Engine) Run(ctx context.Context) error {
	for {
		next, err := e.drain(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		var due <-chan time.Time
		var timer *time.Timer
		if !next.IsZero() {
			timer = time.NewTimer(next.Sub(e.now()))
			due = timer.C
		}
		select {
		case <-ctx.Done():
		case <-e.wake:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// drain returns the next deadline after the sampled time, zero when there is none.
func (e *Engine) drain(ctx context.Context) (time.Time, error) {
	now := e.timestamp()
	for {
		decided := false
		var next sql.NullString
		err := store.WriteTx(ctx, e.db, func(db store.DBTX) error {
			w := e.writer(db)
			snapshot, err := w.snapshot(ctx, now)
			if err != nil {
				return err
			}
			decision, _, err := queue.Evaluate(snapshot)
			if err != nil {
				return err
			}
			e.observe()
			if decision == nil {
				// Read in the idle evaluation's own transaction, so no commit can fall between them.
				next, err = w.q.NextDeadline(ctx, string(now))
				return err
			}
			decided = true
			return w.decide(ctx, *decision)
		})
		if err != nil {
			return time.Time{}, fmt.Errorf("engine: schedule: %w", err)
		}
		if decided {
			continue
		}
		if !next.Valid {
			return time.Time{}, nil
		}
		return time.Parse(time.RFC3339Nano, next.String)
	}
}

// commit runs one writer transaction and wakes Run once it is durable.
func (e *Engine) commit(ctx context.Context, apply func(*writer) error) error {
	err := store.WriteTx(ctx, e.db, func(db store.DBTX) error {
		return apply(e.writer(db))
	})
	if err != nil {
		return err
	}
	select {
	case e.wake <- struct{}{}:
	default:
	}
	return nil
}

func (e *Engine) observe() {
	if e.afterRead != nil {
		e.afterRead()
	}
}

func (e *Engine) timestamp() contract.Timestamp {
	return contract.Timestamp(e.now().UTC().Format(canonicalUTCLayout))
}
