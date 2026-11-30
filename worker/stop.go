package worker

import (
	"context"
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// A run is drained when no unit may carry it on: by its stop, and by a later
// attempt of its start, which only a restarted daemon dispatches. Nothing of a
// dead daemon's work is attached to or submitted again.

// stop ends a run's unit and reports its end. It closes the spawn mutex, so that
// nothing of this daemon submits the unit any more, then drains the run.
func (h *handling) stop(ctx context.Context) error {
	unlock, err := h.fence.lock(ctx)
	if err != nil {
		return err
	}
	h.fence.stopped = true
	unlock()
	return h.drain(ctx)
}

// drain repeats drainOnce until the run is over, or is no longer this command's.
func (h *handling) drain(ctx context.Context) error {
	delay := pollInterval
	for {
		done, err := h.drainOnce(ctx)
		switch {
		case done:
			return err
		case err != nil:
			h.warn(ctx, "worker_drain_failed", err)
			delay = min(2*delay, maxDelay)
		default:
			delay = pollInterval
		}
		if err := pause(ctx, delay); err != nil {
			return err
		}
	}
}

// drainOnce takes the run as far as it can be taken now. In order: the run
// directory closes to a payload and the unit is stopped; the start of a prepared
// run is recorded once its request is resolved; the unit, once quiet, is recorded
// so; a stop then waits for the capacity the engine gives up for that record; and
// the end is reported from what the run directory holds.
func (h *handling) drainOnce(ctx context.Context) (bool, error) {
	now, err := h.view(ctx)
	if err != nil {
		return false, err
	}
	if now.run.Job == nil {
		return false, errors.New("worker: run " + string(h.run) + " has no job")
	}
	job := *now.run.Job
	over, err := now.over()
	if err != nil {
		return false, err
	}
	if over {
		return true, h.w.writeManifest(ctx, job)
	}
	stopping := h.cmd.Kind == contract.CommandKindStopJob
	if !stopping && now.record.State == contract.StageRunStateStopping {
		// The run's stop owns its completion from the moment it is committed.
		return true, nil
	}
	prepared, err := isPrepared(job)
	if err != nil {
		return false, err
	}
	// Closed before anything is waited for: no unit, however late, enters the
	// payload from here on.
	var closing error
	if prepared {
		closing = h.w.closeEntry(job)
	}
	// The unit comes next: no slow report keeps a payload running.
	unit, quiet := h.silence(ctx, job)
	if closing != nil {
		return false, closing
	}
	if prepared && now.record.StartedAt == nil {
		// No process: the start report of a drain names no live unit.
		recorded, err := h.recordStart(ctx, job, &now, true)
		if err != nil || !recorded {
			return false, err
		}
	}
	if !quiet {
		return false, nil
	}
	if !now.run.Quiesced {
		if err := h.reportQuiesced(ctx); err != nil {
			return false, err
		}
		if now, err = h.view(ctx); err != nil || !now.run.Quiesced {
			return false, err
		}
	}
	if stopping {
		if released, err := now.released(); err != nil || !released {
			return false, err
		}
	}
	end, _, err := h.read(job, now.record, unit)
	if err != nil {
		return false, err
	}
	return h.reportEnd(ctx, job, end)
}

// silence stops the run's unit and reports the unit and whether it is quiet: it
// does not run, and nothing is left that could make it.
//
// The first attempt of a stop may share the daemon with a submission in flight,
// so it needs the unit's jobs listed and none left. A later attempt follows the
// death of a daemon and lists nothing: it trusts a stop the service manager
// accepted, which replaces a start still queued, and the unit's state after it.
func (h *handling) silence(ctx context.Context, job contract.Job) (Unit, bool) {
	if h.attempt == 1 {
		status, ok := h.probe(ctx, job)
		h.halt(ctx, job, status, ok)
		return status.unit, ok && !status.busy()
	}
	accepted := h.stopUnit(ctx, job)
	unit, ok := h.probeUnit(ctx, job)
	return unit, accepted && ok && unit.State != UnitActive
}

// halt cancels the unit's jobs other than a stop, and stops a unit that is, or
// for all the worker knows may be, active and not already being stopped. A
// failure is retried with the next probe.
func (h *handling) halt(ctx context.Context, job contract.Job, status unitStatus, known bool) {
	stopping := false
	for _, pending := range status.jobs {
		if pending.Kind == UnitJobStop {
			stopping = true
			continue
		}
		if err := h.w.deps.Systemd.CancelJob(ctx, pending.ID); err != nil {
			h.warn(ctx, "worker_cancel_job_failed", err)
		}
	}
	if stopping || (known && status.unit.State != UnitActive) {
		return
	}
	h.stopUnit(ctx, job)
}

// stopUnit reports whether the service manager accepted a stop of the unit.
func (h *handling) stopUnit(ctx context.Context, job contract.Job) bool {
	if err := h.w.deps.Systemd.StopUnit(ctx, unitName(job)); err != nil {
		h.warn(ctx, "worker_stop_unit_failed", err)
		return false
	}
	return true
}
