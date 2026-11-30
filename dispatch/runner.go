package dispatch

import (
	"context"
	"errors"
	"sync"

	"github.com/Shiftuia/faro/contract"
)

// errStopped is why the start of a run is cancelled once its stop is dispatched.
var errStopped = errors.New("dispatch: the run's stop was dispatched")

// Runner executes claimed job commands, each on the goroutine that sends it. A
// stop_job cancels the start_job of its run that is in flight, so that a start
// waiting for capacity or for a unit gives way at once.
type Runner struct {
	handle func(context.Context, contract.CommandRecord, int64) error

	mu   sync.Mutex
	runs map[contract.UUID]*inflight
}

// inflight is what the runner is executing for one run.
type inflight struct {
	starts map[*context.CancelCauseFunc]struct{}
	stops  int
}

// NewRunner returns a runner of claimed commands over handle.
func NewRunner(handle func(context.Context, contract.CommandRecord, int64) error) *Runner {
	return &Runner{handle: handle, runs: map[contract.UUID]*inflight{}}
}

// Send executes one claimed attempt of a command and returns once it is done. A
// start that gave way to its stop is no failure.
func (r *Runner) Send(ctx context.Context, cmd contract.CommandRecord, attempt int64) error {
	switch cmd.Kind {
	case contract.CommandKindStartJob, contract.CommandKindStopJob:
		if cmd.StageRunID == nil {
			return errors.New("dispatch: command " + string(cmd.ID) + " names no stage run")
		}
	case contract.CommandKindRunMaintenance, contract.CommandKindSendNotification:
		return r.handle(ctx, cmd, attempt)
	default:
		return errors.New("dispatch: unknown command kind " + string(cmd.Kind))
	}
	run := *cmd.StageRunID
	if cmd.Kind == contract.CommandKindStopJob {
		defer r.stop(run)()
		return r.handle(ctx, cmd, attempt)
	}
	started, done := r.start(ctx, run)
	defer done()
	err := r.handle(started, cmd, attempt)
	if errors.Is(context.Cause(started), errStopped) {
		return nil
	}
	return err
}

// start registers a start of run, cancelled already when its stop is in flight.
func (r *Runner) start(ctx context.Context, run contract.UUID) (context.Context, func()) {
	started, cancel := context.WithCancelCause(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entry(run)
	entry.starts[&cancel] = struct{}{}
	if entry.stops > 0 {
		cancel(errStopped)
	}
	return started, func() {
		cancel(nil)
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(entry.starts, &cancel)
		r.drop(run, entry)
	}
}

// stop cancels the starts of run and keeps later ones cancelled until the
// returned function runs.
func (r *Runner) stop(run contract.UUID) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entry(run)
	entry.stops++
	for cancel := range entry.starts {
		(*cancel)(errStopped)
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		entry.stops--
		r.drop(run, entry)
	}
}

// entry returns the record of run; mu is held.
func (r *Runner) entry(run contract.UUID) *inflight {
	entry := r.runs[run]
	if entry == nil {
		entry = &inflight{starts: map[*context.CancelCauseFunc]struct{}{}}
		r.runs[run] = entry
	}
	return entry
}

// drop forgets a run nothing is in flight for; mu is held.
func (r *Runner) drop(run contract.UUID, entry *inflight) {
	if entry.stops == 0 && len(entry.starts) == 0 {
		delete(r.runs, run)
	}
}
