package worker

import (
	"context"
	"errors"

	"github.com/Shiftuia/faro/contract"
)

// unitStatus is one successful probe of a run's unit.
type unitStatus struct {
	unit Unit
	// jobs are the unfinished jobs of the unit.
	jobs []UnitJob
}

// busy reports a unit that runs or may still come to run.
func (s unitStatus) busy() bool { return len(s.jobs) > 0 || s.unit.State == UnitActive }

// observeUnit asks the service manager for the unit's jobs, then the unit: a job
// that finishes in between shows in the later answer.
func (w *Worker) observeUnit(ctx context.Context, name string) (unitStatus, error) {
	var out unitStatus
	jobs, err := w.deps.Systemd.ListJobs(ctx)
	if err != nil {
		return out, err
	}
	for _, job := range jobs {
		if job.Unit == name {
			out.jobs = append(out.jobs, job)
		}
	}
	out.unit, err = w.getUnit(ctx, name)
	return out, err
}

// getUnit is one view of a unit, in a state the worker knows.
func (w *Worker) getUnit(ctx context.Context, name string) (Unit, error) {
	unit, err := w.deps.Systemd.GetUnit(ctx, name)
	if err != nil {
		return Unit{}, err
	}
	switch unit.State {
	case UnitActive, UnitInactive, UnitFailed, UnitAbsent:
		return unit, nil
	default:
		return Unit{}, errors.New("worker: unknown unit state " + unit.State)
	}
}

// probe observes the run's unit and its jobs.
func (h *handling) probe(ctx context.Context, job contract.Job) (unitStatus, bool) {
	status, err := h.w.observeUnit(ctx, unitName(job))
	return status, h.liveness(ctx, err)
}

// probeUnit observes the run's unit alone.
func (h *handling) probeUnit(ctx context.Context, job contract.Job) (Unit, bool) {
	unit, err := h.w.getUnit(ctx, unitName(job))
	return unit, h.liveness(ctx, err)
}

// liveness reports whether a probe succeeded. While it does not, nothing is
// assumed about the unit: the run stays as it is and liveness_query_failed is
// open.
func (h *handling) liveness(ctx context.Context, failed error) bool {
	state, subject := h.w.deps.State, string(h.run)
	if failed != nil {
		h.warn(ctx, "worker_liveness_query_failed", failed)
		if !h.alerted && ctx.Err() == nil {
			if err := state.RaiseAlert(ctx, contract.AlertKindLivenessQueryFailed, subject); err != nil {
				h.warn(ctx, "worker_alert_failed", err)
			} else {
				h.alerted = true
			}
		}
		return false
	}
	if h.alerted || !h.probed {
		if err := state.ClearAlert(ctx, contract.AlertKindLivenessQueryFailed, subject); err != nil {
			h.warn(ctx, "worker_alert_failed", err)
		} else {
			h.alerted, h.probed = false, true
		}
	}
	return true
}
