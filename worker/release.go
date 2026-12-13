package worker

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ownedfs"
)

// endedWorkspaces is what a State offers to name the ended runs that held an rw-main workspace with
// the paths to release, without decoding their jobs or their tasks, and to settle one it could not
// release.
type endedWorkspaces interface {
	EndedRwMainWorkspaces(ctx context.Context) ([]contract.EndedWorkspace, error)
	// FailWorkspaceRelease records a release that failed for good: the run is offered no more and its
	// directories are left to GC past workspace_retention_days.
	FailWorkspaceRelease(ctx context.Context, run contract.UUID, failure string) error
}

// releaseWorkspace removes an ended rw-main run's workspace and temp dir, the bulk of the disk a
// run holds, once nothing reads them: delivery and a later stage start from the out ref in the
// clone, never from the run's workspace. It waits for an open gate on the run, whose owner may
// inspect them. Each directory goes only while its .faro-owner still names the run (run-isolation:
// "A harvested run's workspace goes with its end"). It reads only the paths the run recorded: the
// job it ran from is frozen evidence of its version and is never decoded again.
//
// The run-end handler and the timer enter here alike, one run at a time, and a run is released
// once per daemon: a run released here is remembered in memory, as a restart finds its directories
// gone anyway. A failure is logged once and recorded on the run in the state store, never in the
// run dir, which may itself be out of reach: a restart does not offer the run again.
func (w *Worker) releaseWorkspace(ctx context.Context, target contract.EndedWorkspace) {
	w.releasing.Lock()
	defer w.releasing.Unlock()
	if w.released[target.RunID] {
		return
	}
	run := string(target.RunID)
	open, err := w.deps.State.OpenGateOn(ctx, target.RunID)
	if err != nil || open {
		warnRelease(ctx, run, err)
		return
	}
	// Each recorded path is <root>/<name>; the marker in it is what proves the run's ownership. The
	// temp dir is bounded by the temp root the run's start recorded: a repo's temp_root override
	// puts it one level deeper, and a stale path outside the root is never removed.
	var failed error
	for _, d := range []struct{ dir, root string }{
		{string(target.Workspace), filepath.Dir(string(target.Workspace))},
		{tempDirOf(target), string(target.TempRoot)},
	} {
		if d.dir == "" {
			continue
		}
		if _, _, err := ownedfs.RemoveOwned(d.dir, d.root, run); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	w.released[target.RunID] = true
	if failed == nil {
		return
	}
	warnRelease(ctx, run, failed)
	// A State that cannot record it is left to this worker's memory for the rest of the daemon.
	if source, ok := w.deps.State.(endedWorkspaces); ok {
		warnRelease(ctx, run, source.FailWorkspaceRelease(ctx, target.RunID, failed.Error()))
	}
}

// tempDirOf is the run's recorded temp dir, empty when it recorded none.
func tempDirOf(target contract.EndedWorkspace) string {
	if target.TempDir == nil {
		return ""
	}
	return string(*target.TempDir)
}

// warnRelease logs a release that did not go through; a nil error logs nothing.
func warnRelease(ctx context.Context, run string, err error) {
	if err != nil {
		slog.WarnContext(ctx, "worker_workspace_release_failed", "stage_run_id", run, "error", err.Error())
	}
}

// ReleaseWorkspaces removes the workspace and temp dir of every ended rw-main run whose task holds
// no open gate on it any more: the ones a gate kept when the run ended, once it is answered or its
// task ends. The daemon runs it at start and on a timer.
func (w *Worker) ReleaseWorkspaces(ctx context.Context) error {
	// A State that cannot tell the rw-main runs holds none to release.
	source, ok := w.deps.State.(endedWorkspaces)
	if !ok {
		return nil
	}
	targets, err := source.EndedRwMainWorkspaces(ctx)
	if err != nil {
		return err
	}
	for _, target := range targets {
		w.releaseWorkspace(ctx, target)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}
