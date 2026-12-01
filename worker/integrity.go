package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/contract"
)

// workspaceSnapshotFile records, once a read-only agent workspace is checked
// out (role skills live under `<run dir>/cli/skills`, never in the checkout,
// ADR 0029), every file Prepare left; checked again after the run's turns,
// it is this worker's own evidence that an isolated run's read-only mount
// held. A container's own mount is the enforcement; this is defence in depth,
// and is kept only for a run a container isolates.
const workspaceSnapshotFile = "workspace-snapshot.json"

// workspaceEntry is one entry of a snapshot, comparable as a whole: any
// difference, an added, removed, remoded, retargeted or recontented entry,
// is a deviation. The workspace root itself is entry ".", so that its own
// mode and existence are covered too.
type workspaceEntry struct {
	Path     string `json:"path"`
	Dir      bool   `json:"dir,omitempty"`
	Symlink  string `json:"symlink,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	FileMode uint32 `json:"mode"`
}

type workspaceSnapshot struct {
	Entries []workspaceEntry `json:"entries"`
}

// snapshotWorkspace records a run's read-only workspace once Prepare has
// completely filled it, for an agent job a container isolates. Any other job
// leaves nothing to check later.
func (w *Worker) snapshotWorkspace(job contract.Job) error {
	if !isolatedReadOnly(w.deps.AgentRuntime, job) {
		return nil
	}
	entries, err := snapshotTree(string(job.Paths.Workspace))
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(string(job.Paths.RunDir), workspaceSnapshotFile), workspaceSnapshot{Entries: entries})
}

// checkoutClean reports whether an isolated read-only workspace still reads
// exactly as Prepare left it. A job this worker never isolates read-only has
// nothing to check. A missing baseline, where one must have been taken, and a
// workspace root that is gone are both a deviation, never read as clean
// (INV-3): nothing lets evidence of a violation make the violation invisible.
func (w *Worker) checkoutClean(job contract.Job) (bool, error) {
	if !isolatedReadOnly(w.deps.AgentRuntime, job) {
		return true, nil
	}
	var baseline workspaceSnapshot
	found, err := readJSON(filepath.Join(string(job.Paths.RunDir), workspaceSnapshotFile), &baseline)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	now, err := snapshotTree(string(job.Paths.Workspace))
	if err != nil {
		return false, err
	}
	return slices.Equal(baseline.Entries, now), nil
}

// isolatedReadOnly reports an agent job whose turns a container isolates and
// whose stage grants only read-only permission.
func isolatedReadOnly(runtime AgentRuntime, job contract.Job) bool {
	agent := job.Spec.Agent
	return runtime != nil && agent != nil &&
		len(agent.Permissions) == 1 && agent.Permissions[0] == contract.PermissionRo
}

// snapshotTree walks root, reporting the root itself as "." and every entry
// under it, hashing a regular file's content and recording a symlink's
// target rather than following it, sorted for a stable comparison. A root
// that is not there has no entries at all, distinct from any real workspace.
func snapshotTree(root string) ([]workspaceEntry, error) {
	rootInfo, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rootEntry, err := snapshotEntry(root, ".", rootInfo)
	if err != nil {
		return nil, err
	}
	out := []workspaceEntry{rootEntry}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry, err := snapshotEntry(path, rel, info)
		if err != nil {
			return err
		}
		out = append(out, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b workspaceEntry) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// snapshotEntry is the comparable entry of path, named rel, whose fs.FileInfo
// (not followed through a symlink) is info.
func snapshotEntry(path, rel string, info fs.FileInfo) (workspaceEntry, error) {
	entry := workspaceEntry{Path: rel, FileMode: uint32(info.Mode().Perm())}
	switch mode := info.Mode(); {
	case mode&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return entry, err
		}
		entry.Symlink = target
	case mode.IsDir():
		entry.Dir = true
	case mode.IsRegular():
		sum, err := hashFile(path)
		if err != nil {
			return entry, err
		}
		entry.SHA256 = sum
	}
	return entry, nil
}

// hashFile is the SHA-256 digest of a regular file's content, read without
// following a link put in its place.
func hashFile(path string) (string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
