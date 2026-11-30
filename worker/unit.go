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
	out.unit, err = w.deps.Systemd.GetUnit(ctx, name)
	if err != nil {
		return out, err
	}
	switch out.unit.State {
	case UnitActive, UnitInactive, UnitFailed, UnitAbsent:
		return out, nil
	default:
		return out, errors.New("worker: unknown unit state " + out.unit.State)
	}
}

// probe observes the run's unit. While it cannot, nothing is assumed about the
// unit: the run stays as it is and liveness_query_failed is open.
func (h *handling) probe(ctx context.Context, job contract.Job) (unitStatus, bool) {
	status, err := h.w.observeUnit(ctx, unitName(job))
	state, subject := h.w.deps.State, string(h.run)
	if err != nil {
		h.warn(ctx, "worker_liveness_query_failed", err)
		if !h.alerted && ctx.Err() == nil {
			if err := state.RaiseAlert(ctx, contract.AlertKindLivenessQueryFailed, subject); err != nil {
				h.warn(ctx, "worker_alert_failed", err)
			} else {
				h.alerted = true
			}
		}
		return status, false
	}
	if h.alerted || !h.probed {
		if err := state.ClearAlert(ctx, contract.AlertKindLivenessQueryFailed, subject); err != nil {
			h.warn(ctx, "worker_alert_failed", err)
		} else {
			h.alerted, h.probed = false, true
		}
	}
	return status, true
}
