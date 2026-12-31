package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/store"
)

const canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"

// capacityInterval bounds how late Run's capacity pass sees a claimed start or a
// change on the broker's side; neither wakes the engine.
const capacityInterval = time.Second

// capacityQuietWindow is how long a request the broker has not yet confirmed
// stays unlogged: that is normal waiting, not a failure. A request still
// unresolved past it gets one WARN naming its run, never a repeat of it.
const capacityQuietWindow = 15 * time.Minute

// Roles is the agent-skills port: the commit agent_skills.ref names now and the bridge of every valid role
// there. A role is agent-skills', never config's, so the engine asks it for each transaction that takes or
// prepares work and a push to main is used by the next one with no restart. An adapter keeps the answer
// cheap and survives its remote failing (roles.Source); the engine never names the tool behind it.
type Roles interface {
	Current(ctx context.Context) (contract.GitSHA, map[string]contract.RoleBridge, error)
}

// Engine is Faro's single writer. Every input it applies reads its facts, runs
// the owning pure aggregate and persists state, derived events and outbox rows
// inside one BEGIN IMMEDIATE transaction.
type Engine struct {
	db *sql.DB
	// applied is the one holder of the applied configuration: every transaction, read and handler
	// takes its snapshot from here, and Reload alone replaces it (task 16739).
	applied atomic.Pointer[appliedConfig]
	// roles is where each transaction takes the agent-skills commit and its roles from.
	roles     Roles
	now       func() time.Time
	afterRead func()
	// probedCLIs are the CLIs whose accounts get a quota probe; see SetProbedCLIs.
	probedCLIs []contract.CLI
	// mcpCLIs are the credential kinds each CLI's runner gives a turn; see SetMCPCLIs.
	mcpCLIs map[contract.CLI][]contract.McpSourceKind
	// endedMCP are the tasks with MCP tokens of their own that the transaction in flight ended: their token files go once
	// it commits. Only the writer's turn touches it.
	endedMCP []contract.UUID
	// intakeGuard, when set, names why a task's repos cannot take work; see SetIntakeGuard.
	intakeGuard IntakeGuard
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
	// quietMu guards unresolvedSince and warnedUnresolved, the capacity pass's
	// per-run memory of how long a request has stayed unconfirmed and whether
	// that has already been warned about.
	quietMu          sync.Mutex
	unresolvedSince  map[string]time.Time
	warnedUnresolved map[string]bool
	// cacheTrim marks BeginCacheTrim's exclusive window (run-isolation: "GC bounds the module
	// caches"): EndCacheTrim clears it without taking turn, racing the snapshot read a drain
	// holding turn makes, so it is its own atomic rather than a plain field turn alone would
	// guard.
	cacheTrim atomic.Bool
	// nodeMu guards the executors' book and its prober: the one place check placement's live facts live. roomTold is
	// the host's room the scheduler was last woken for.
	nodeMu     sync.Mutex
	nodes      node.Book
	nodeProber node.Prober
	roomTold   *contract.CapacityRow
	// usageMu guards the usage probers and the schedule of attempts, which a restart forgets on purpose: the first
	// tick then probes every eligible account at once.
	usageMu       sync.Mutex
	usageProbers  map[contract.CLI]quota.Prober
	usageSchedule quota.Schedule
}

// New binds an engine to a migrated database, the applied configuration and the
// agent-skills port its roles come from, with the broker that configuration selects when it is an
// in-process one. afterRead, when not nil, observes every read/apply boundary:
// it runs synchronously, inside the writer transaction, after the facts that
// determine an outcome are read and before the outcome is applied.
func New(db *sql.DB, cfg contract.Config, roles Roles, now func() time.Time, afterRead func()) *Engine {
	e := &Engine{
		db:        db,
		roles:     roles,
		now:       now,
		afterRead: afterRead,
		broker:    broker.Local(cfg.Broker),
		turn:      make(chan struct{}, 1),
		wake:      make(chan struct{}, 1),
		due:       make(chan struct{}, 1),
		nodes:     node.NewBook(cfg, now()),
	}
	e.applied.Store(&appliedConfig{cfg: cfg})
	return e
}

