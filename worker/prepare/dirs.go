package prepare

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// ownerFile names the run a workspace or temp directory belongs to: harvest.OwnerFile, so the
// harvest and Prepare agree on the one file enumeration and staging both leave out.
const ownerFile = harvest.OwnerFile

// isDir reports a directory at path, false for one missing.
func isDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker/prepare: %w", err)
	}
	return info.IsDir(), nil
}

// HasRunDir reports that the run directory is there as a directory. Nothing
// is read from or written into any other.
func HasRunDir(job contract.Job) (bool, error) {
	return isDir(string(job.Paths.RunDir))
}

// ClaimWorkspace makes the job's workspace and marks it as the run's before
// anything is put into it, so that it can be attributed whenever faro dies. One
// that another run owns, or that holds files nobody claimed, is refused.
func ClaimWorkspace(job contract.Job) error {
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		return fmt.Errorf("worker/prepare: workspace: %w", err)
	}
	owner, err := readOwner(workspace)
	switch {
	case err != nil:
		return err
	case owner == run:
		return nil
	case owner != "":
		return errors.New("worker/prepare: workspace " + workspace + " belongs to run " + owner)
	}
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return fmt.Errorf("worker/prepare: workspace: %w", err)
	}
	for _, entry := range entries {
		// A claim that died half-way leaves only its staged file.
		if !strings.HasPrefix(entry.Name(), stagedPrefix) {
			return errors.New("worker/prepare: workspace " + workspace + " holds files no run claimed")
		}
	}
	return claim(workspace, run)
}

// OwnsWorkspace checks that the workspace is still the run's own.
func OwnsWorkspace(job contract.Job) error {
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	own, err := isDir(workspace)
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
		return errors.New("worker/prepare: workspace " + workspace + " is not the directory run " + run + " claimed")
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
		return "", fmt.Errorf("worker/prepare: owner: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("worker/prepare: owner: " + path + " is not a regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("worker/prepare: owner: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}
