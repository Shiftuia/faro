package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/store"
)

// ownerFile names the run a workspace or temp directory belongs to (worker's
// own marker, read here only).
const ownerFile = ".faro-owner"

// gc removes the raw CLI logs of runs ended before cli_log_retention_days,
// and the workspace and temp dir of runs ended before
// workspace_retention_days whose .faro-owner still names them.
// run_dirs_trimmed stays 0: trimming a run dir itself is later work. A path
// GC cannot remove stops nothing else: it is counted and logged by name, and
// the command then fails unavailable with the result it still built. A
// failure reading the candidate rows themselves, before this loop ever
// starts, has no partial removals to report and returns no result at all.
func (m *Maintenance) gc(ctx context.Context) (*contract.MaintenanceResultGC, error) {
	now := m.now().UTC()
	cliCutoff := now.AddDate(0, 0, -m.cfg.CLILogRetentionDays)
	wsCutoff := now.AddDate(0, 0, -m.cfg.WorkspaceRetentionDays)
	// The broader of the two cutoffs selects every candidate; each row is then
	// judged against its own retention.
	broad := cliCutoff
	if wsCutoff.After(broad) {
		broad = wsCutoff
	}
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
		if endedAt.Before(cliCutoff) && row.RunDir.Valid {
			dir := filepath.Join(m.runRoot, row.RunDir.String)
			names, nerr := recordedLogNames(ctx, m.db, row.ID)
			if nerr != nil {
				failed++
				slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", nerr.Error())
			} else {
				n, freed, nFailed := removeRawLogs(ctx, dir, names)
				result.CLILogsRemoved += n
				result.BytesFreed += freed
				failed += nFailed
			}
		}
		if !endedAt.Before(wsCutoff) {
			continue
		}
		if row.WorkspacePath.Valid {
			removed, err := removeOwnedDir(row.WorkspacePath.String, m.workspaceRoot, row.ID)
			if err != nil {
				failed++
				slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", row.WorkspacePath.String, "error", err.Error())
			} else if removed {
				result.WorkspacesRemoved++
			}
		}
		if row.TempDir.Valid {
			removed, err := removeOwnedDir(row.TempDir.String, m.tempRoot, row.ID)
			if err != nil {
				failed++
				slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", row.TempDir.String, "error", err.Error())
			} else if removed {
				result.TempDirsRemoved++
			}
		}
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
	inputsFreed, inputsFailed, err := m.gcInputs(ctx, wsCutoff)
	if err != nil {
		result.RemovalsFailed = &failed
		return &result, err
	}
	result.BytesFreed += inputsFreed
	failed += inputsFailed
	outRefsFailed, err := m.gcRunRefs(ctx, wsCutoff)
	if err != nil {
		result.RemovalsFailed = &failed
		return &result, err
	}
	failed += outRefsFailed
	result.RemovalsFailed = &failed
	if failed > 0 {
		return &result, unavailable("removal_failed")
	}
	return &result, nil
}

// gcInputs removes the input files of every task that closed before cutoff: <run_root>/inputs/<task hex>, read-only
// files in a directory only intake's owner may enter. A directory no task names is never touched.
func (m *Maintenance) gcInputs(ctx context.Context, cutoff time.Time) (freed, failed int, err error) {
	tasks, err := store.New(m.db).TasksClosedBefore(ctx, cutoff.Format(canonicalUTCLayout))
	if err != nil {
		return 0, 0, unavailable("closed_task_inputs")
	}
	root := filepath.Join(m.runRoot, "inputs")
	for _, id := range tasks {
		dir := filepath.Join(root, strings.ReplaceAll(id, "-", ""))
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil && info.IsDir() {
			size := treeBytes(dir)
			if err = removeTree(dir); err == nil {
				freed += size
			}
		}
		if err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
		}
	}
	stagingFreed, stagingFailed := m.gcStaging(ctx, root)
	return freed + stagingFreed, failed + stagingFailed, nil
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
			size := treeBytes(dir)
			if err = removeTree(dir); err == nil {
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

// treeBytes is the size of the regular files under dir, 0 for what it cannot read: it only reports what GC freed.
func treeBytes(dir string) int {
	total := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			total += int(info.Size())
		}
		return nil
	})
	return total
}