// Config is the configuration new work is judged by now: the file as last applied, whether
// at start or by Reload. A caller that needs one consistent view takes it once.
func (e *Engine) Config() contract.Config { return e.applied.Load().cfg }

// Catalog is the model catalog new work is judged by now, with Config: the one the last Reload or SetCatalog gave.
func (e *Engine) Catalog() pricing.Catalog { return e.applied.Load().models }

// SetCatalog hands the catalog the process started with to the engine, before anything is served or scheduled;
// every later change comes with a Reload.
func (e *Engine) SetCatalog(models pricing.Catalog) {
	next := *e.applied.Load()
	next.models = models
	e.applied.Store(&next)
}

// readEngine is an Engine that serves only a read over a fixed cfg.
func readEngine(cfg contract.Config) *Engine {
	e := &Engine{}
	e.applied.Store(&appliedConfig{cfg: cfg})
	return e
}

// NewWithBroker is New with the broker ReconcileCapacity asks for capacity,
// whatever the configuration selects: the composition root wires an adapter here.
func NewWithBroker(
	db *sql.DB,
	cfg contract.Config,
	roles Roles,
	now func() time.Time,
	afterRead func(),
	capacity broker.Broker,
) *Engine {
	e := New(db, cfg, roles, now, afterRead)
	e.broker = capacity
	return e
}

// Startup runs recovery once the process holds its lock and before anything is
// served, scheduled or dispatched: the configuration integrity check, then the
// requeue of interrupted dispatches, which keeps their attempts.
func (e *Engine) Startup(ctx context.Context) error {
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		return store.CheckStartup(ctx, tx, e.Config())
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
	e.sampleHostRoom(ctx)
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
	} else {
		e.sampleHostRoom(ctx) // no capacity pass will: the host's room is read once
	}
	passes.Go(func() { e.driveProbes(ctx) })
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

// driveProbes ticks ProbeAccounts at once and every probeInterval until ctx ends. It runs beside the drain loop, not
// in it: a tick that submits nothing must not wake the loop, which sleeps until its next deadline, and one that
// submits commits a task, which wakes it.
func (e *Engine) driveProbes(ctx context.Context) {
	ticker := time.NewTicker(probeInterval)
	defer ticker.Stop()
	for {
		if err := e.ProbeAccounts(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "quota_probe_failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// driveCapacity repeats the capacity pass until ctx ends, and runs it at once
// when capacity may be given back: a run ended, or the unit of one was recorded
// quiet. The first pass waits one interval: at startup the dispatch of a
// recovered start comes before anything new is learned about its run. A pass
// that fails leaves its runs for the next one.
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
		e.capacityPass(ctx)
	}
}

// capacityPass runs one pass and logs it: a request the broker has not yet
// confirmed is quiet until capacityQuietWindow, then warned once; any other
// failure of a run's exchange, or of the pass itself, warns at once.
func (e *Engine) capacityPass(ctx context.Context) {
	outcomes, err := e.reconcilePass(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "capacity_pass_failed", "error", err.Error())
		}
		return
	}
	seen := make(map[string]bool, len(outcomes))
	now := e.now()
	for _, o := range outcomes {
		seen[string(o.runID)] = true
		switch {
		case o.err == nil:
			e.forgetUnresolved(o.runID)
		case errors.Is(o.err, broker.ErrUnavailable):
			e.warnIfUnresolvedTooLong(ctx, o.runID, now)
		default:
			e.forgetUnresolved(o.runID)
			slog.WarnContext(ctx, "capacity_pass_failed", "run", string(o.runID), "error", o.err.Error())
		}
	}
	e.forgetRunsNotSeen(seen)
}

