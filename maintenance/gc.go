package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/ownedfs"
	"github.com/Shiftuia/faro/store"
)

// gc removes the raw CLI stderr of runs ended before cli_log_retention_days,
// the directories inside the run dir of runs ended before run_dir_retention_days
// (trimRunDir), and the workspace and temp dir of runs ended before
// workspace_retention_days whose .faro-owner still names them; a closed task's
// input files go past workspace_retention_days and its delivery dir at once. An
// agent's stdout and native transcript are its transcript (ADR 0035): GC never
// removes them, nor anything in the transcript store. A path
// GC cannot remove stops nothing else: it is counted and logged by name, and
// the command then fails unavailable with the result it still built. A clone's git gc ended by
// its timeout is no removal failure: it is a warning counted in repo_gc_timeouts. A
// failure reading the candidate rows themselves, before this loop ever
// starts, has no partial removals to report and returns no result at all.
func (m *Maintenance) gc(ctx context.Context) (*contract.MaintenanceResultGC, error) {
	now := m.now().UTC()
	cut := gcCutoffs{
		cliLog:    now.AddDate(0, 0, -m.cfg.CLILogRetentionDays),
		runDir:    now.AddDate(0, 0, -m.cfg.RunDirRetentionDays),
		workspace: now.AddDate(0, 0, -m.cfg.WorkspaceRetentionDays),
	}
	// The broadest of the cutoffs selects every candidate; each row is then
	// judged against each retention of its own.
	broad := slices.MaxFunc([]time.Time{cut.cliLog, cut.runDir, cut.workspace}, time.Time.Compare)
	rows, err := store.New(m.db).TerminalRunsEndedBefore(ctx, broad.Format(canonicalUTCLayout))
	if err != nil {
		return nil, unavailable("terminal_runs")
	}
	var result contract.MaintenanceResultGC
	var failed int
	for _, row := range rows {
		if !row.EndedAt.Valid {
			continue
		}
		endedAt, err := time.Parse(canonicalUTCLayout, row.EndedAt.String)
		if err != nil {
			return nil, unavailable("terminal_runs")
		}
		failed += m.gcRun(ctx, row, endedAt, cut, &result)
	}
	trimmed, cacheBytesFreed, cacheFailed, err := m.gcToolchainCaches(ctx)
	if err != nil {
		result.RemovalsFailed = &failed
		return &result, err
	}
	result.BytesFreed += cacheBytesFreed
	failed += cacheFailed
	if trimmed > 0 {
		result.CachesTrimmed = &trimmed
	}
	inputsFreed, inputsFailed, err := m.gcInputs(ctx, cut.workspace)
	if err != nil {
		result.RemovalsFailed = &failed
		return &result, err
	}
	result.BytesFreed += inputsFreed
	failed += inputsFailed
	// A closed task has no run left to deliver from, so its delivery intent needs no retention.
	deliveriesFreed, deliveriesFailed, err := m.gcTaskDirs(ctx, "deliveries", now)
	if err != nil {
		result.RemovalsFailed = &failed
		return &result, err
	}
	result.BytesFreed += deliveriesFreed
	failed += deliveriesFailed
	outRefsFailed, gcTimeouts, err := m.gcRunRefs(ctx, cut.workspace)
	if err != nil {
		result.RemovalsFailed = &failed
		return &result, err
	}
	failed += outRefsFailed
	if gcTimeouts > 0 {
		result.RepoGCTimeouts = &gcTimeouts
	}
	result.RemovalsFailed = &failed
	if failed > 0 {
		return &result, unavailable("removal_failed")
	}
	return &result, nil
}

// gcCutoffs are the times a run must have ended before for each of its retentions to apply.
type gcCutoffs struct{ cliLog, runDir, workspace time.Time }

