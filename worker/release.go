package worker

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ownedfs"
)

// releaseWorkspace removes an ended rw-main run's workspace and temp dir, the bulk of the disk a
// run holds, once nothing reads them: delivery and a later stage start from the out ref in the
// clone, never from the run's workspace. It waits for an open gate on the run, whose owner may
// inspect them, and reports whether the run is settled. Each directory goes only while its
// .faro-owner still names the run (run-isolation: "A harvested run's workspace goes with its end").
func (w *Worker) releaseWorkspace(ctx context.Context, job contract.Job, record contract.StageRunRecord) (bool, error) {
	if job.Dev == nil {
		return true, nil
	}
	open, err := w.deps.State.OpenGateOn(ctx, job.StageRunID)
	if err != nil || open {
		return false, err
	}
	run := string(job.StageRunID)
	workspace := string(job.Paths.Workspace)
	// The job's workspace path is <workspace_root>/<hex>, so its parent is the root.
	if _, _, err := ownedfs.RemoveOwned(workspace, filepath.Dir(workspace), run); err != nil {
		return false, err
	}
	if record.TempDir == nil {
		return true, nil
	}
	// A repo's temp_root override is a local path under the job's temp root, so the run's temp dir lies under it.
	_, _, err = ownedfs.RemoveOwned(string(*record.TempDir), string(job.Paths.TempRoot), run)
	return err == nil, err
}

// ReleaseWorkspaces removes the workspace and temp dir of every ended rw-main run whose task holds
// no open gate on it any more: the ones a gate kept when the run ended, once it is answered or its
// task ends. The daemon runs it at start and on a timer; a run it settled is not read again by
// this worker. A run that cannot be released is logged and left for GC past
// workspace_retention_days.
func (w *Worker) ReleaseWorkspaces(ctx context.Context) error {
	runs, err := w.deps.State.EndedRuns(ctx)
	if err != nil {
		return err
	}
	for _, id := range runs {
		w.mu.Lock()
		done := w.settled[id]
		w.mu.Unlock()
		if done {
			continue
		}
		if settled, err := w.releaseEnded(ctx, id); err != nil {
			slog.WarnContext(ctx, "worker_workspace_release_failed", "stage_run_id", string(id), "error", err.Error())
		} else if settled {
			w.mu.Lock()
			w.settled[id] = true
			w.mu.Unlock()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

// releaseEnded releases one ended run read from the engine.
func (w *Worker) releaseEnded(ctx context.Context, id contract.UUID) (bool, error) {
	run, err := w.deps.State.BrokerRun(ctx, id)
	if err != nil || run.Job == nil {
		return false, err
	}
	record, err := w.deps.State.StageRun(ctx, id)
	if err != nil {
		return false, err
	}
	return w.releaseWorkspace(ctx, *run.Job, record)
}
