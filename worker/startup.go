package worker

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// Startup writes again the manifest of every run that is over and whose manifest
// is missing or does not show the run as committed: a daemon that died after the end committed,
// or an end nobody was following, leaves no command to write it. Call it after the
// writer's startup and before dispatch. A run whose files cannot be repaired is
// logged and left.
func (w *Worker) Startup(ctx context.Context) error {
	w.reconcilePins(ctx)
	runs, err := w.deps.State.EndedRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if err := w.repairManifest(ctx, run); err != nil {
			slog.WarnContext(ctx, "worker_manifest_repair_failed", "stage_run_id", string(run), "error", err.Error())
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

// repairManifest writes the manifest of an ended run that does not show it as it
// is.
func (w *Worker) repairManifest(ctx context.Context, id contract.UUID) error {
	run, err := w.deps.State.BrokerRun(ctx, id)
	if err != nil || run.Job == nil {
		return err
	}
	job := *run.Job
	if own, err := hasRunDir(job); err != nil || !own {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(string(job.Paths.RunDir), manifestFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		record, err := w.deps.State.StageRun(ctx, id)
		if err != nil {
			return err
		}
		// One that does not read back is written again, like a missing one, and so
		// is one that differs from the committed run in anything: its capacity, say,
		// can settle after the end.
		if old, err := decodeAs[contract.RunManifest]("faro/run-manifest.v1", raw); err == nil {
			if same, err := sameRecord(old.StageRun, record); err != nil || same {
				return err
			}
		}
	}
	return w.writeManifest(ctx, job)
}

// sameRecord reports two run records that read the same on the wire.
func sameRecord(a, b contract.StageRunRecord) (bool, error) {
	left, err := encode(a)
	if err != nil {
		return false, err
	}
	right, err := encode(b)
	return bytes.Equal(left, right), err
}