// gcRun removes what the ended run of row has past its retentions, adds it to result and returns how many removals
// failed.
func (m *Maintenance) gcRun(ctx context.Context, row store.TerminalRunsEndedBeforeRow, endedAt time.Time, cut gcCutoffs, result *contract.MaintenanceResultGC) (failed int) {
	if endedAt.Before(cut.cliLog) && row.RunDir.Valid {
		dir := filepath.Join(m.runRoot, row.RunDir.String)
		names, err := recordedLogNames(ctx, m.db, row.ID)
		if err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
		} else {
			n, freed, nFailed := removeRawLogs(ctx, dir, names)
			result.CLILogsRemoved += n
			result.BytesFreed += freed
			failed += nFailed
		}
	}
	if endedAt.Before(cut.runDir) && row.RunDir.Valid {
		trimmed, freed, nFailed := m.trimRunDir(ctx, row)
		if trimmed {
			result.RunDirsTrimmed++
		}
		result.BytesFreed += freed
		failed += nFailed
	}
	if !endedAt.Before(cut.workspace) {
		return failed
	}
	if row.WorkspacePath.Valid {
		removed, freed, err := ownedfs.RemoveOwned(row.WorkspacePath.String, m.workspaceRoot, row.ID)
		if err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", row.WorkspacePath.String, "error", err.Error())
		} else if removed {
			result.WorkspacesRemoved++
			result.BytesFreed += freed
		}
	}
	if row.TempDir.Valid {
		removed, freed, err := ownedfs.RemoveOwned(row.TempDir.String, m.tempRoot, row.ID)
		if err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", row.TempDir.String, "error", err.Error())
		} else if removed {
			result.TempDirsRemoved++
			result.BytesFreed += freed
		}
	}
	return failed
}

// gcInputs removes the input files of every task that closed before cutoff (<run_root>/inputs/<task hex>, read-only
// files in a directory only intake's owner may enter) and the staging dirs an intake left behind.
func (m *Maintenance) gcInputs(ctx context.Context, cutoff time.Time) (freed, failed int, err error) {
	freed, failed, err = m.gcTaskDirs(ctx, "inputs", cutoff)
	if err != nil {
		return 0, 0, err
	}
	stagingFreed, stagingFailed := m.gcStaging(ctx, filepath.Join(m.runRoot, "inputs"))
	return freed + stagingFreed, failed + stagingFailed, nil
}

// gcTaskDirs removes <run_root>/<kind>/<task hex> of every task that closed before cutoff. A directory no task names
// is never touched.
func (m *Maintenance) gcTaskDirs(ctx context.Context, kind string, cutoff time.Time) (freed, failed int, err error) {
	tasks, err := store.New(m.db).TasksClosedBefore(ctx, cutoff.Format(canonicalUTCLayout))
	if err != nil {
		return 0, 0, unavailable("closed_task_" + kind)
	}
	for _, id := range tasks {
		dir := filepath.Join(m.runRoot, kind, strings.ReplaceAll(id, "-", ""))
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil && info.IsDir() {
			size := ownedfs.TreeBytes(dir)
			if err = ownedfs.RemoveTree(dir); err == nil {
				freed += size
			}
		}
		if err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
		}
	}
	return freed, failed, nil
}

// stagingWindow is how long an intake may keep writing into <run_root>/inputs/.staging-*: a staging dir whose last
// change is older was left by a serve that died before its deferred removal.
const stagingWindow = time.Hour

// gcStaging removes the staging dirs under root last changed more than stagingWindow ago. A missing root is none.
func (m *Maintenance) gcStaging(ctx context.Context, root string) (freed, failed int) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", root, "error", err.Error())
		}
		return 0, failed
	}
	before := m.now().Add(-stagingWindow)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), ".staging-") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		info, err := e.Info()
		if err == nil && info.ModTime().Before(before) {
			size := ownedfs.TreeBytes(dir)
			if err = ownedfs.RemoveTree(dir); err == nil {
				freed += size
			}
		}
		if err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
		}
	}
	return freed, failed
}