// warnIfUnresolvedTooLong tracks the instant a run's request was first found
// unresolved and warns once it has stayed that way past capacityQuietWindow;
// a run already warned about never warns again until it resolves.
func (e *Engine) warnIfUnresolvedTooLong(ctx context.Context, runID contract.UUID, now time.Time) {
	e.quietMu.Lock()
	defer e.quietMu.Unlock()
	since, tracked := e.unresolvedSince[string(runID)]
	if !tracked {
		if e.unresolvedSince == nil {
			e.unresolvedSince = map[string]time.Time{}
		}
		e.unresolvedSince[string(runID)] = now
		return
	}
	if e.warnedUnresolved[string(runID)] || now.Sub(since) < capacityQuietWindow {
		return
	}
	if e.warnedUnresolved == nil {
		e.warnedUnresolved = map[string]bool{}
	}
	e.warnedUnresolved[string(runID)] = true
	slog.WarnContext(ctx, "capacity_request_unresolved", "run", string(runID), "waited", now.Sub(since).String())
}

// forgetUnresolved drops a run's quiet-window memory once its request is no
// longer unresolved, so a later run of this capacity pass that falls
// unresolved again starts its own window rather than reusing a stale one.
func (e *Engine) forgetUnresolved(runID contract.UUID) {
	e.quietMu.Lock()
	defer e.quietMu.Unlock()
	delete(e.unresolvedSince, string(runID))
	delete(e.warnedUnresolved, string(runID))
}

// forgetRunsNotSeen drops the quiet-window memory of any run the latest pass
// no longer named, so a run that leaves the capacity work set is not tracked
// forever.
func (e *Engine) forgetRunsNotSeen(seen map[string]bool) {
	e.quietMu.Lock()
	defer e.quietMu.Unlock()
	for id := range e.unresolvedSince {
		if !seen[id] {
			delete(e.unresolvedSince, id)
			delete(e.warnedUnresolved, id)
		}
	}
}

// drain returns the next deadline after the idle evaluation's time, zero when
// there is none.
func (e *Engine) drain(ctx context.Context) (time.Time, error) {
	for {
		decided := false
		var next sql.NullString
		skills, err := e.skills(ctx)
		if err != nil {
			return time.Time{}, fmt.Errorf("engine: schedule: %w", err)
		}
		err = e.writeTx(ctx, func(db store.DBTX) error {
			// Sampled under the reservation, so no committed fact can be newer.
			now := e.timestamp()
			w := e.writer(db).with(skills)
			if archived, err := w.archiveDue(ctx, now); err != nil || archived {
				decided = archived
				return err
			}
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
	return e.commitThen(ctx, apply, nil)
}

// commitThen is commit that runs then once the transaction is durable, before the writer turn is
// given up, so no other writer sees the new rows beside the old in-memory state.
func (e *Engine) commitThen(ctx context.Context, apply func(*writer) error, then func()) error {
	releasable, declined := false, false
	skills, err := e.skills(ctx)
	if err != nil {
		return err
	}
	err = e.writeTxThen(ctx, func(db store.DBTX) error {
		w := e.writer(db).with(skills)
		err := apply(w)
		releasable, declined = w.releasable, w.declined
		return err
	}, func() {
		if declined {
			e.noteDecline()
		}
		if then != nil {
			then()
		}
	})
	if err != nil {
		return err
	}
	signal(e.wake)
	if releasable {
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
	return e.writeTxThen(ctx, write, nil)
}

// writeTxThen is writeTx that runs then, when not nil, after a successful commit while the turn is still held.
func (e *Engine) writeTxThen(ctx context.Context, write func(store.DBTX) error, then func()) error {
	select {
	case e.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-e.turn }()
	e.endedMCP = nil
	if err := store.WriteTx(ctx, e.db, write); err != nil {
		e.endedMCP = nil
		return err
	}
	e.dropMCPTokens(e.endedMCP)
	if then != nil {
		then()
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
