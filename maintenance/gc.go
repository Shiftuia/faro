package maintenance

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Shiftuia/faro/contract"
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
			n, freed, err := removeRawLogs(dir)
			result.CLILogsRemoved += n
			result.BytesFreed += freed
			if err != nil {
				failed++
				slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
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
	result.RemovalsFailed = &failed
	if failed > 0 {
		return &result, unavailable("removal_failed")
	}
	return &result, nil
}

// removeRawLogs deletes the regular files inv-<digits>.stdout and
// inv-<digits>.stderr directly in dir, counting each removed file and its
// bytes; a missing dir is skipped. Nothing else in dir, the manifest and exit
// code included, is touched.
func removeRawLogs(dir string) (count, bytesFreed int, err error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !isRawLogName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return count, bytesFreed, err
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return count, bytesFreed, err
		}
		count++
		bytesFreed += int(info.Size())
	}
	return count, bytesFreed, nil
}

// isRawLogName reports the exact form inv-<digits>.stdout or
// inv-<digits>.stderr: a run's raw CLI log, never its manifest or exit code.
func isRawLogName(name string) bool {
	rest, ok := strings.CutPrefix(name, "inv-")
	if !ok {
		return false
	}
	digits, ok := strings.CutSuffix(rest, ".stdout")
	if !ok {
		digits, ok = strings.CutSuffix(rest, ".stderr")
	}
	return ok && digits != "" && isDigits(digits)
}

// removeOwnedDir removes path when it is a real directory inside root whose
// .faro-owner holds exactly runID, and reports whether it did. A path outside
// root, not a directory, or owned by another run (or unclaimed) is left alone.
func removeOwnedDir(path, root, runID string) (bool, error) {
	if !insideRoot(path, root) {
		return false, nil
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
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
	if err := removeReadOnlyTree(path); err != nil {
		return false, err
	}
	return true, nil
}

// removeReadOnlyTree removes dir and everything under it, such as a Go
// module cache (0555 directories, 0444 files): it opens each directory it
// descends into O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC and makes it writable
// through that same descriptor (fchmod, immune to the path being replaced
// afterward) before touching its entries, so a read-only tree still comes
// out. A child directory is opened through openat on its parent's own
// descriptor, never by reconstructing dir's path, so a directory entry is
// never followed even if it is replaced by a symlink between the readdir and
// the descent; a plain file or symlink entry is unlinked directly, which
// likewise never follows it. One entry GC cannot remove or recurse into
// stops nothing else in its directory: every sibling is still tried, and the
// first error is what removeReadOnlyTree returns; that entry's .faro-owner,
// if it holds one, is unlinked only once every other entry is gone, so a
// directory removeReadOnlyTree could not fully empty keeps naming its owner.
// It chmods nothing above dir itself, so a link elsewhere on the host and
// dir's own parent are both left as they were.
func removeReadOnlyTree(dir string) error {
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), dir)
	defer func() { _ = f.Close() }()
	if err := unix.Fchmod(fd, 0o700); err != nil {
		return err
	}
	if err := emptyDir(f, fd); err != nil {
		return err
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// emptyDir removes every entry of the directory open as f (descriptor fd),
// deferring its own .faro-owner to last, and continues past a failed entry
// to try every other one, returning the first error it met.
func emptyDir(f *os.File, fd int) error {
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	var firstErr error
	var owner fs.DirEntry
	for _, e := range entries {
		if e.Name() == ownerFile {
			owner = e
			continue
		}
		if err := removeTreeEntry(fd, e); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return firstErr
	}
	if owner != nil {
		if err := unix.Unlinkat(fd, owner.Name(), 0); err != nil {
			return err
		}
	}
	return nil
}

// removeTreeEntry removes one directory entry held open as parentFd, through
// openat/unlinkat on that descriptor alone: a real subdirectory is opened,
// made writable and emptied before its own entry is unlinked; anything else,
// a symlink included, is unlinked directly without ever being followed.
func removeTreeEntry(parentFd int, e fs.DirEntry) error {
	if !e.IsDir() {
		return unix.Unlinkat(parentFd, e.Name(), 0)
	}
	childFd, err := unix.Openat(parentFd, e.Name(), unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(childFd), e.Name())
	defer func() { _ = f.Close() }()
	if err := unix.Fchmod(childFd, 0o700); err != nil {
		return err
	}
	if err := emptyDir(f, childFd); err != nil {
		return err
	}
	return unix.Unlinkat(parentFd, e.Name(), unix.AT_REMOVEDIR)
}

// insideRoot reports a cleaned path that lies inside root.
func insideRoot(path, root string) bool {
	path, root = filepath.Clean(path), filepath.Clean(root)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readOwner returns the run a directory's .faro-owner names, empty when it
// holds none.
func readOwner(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ownerFile))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}
