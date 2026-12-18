// Package ownedfs holds the paths a run owns or is granted. It removes a
// directory a run owns: the one operation both the worker (right after a run's
// end) and maintenance (past the retention) apply to a run's workspace or temp
// directory, so the owner marker, the root bound and the permission handling
// have one owner. It also names the check of a granted folder (GrantedDir).
// Besides the standard library it depends on contract/decode alone.
package ownedfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/contract/decode"
)

// OwnerFile names the run a workspace or temp directory belongs to, the marker
// the worker's Prepare writes there.
const OwnerFile = ".faro-owner"

// UnderRoot reports path, cleaned, lying lexically under root, cleaned:
// never root itself and never reached through a "..", so a moved root or a
// hand-edited record is left alone rather than treated as ours.
func UnderRoot(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// GrantedDir returns the root that grants path, or why none does: the worker's Prepare asks it before a
// run mounts a client's folder. The rule itself is decode.Granted, which intake asks too, so the two
// cannot disagree.
func GrantedDir(roots []string, path string) (root string, err error) {
	return decode.Granted(roots, path)
}

// readOwner returns the run dir's marker names, empty when it holds none or
// that entry is not a plain file: a marker that cannot be read as a regular
// file is the same as no marker, and the directory it might have named is left
// alone.
func readOwner(dir string) (string, error) {
	path := filepath.Join(dir, OwnerFile)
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

// RemoveOwned removes path when it lies under root and is a real directory
// whose marker holds exactly runID, and reports whether it did and the bytes
// of the regular files it held. A path outside root, not a directory, or owned
// by another run (or unclaimed) is left alone, counted neither removed nor
// failed.
func RemoveOwned(path, root, runID string) (removed bool, freed int, err error) {
	if !UnderRoot(root, path) {
		return false, 0, nil
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	if !info.IsDir() {
		return false, 0, nil
	}
	owner, err := readOwner(path)
	if err != nil {
		return false, 0, err
	}
	if owner != runID {
		return false, 0, nil
	}
	size := TreeBytes(path)
	if err := RemoveTree(path); err != nil {
		return false, 0, err
	}
	return true, size, nil
}

// TreeBytes is the size of the regular files under dir, 0 for what it cannot
// read: it only reports what a removal freed.
func TreeBytes(dir string) int {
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

// RemoveTree removes everything under path (such as a Go module cache: 0555
// directories, 0444 files) and then path itself, adding the owner's write
// bit to every directory it holds before any entry is removed, without
// following a link anywhere in the tree: WalkDir never descends into one,
// and the removal that follows never resolves one either.
func RemoveTree(path string) error {
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return ChmodNoFollow(p, info.Mode().Perm()|0o200)
	})
	if err != nil {
		return err
	}
	return os.RemoveAll(path)
}

// ChmodNoFollow adds mode to a path through a descriptor opened without following a link, so a
// run racing the removal that swapped the entry for a link never has the link's target's mode
// changed (run-isolation: "GC bounds the module caches"; a *os.File's own Chmod, never a call
// that resolves the path again).
func ChmodNoFollow(path string, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Chmod(mode)
}
