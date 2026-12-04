package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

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
				n, freed, nFailed, err := removeRawLogs(ctx, m.runRoot, dir, names)
				result.CLILogsRemoved += n
				result.BytesFreed += freed
				failed += nFailed
				if err != nil {
					failed++
					slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", dir, "error", err.Error())
				}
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
	outRefsFailed, err := m.gcOutRefs(ctx, wsCutoff)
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

// gcOutRefs deletes refs/faro/out/<hex> of every run whose task closed before cutoff, in each
// configured clone already present, then runs git gc --prune=<m.pruneGuard ago> there: a clone not
// yet made (no .git) is skipped, as it can hold no out ref to delete or object to prune; any other
// Stat failure (not ENOENT) counts one failed removal instead, since it confirms nothing about
// the clone. Every failure is logged and counted; nothing here stops the sweep of
// the rest. Each clone's own turn, shared with the worker's fetches, checkouts and pin removals,
// is held for both the deletions and the prune, and every git call bounded by m.gitTimeout.
func (m *Maintenance) gcOutRefs(ctx context.Context, cutoff time.Time) (int, error) {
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
			ref := "refs/faro/out/" + strings.ReplaceAll(run, "-", "")
			if _, err := gitx.Run(ctx, opts, clone, "update-ref", "-d", ref); err != nil {
				failed++
				slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", clone, "error", err.Error())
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

// removeRawLogs deletes each of names, the regular files of dir's recorded
// invocations (walked from root so a link at dir, or above it, is never
// followed), counting each removed file and its bytes freed. A dir a link
// blocks, or that does not exist, is skipped like any other candidate GC
// decided against from its own records; a named file already gone is the
// same, not a failure. One file GC cannot remove stops nothing else in dir:
// every other raw log is still tried, each failure counted and logged by its
// own path. Nothing else in dir, the manifest and exit code included, is
// touched.
func removeRawLogs(ctx context.Context, root, dir string, names []string) (count, bytesFreed, failed int, err error) {
	dirFd, parentFd, _, ok, err := walkNoLinks(root, dir)
	if err != nil {
		return 0, 0, 0, err
	}
	if !ok {
		return 0, 0, 0, nil
	}
	defer func() { _ = unix.Close(parentFd) }()
	defer func() { _ = unix.Close(dirFd) }()
	for _, name := range names {
		path := filepath.Join(dir, name)
		var st unix.Stat_t
		if err := unix.Fstatat(dirFd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", path, "error", err.Error())
			continue
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG {
			continue
		}
		if err := unix.Unlinkat(dirFd, name, 0); err != nil {
			failed++
			slog.WarnContext(ctx, "maintenance_gc_removal_failed", "path", path, "error", err.Error())
			continue
		}
		count++
		bytesFreed += int(st.Size)
	}
	return count, bytesFreed, failed, nil
}

// removeOwnedDir removes path when it is a real directory inside root,
// walked there without following a link at any component, whose
// .faro-owner holds exactly runID, and reports whether it did. A path
// outside root, blocked by a link, not a directory, or owned by another run
// (or unclaimed) is left alone.
func removeOwnedDir(path, root, runID string) (bool, error) {
	dirFd, parentFd, leaf, ok, err := walkNoLinks(root, path)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	defer func() { _ = unix.Close(parentFd) }()
	owner, err := readOwner(dirFd)
	if err != nil {
		_ = unix.Close(dirFd)
		return false, err
	}
	if owner != runID {
		_ = unix.Close(dirFd)
		return false, nil
	}
	if err := removeReadOnlyTree(dirFd, parentFd, leaf); err != nil {
		return false, err
	}
	return true, nil
}

// openRootNoLinks opens root, which must be absolute, by walking there from /
// component by component through openat with O_NOFOLLOW, so a symlink
// anywhere in root's own path, not just its final component, is never
// followed; open(root, O_NOFOLLOW) alone would still follow one at any
// component but the last. Unlike a candidate walkNoLinks later finds blocked,
// a link in the configured root itself is never "nothing there": the caller
// reports it as a failed removal.
func openRootNoLinks(root string) (int, error) {
	fd, err := unix.Open("/", unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("maintenance: open /: %w", err)
	}
	trimmed := strings.Trim(filepath.Clean(root), string(filepath.Separator))
	for _, seg := range strings.Split(trimmed, string(filepath.Separator)) {
		if seg == "" {
			continue
		}
		child, oerr := unix.Openat(fd, seg, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if oerr != nil {
			return -1, fmt.Errorf("maintenance: root %s: %w", root, oerr)
		}
		fd = child
	}
	return fd, nil
}

// walkNoLinks opens path, known to lie under root, by walking there
// component by component through openat with O_NOFOLLOW from root alone, so
// a symlink anywhere between root and path, including at path itself, is
// never followed. ok is false, with no error, when a link, a
// missing component or a non-directory blocks the walk below root: GC then
// leaves path exactly as it found it, the same as if nothing were there; root
// itself unreachable without following a link is a different thing and comes
// back as a non-nil err instead. parentFd is the open directory
// holding path's own entry, kept open so the entry can later be removed by
// that same descriptor rather than a second path-based lookup a symlink
// swapped in between could redirect; the caller closes both fds.
func walkNoLinks(root, path string) (dirFd, parentFd int, leaf string, ok bool, err error) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return -1, -1, "", false, nil
	}
	fd, err := openRootNoLinks(root)
	if err != nil {
		return -1, -1, "", false, err
	}
	segments := strings.Split(rel, string(filepath.Separator))
	parent := fd
	for i, seg := range segments {
		childFd, oerr := unix.Openat(parent, seg, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if oerr != nil {
			_ = unix.Close(parent)
			if blocked(oerr) {
				return -1, -1, "", false, nil
			}
			return -1, -1, "", false, oerr
		}
		if i == len(segments)-1 {
			return childFd, parent, seg, true, nil
		}
		_ = unix.Close(parent)
		parent = childFd
	}
	return -1, -1, "", false, nil
}

// blocked reports a walkNoLinks step GC treats as the path simply not being
// there: a symlink in its way, a missing component, or one that is not a
// directory.
func blocked(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR)
}

// removeReadOnlyTree removes everything under the directory open as fd
// (such as a Go module cache: 0555 directories, 0444 files) and then fd
// itself, named leaf in parentFd. It opens each directory it descends into
// O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC and adds only the owner's write bit
// (fchmod, immune to the path being replaced afterward) before touching its
// entries, so a read-only tree still comes out and a directory GC keeps
// never loses any bit but that one. A child directory is opened
// through openat on its parent's own descriptor, never by reconstructing a
// path, so a directory entry is never followed even if it is replaced by a
// symlink between the readdir and the descent; a plain file or symlink entry
// is unlinked directly, which likewise never follows it. One entry
// removeReadOnlyTree cannot remove or recurse into stops nothing else in its
// directory: every sibling is still tried, and the first error is what it
// returns.
//
// fd's own .faro-owner is never removed until a trial removal of fd itself
// shows the parent will let it go: only then does fd hold nothing else, so
// the directory and its marker go together, and a parent GC cannot write to
// never loses a marker for a directory that is still there.
func removeReadOnlyTree(fd, parentFd int, leaf string) error {
	f := os.NewFile(uintptr(fd), leaf)
	defer func() { _ = f.Close() }()
	if err := addOwnerWrite(fd); err != nil {
		return err
	}
	if err := emptyDir(f, fd, true); err != nil {
		return err
	}
	switch err := unix.Unlinkat(parentFd, leaf, unix.AT_REMOVEDIR); {
	case err == nil:
		return nil
	case errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.EEXIST):
		if err := unix.Unlinkat(fd, ownerFile, 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return unix.Unlinkat(parentFd, leaf, unix.AT_REMOVEDIR)
	default:
		return err
	}
}

// emptyDir removes every entry of the directory open as f (descriptor fd),
// skipping its own .faro-owner when top (removeReadOnlyTree removes that one
// only once fd itself is otherwise ready to go); a directory or file of that
// name found deeper, top false, is ordinary. It continues past a
// failed entry to try every other one, returning the first error it met.
func emptyDir(f *os.File, fd int, top bool) error {
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	var firstErr error
	for _, e := range entries {
		if top && e.Name() == ownerFile {
			continue
		}
		if err := removeTreeEntry(fd, e); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// removeTreeEntry removes one directory entry held open as parentFd, through
// openat/unlinkat on that descriptor alone: a real subdirectory is opened,
// given the owner's write bit and emptied before its own entry is removed;
// anything else, a symlink included, is unlinked directly without ever being
// followed.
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
	if err := addOwnerWrite(childFd); err != nil {
		return err
	}
	if err := emptyDir(f, childFd, false); err != nil {
		return err
	}
	return unix.Unlinkat(parentFd, e.Name(), unix.AT_REMOVEDIR)
}

// addOwnerWrite adds the owner's write bit to the directory open as fd,
// keeping every other bit: a directory GC cannot fully empty, and so
// keeps, differs from before only by that one bit.
func addOwnerWrite(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	return unix.Fchmod(fd, uint32(st.Mode&0o7777)|0o200)
}

// readOwner returns the run the directory open as fd's .faro-owner names,
// empty when it holds none or that entry is itself a link: GC never follows
// one, so a marker it cannot read as a plain file is the same as no
// marker at all, and the directory it might have named is left alone.
// O_NONBLOCK keeps a marker an agent replaced with a named pipe, not just a
// link to one, from ever blocking this open on a writer that never comes.
func readOwner(fd int) (string, error) {
	ownerFd, err := unix.Openat(fd, ownerFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ELOOP) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(ownerFd), ownerFile)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(ownerFd, &st); err != nil {
		return "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return "", nil
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}