// gcRunRefs deletes refs/faro/out/<hex> and refs/faro/start/<hex> of every run whose task closed before cutoff, in each
// configured clone already present, then runs git gc --prune=<m.pruneGuard ago> there: a clone not
// yet made (no .git) is skipped, as it can hold no out ref to delete or object to prune; any other
// Stat failure (not ENOENT) counts one failed removal instead, since it confirms nothing about
// the clone. Every failure is logged and counted; nothing here stops the sweep of
// the rest. Each clone's own turn, shared with the worker's fetches, checkouts and pin removals,
// is held for both the deletions and the prune, and every git call bounded by m.gitTimeout.
func (m *Maintenance) gcRunRefs(ctx context.Context, cutoff time.Time) (failed, gcTimeouts int, err error) {
	rows, err := store.New(m.db).RunsOfTasksClosedBefore(ctx, cutoff.Format(canonicalUTCLayout))
	if err != nil {
		return 0, 0, unavailable("closed_task_runs")
	}
	pruneBefore := m.now().UTC().Add(-m.pruneGuard).Format(time.RFC3339)
	opts := gitx.Options{Timeout: m.gitTimeout}
	for _, clone := range m.repoClones {
		if _, err := os.Stat(filepath.Join(clone, ".git")); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				failed++
				slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", clone, "error", err.Error())
			}
			continue
		}
		unlock, err := m.locks.Lock(ctx, clone)
		if err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", clone, "error", err.Error())
			continue
		}
		for _, run := range rows {
			for _, prefix := range []string{"refs/faro/out/", "refs/faro/start/"} {
				if _, err := gitx.Run(ctx, opts, clone, "update-ref", "-d", prefix+strings.ReplaceAll(run, "-", "")); err != nil {
					failed++
					slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", clone, "error", err.Error())
				}
			}
		}
		switch err := m.gitGC(ctx, clone, pruneBefore); {
		case errors.Is(err, errGitGCTimeout):
			// A big clone may need more than timeouts.git_s: nothing was left half done, so GC
			// only says so (the next sweep tries again).
			gcTimeouts++
			slog.WarnContext(ctx, "maintenance_gc_repo_gc_timeout", "path", clone, "timeout_s", int(m.gitTimeout.Seconds()))
		case err != nil:
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", clone, "error", err.Error())
		}
		unlock()
	}
	return failed, gcTimeouts, nil
}

// errGitGCTimeout marks a git gc ended by m.gitTimeout while GC's own context was still live.
var errGitGCTimeout = errors.New("maintenance: git gc timed out")

// gitGC runs git gc --prune=pruneBefore in clone under its own limit, so that a timeout is told
// from any other failure: git is ended by that limit, and the error it returns then says only that
// a signal ended it.
func (m *Maintenance) gitGC(ctx context.Context, clone, pruneBefore string) error {
	limited := ctx
	if m.gitTimeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, m.gitTimeout)
		defer cancel()
	}
	_, err := gitx.Run(limited, gitx.Options{}, clone, "gc", "--prune="+pruneBefore)
	if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
		return errGitGCTimeout
	}
	return err
}

// recordedLogNames returns the raw CLI stderr filenames of runID's recorded
// invocations: inv-<n>.stderr for each invocations row, GC's only source for
// what a run dir's raw logs may be removed. A file merely named like a raw log
// but recording no invocation is never a candidate, and inv-<n>.stdout is the
// run's transcript, never one.
func recordedLogNames(ctx context.Context, db *sql.DB, runID string) ([]string, error) {
	ns, err := store.New(db).StageRunInvocationNumbers(ctx, runID)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ns))
	for _, n := range ns {
		names = append(names, "inv-"+strconv.FormatInt(n, 10)+".stderr")
	}
	return names, nil
}

// removeRawLogs removes each of names, the regular stderr files of dir's recorded
// invocations, counting each removed file and its bytes freed. A named file
// already gone, or not a regular file, is no failure. One file GC cannot
// remove stops nothing else: every other raw log is still tried, each
// failure counted and logged by its own path. Nothing else in dir, the
// manifest and exit code included, is touched.
func removeRawLogs(ctx context.Context, dir string, names []string) (count, bytesFreed, failed int) {
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", path, "error", err.Error())
			continue
		case !info.Mode().IsRegular():
			continue
		}
		if err := os.Remove(path); err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", path, "error", err.Error())
			continue
		}
		count++
		bytesFreed += int(info.Size())
	}
	return count, bytesFreed, failed
}
