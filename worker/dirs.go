package worker

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// ownerFile names the run a workspace or temp directory belongs to.
const ownerFile = ".faro-owner"

// isDir reports a directory that is really at path: neither a missing path, nor a
// link to a directory, nor one reached through a link.
func isDir(path string) (bool, error) { return realDir(filepath.Clean(path), false) }

// realDir walks a clean path from the root, since a link anywhere on the way puts
// what is written under it somewhere else. A link directly under the root is the
// exception: that is the operating system's own layout. With create it makes the
// missing levels one at a time, so that nothing is made behind a link.
func realDir(path string, create bool) (bool, error) {
	parent := filepath.Dir(path)
	if parent == path {
		return true, nil
	}
	if own, err := realDir(parent, create); err != nil || !own {
		return false, err
	}
	info, err := os.Lstat(path)
	if create && errors.Is(err, fs.ErrNotExist) {
		if err = os.Mkdir(path, 0o700); err == nil || errors.Is(err, fs.ErrExist) {
			info, err = os.Lstat(path)
		}
	}
	if err == nil && info.Mode()&fs.ModeSymlink != 0 && filepath.Dir(parent) == parent {
		info, err = os.Stat(path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker: %w", err)
	}
	return info.IsDir(), nil
}

// areDirs reports that every one of paths is a directory.
func areDirs(paths ...string) (bool, error) {
	for _, path := range paths {
		if own, err := isDir(path); err != nil || !own {
			return false, err
		}
	}
	return true, nil
}

// ownDirs makes the missing ones of dirs, outermost first, and refuses anything
// else in their place or above them, a link above all: faro writes only into
// directories that really are where a job names them.
func ownDirs(dirs ...string) error {
	for _, dir := range dirs {
		own, err := realDir(filepath.Clean(dir), true)
		if err != nil {
			return fmt.Errorf("worker: directory: %w", err)
		}
		if !own {
			return errors.New("worker: " + dir + " is not a directory reached without a link")
		}
	}
	return nil
}

// hasRunDir reports that the run directory and the one holding it are there as
// directories. Nothing is read from or written into any other.
func hasRunDir(job contract.Job) (bool, error) {
	runDir := string(job.Paths.RunDir)
	return areDirs(filepath.Dir(runDir), runDir)
}

// claimWorkspace makes the job's workspace and marks it as the run's before
// anything is put into it, so that it can be attributed whenever faro dies. One
// that another run owns, or that holds files nobody claimed, is refused.
func claimWorkspace(job contract.Job) error {
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	if err := ownDirs(filepath.Dir(workspace), workspace); err != nil {
		return err
	}
	owner, err := readOwner(workspace)
	switch {
	case err != nil:
		return err
	case owner == run:
		return nil
	case owner != "":
		return errors.New("worker: workspace " + workspace + " belongs to run " + owner)
	}
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return fmt.Errorf("worker: workspace: %w", err)
	}
	for _, entry := range entries {
		// A claim that died half-way leaves only its staged file.
		if !strings.HasPrefix(entry.Name(), stagedPrefix) {
			return errors.New("worker: workspace " + workspace + " holds files no run claimed")
		}
	}
	return claim(workspace, run)
}

// ownsWorkspace checks that the workspace is still the run's own.
func ownsWorkspace(job contract.Job) error {
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	own, err := areDirs(filepath.Dir(workspace), workspace)
	if err != nil {
		return err
	}
	var owner string
	if own {
		if owner, err = readOwner(workspace); err != nil {
			return err
		}
	}
	if owner != run {
		return errors.New("worker: workspace " + workspace + " is not the directory run " + run + " claimed")
	}
	return nil
}

// claim marks dir as the run's. It never replaces a marker.
func claim(dir, run string) error {
	return createFile(filepath.Join(dir, ownerFile), []byte(run))
}

// readOwner returns the run a directory belongs to, empty when none claimed it.
func readOwner(dir string) (string, error) {
	path := filepath.Join(dir, ownerFile)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("worker: owner: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("worker: owner: " + path + " is not a regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("worker: owner: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}
