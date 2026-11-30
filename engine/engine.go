package engine

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/store"
)

const canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"

// capacityInterval bounds how late Run's capacity pass sees a claimed start or a
// change on the broker's side; neither wakes the engine.
const capacityInterval = time.Second

// Engine is Faro's single writer. Every input it applies reads its facts, runs
// the owning pure aggregate and persists state, derived events and outbox rows
// inside one BEGIN IMMEDIATE transaction.
type Engine struct {
	db                *sql.DB
	cfg               contract.Config
	agentSkillsCommit contract.GitSHA
	now               func() time.Time
	afterRead         func()
	// broker serves ReconcileCapacity; nil when the configured broker needs an
	// adapter and none was wired.
	broker broker.Broker
	// turn holds one token while a write transaction runs: the engine's own writers
	// queue here instead of meeting SQLITE_BUSY on a second connection.
	turn chan struct{}
	// wake holds at most one pending "something committed" signal for Run, and
	// due one "capacity may be given back" signal for its capacity pass.
	wake chan struct{}
	due  chan struct{}
	// mu guards unprepared: the stopping runs that have, by the worker's word,
	// nothing to record before their release. It is not durable, since the stop
	// that said so says it again after a restart.
	mu         sync.Mutex
	unprepared map[contract.UUID]bool
}

// New binds an engine to a migrated database, the applied configuration and its
// agent-skills commit, with the broker that configuration selects when it is an
// in-process one. afterRead, when not nil, observes every read/apply boundary:
// it runs synchronously, inside the writer transaction, after the facts that
// determine an outcome are read and before the outcome is applied.
func New(db *sql.DB, cfg contract.Config, agentSkillsCommit contract.GitSHA, now func() time.Time, afterRead func()) *Engine {
	return &Engine{
		db:                db,
		cfg:               cfg,
		agentSkillsCommit: agentSkillsCommit,
		now:               now,
		afterRead:         afterRead,
		broker:            broker.Local(cfg.Broker),
		turn:              make(chan struct{}, 1),
		wake:              make(chan struct{}, 1),
		due:               make(chan struct{}, 1),
		unprepared:        map[contract.UUID]bool{},
	}
}

// NewWithBroker is New with the broker ReconcileCapacity asks for capacity,
// whatever the configuration selects: the composition root wires an adapter here.
func NewWithBroker(
	db *sql.DB,
	cfg contract.Config,
	agentSkillsCommit contract.GitSHA,
	now func() time.Time,
	afterRead func(),
	capacity broker.Broker,
) *Engine {
	e := New(db, cfg, agentSkillsCommit, now, afterRead)
	e.broker = capacity
	return e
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
// the affected row count once committed; 0 means the selection is stale. The claim
// is judged and stamped at a time sampled inside its own transaction; the caller's
// selection time is ignored, since the clock may have moved since.
func (e *Engine) ClaimCommandAttempt(ctx context.Context, id string, seen int64, _ string) (int64, error) {
	var claimed int64
	err := e.writeTx(ctx, func(db store.DBTX) error {
		n, err := store.New(db).ClaimCommandAttempt(ctx, id, seen, string(e.timestamp()))
		claimed = n
		return err
	})
	if err != nil {
		return 0, err
	}
	return claimed, nil
}

// Schedule applies one scheduling decision per transaction, each at a time
// sampled inside it, until the evaluator has nothing left to decide.
func (e *Engine) Schedule(ctx context.Context) error {
	_, err := e.drain(ctx)
	return err
}

// Run schedules to a fixed point, then sleeps until a commit or the earliest
// deadline strictly after the idle evaluation's time, until ctx ends. With a
// broker it also repeats the capacity pass beside that loop, so that a slow
// broker delays no scheduling, and returns only once the pass has stopped.
func (e *Engine) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var passes sync.WaitGroup
	defer passes.Wait()
	defer cancel()
	if e.broker != nil {
		passes.Go(func() { e.driveCapacity(ctx) })
	}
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

// driveCapacity repeats the capacity pass until ctx ends, and runs it at once
// when a run ends, so that its capacity is given back without delay. The first
// pass waits one interval: at startup the dispatch of a recovered start comes
// before anything new is learned about its run. A pass that fails leaves its runs
// for the next one.
func (e *Engine) driveCapacity(ctx context.Context) {
	ticker := time.NewTicker(capacityInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-e.due:
		}
		if err := e.ReconcileCapacity(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "capacity_pass_failed", "error", err.Error())
		}
	}
}

// drain returns the next deadline after the idle evaluation's time, zero when
// there is none.
func (e *Engine) drain(ctx context.Context) (time.Time, error) {
	for {
		decided := false
		var next sql.NullString
		err := e.writeTx(ctx, func(db store.DBTX) error {
			// Sampled under the reservation, so no committed fact can be newer.
			now := e.timestamp()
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
	runEnded := false
	err := e.writeTx(ctx, func(db store.DBTX) error {
		w := e.writer(db)
		err := apply(w)
		runEnded = w.runEnded
		return err
	})
	if err != nil {
		return err
	}
	signal(e.wake)
	if runEnded {
		signal(e.due)
	}
	return nil
}

// signal leaves at most one pending signal on ch.
func signal(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// writeTx takes the engine's writer turn, then runs one store.WriteTx. Every
// engine write goes through it.
func (e *Engine) writeTx(ctx context.Context, write func(store.DBTX) error) error {
	select {
	case e.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-e.turn }()
	return store.WriteTx(ctx, e.db, write)
}

func (e *Engine) observe() {
	if e.afterRead != nil {
		e.afterRead()
	}
}

func (e *Engine) timestamp() contract.Timestamp {
	return contract.Timestamp(e.now().UTC().Format(canonicalUTCLayout))
}
