package worker

import (
	"context"
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// stop ends a run's unit and reports its end. It closes the spawn mutex, then,
// until all of it holds: closes the run directory to a payload, cancels the
// unit's jobs and stops the unit, records the start of a prepared run once its
// request is resolved, or says that there is none to record, waits for the
// capacity to be given up (the engine releases it only after one of those), and
// reports the end only with no job left and the unit not active.
func (h *handling) stop(ctx context.Context) error {
	unlock, err := h.fence.lock(ctx)
	if err != nil {
		return err
	}
	h.fence.stopped = true
	unlock()
	delay := pollInterval
	for {
		done, err := h.stopOnce(ctx)
		switch {
		case done:
			return err
		case err != nil:
			h.warn(ctx, "worker_stop_failed", err)
			delay = min(2*delay, maxDelay)
		default:
			delay = pollInterval
		}
		if err := pause(ctx, delay); err != nil {
			return err
		}
	}
}

func (h *handling) stopOnce(ctx context.Context) (bool, error) {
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
	status, ok := h.probe(ctx, job)
	h.halt(ctx, job, status, ok)
	if closing != nil {
		return false, closing
	}
	if !prepared {
		if err := h.w.deps.State.NothingPrepared(ctx, h.run); err != nil {
			return false, err
		}
	}
	if prepared && now.record.StartedAt == nil {
		if !now.resolved() {
			return false, nil
		}
		// No process: the start report of a stop names no live unit.
		if err := h.reportStarted(ctx, job, now, nil, true); err != nil {
			return false, err
		}
		if now, err = h.view(ctx); err != nil || now.record.StartedAt == nil {
			return false, err
		}
	}
	released, err := now.released()
	if err != nil || !released || !ok || status.busy() {
		return false, err
	}
	return h.collect(ctx, job, now, status.unit)
}

// halt cancels the unit's jobs other than a stop, and stops a unit that is, or
// for all the worker knows may be, active and not already being stopped. A
// failure is retried with the next probe.
func (h *handling) halt(ctx context.Context, job contract.Job, status unitStatus, known bool) {
	systemd := h.w.deps.Systemd
	stopping := false
	for _, pending := range status.jobs {
		if pending.Kind == UnitJobStop {
			stopping = true
			continue
		}
		if err := systemd.CancelJob(ctx, pending.ID); err != nil {
			h.warn(ctx, "worker_cancel_job_failed", err)
		}
	}
	if stopping || (known && status.unit.State != UnitActive) {
		return
	}
	if err := systemd.StopUnit(ctx, unitName(job)); err != nil {
		h.warn(ctx, "worker_stop_unit_failed", err)
	}
}