// gcRunRefs deletes refs/faro/out/<hex> and refs/faro/start/<hex> of every run whose task closed before cutoff, in each
// configured clone already present, then runs git gc --prune=<m.pruneGuard ago> there: a clone not
// yet made (no .git) is skipped, as it can hold no out ref to delete or object to prune; any other
// Stat failure (not ENOENT) counts one failed removal instead, since it confirms nothing about
// the clone. Every failure is logged and counted; nothing here stops the sweep of
// the rest. Each clone's own turn, shared with the worker's fetches, checkouts and pin removals,
// is held for both the deletions and the prune, and every git call bounded by m.gitTimeout.
func (m *Maintenance) gcRunRefs(ctx context.Context, cutoff time.Time) (int, error) {
	rows, err := store.New(m.db).RunsOfTasksClosedBefore(ctx, cutoff.Format(canonicalUTCLayout))
	if err != nil {
		return 0, unavailable("closed_task_runs")
	}
	failed := 0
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
		if _, err := gitx.Run(ctx, opts, clone, "gc", "--prune="+pruneBefore); err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", clone, "error", err.Error())
		}
		unlock()
	}
	return failed, nil
}

// recordedLogNames returns the raw CLI log filenames of runID's recorded
// invocations: inv-<n>.stdout and inv-<n>.stderr for each invocations row,
// GC's only source for what a run dir's raw logs may be removed. A file
// merely named like a raw log but recording no invocation is never a
// candidate.
func recordedLogNames(ctx context.Context, db *sql.DB, runID string) ([]string, error) {
	ns, err := store.New(db).StageRunInvocationNumbers(ctx, runID)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ns)*2)
	for _, n := range ns {
		prefix := "inv-" + strconv.FormatInt(n, 10)
		names = append(names, prefix+".stdout", prefix+".stderr")
	}
	return names, nil
}

// removeRawLogs removes each of names, the regular files of dir's recorded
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

// underRoot reports path, cleaned, lying lexically under root, cleaned:
// never root itself and never reached through a "..", so a moved root or a
// hand-edited record is left alone rather than treated as GC's own.
func underRoot(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readOwner returns the run dir's .faro-owner names, empty when it holds
// none or that entry is not a plain file: a marker GC cannot read as a
// regular file is the same as no marker, and the directory it might have
// named is left alone.
func readOwner(dir string) (string, error) {
	path := filepath.Join(dir, ownerFile)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// removeOwnedDir removes path when it lies under root and is a real
// directory whose .faro-owner holds exactly runID, and reports whether it
// did. A path outside root, not a directory, or owned by another run (or
// unclaimed) is left alone, counted neither removed nor failed.
func removeOwnedDir(path, root, runID string) (bool, error) {
	if !underRoot(root, path) {
		return false, nil
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	owner, err := readOwner(path)
	if err != nil {
		return false, err
	}
	if owner != runID {
		return false, nil
	}
	if err := removeTree(path); err != nil {
		return false, err
	}
	return true, nil
}

// removeTree removes everything under path (such as a Go module cache: 0555
// directories, 0444 files) and then path itself, adding the owner's write
// bit to every directory it holds before any entry is removed, without
// following a link anywhere in the tree: WalkDir never descends into one,
// and the removal that follows never resolves one either.
func removeTree(path string) error {
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return chmodNoFollow(p, info.Mode().Perm()|0o200)
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(path)
}

// chmodNoFollow adds mode to a path through a descriptor opened without following a link, so a
// run racing GC that swapped the entry for a link never has the link's target's mode changed
// (run-isolation: "GC bounds the module caches"; a *os.File's own Chmod, never a call that
// resolves the path again).
func chmodNoFollow(path string, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Chmod(mode)
}
