package prepare

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// TempDir returns the run's temp directory, making it on first use with
// os.MkdirTemp under the run's temp root (a short path on disk, so Unix
// sockets fit), owned through a file naming the run and recorded beside the
// run's temp-root choice (tempFile), so a later read of a prepared run finds
// the same directory. A root that refuses a new directory fails outright:
// nothing stands in for it.
func TempDir(job contract.Job) (string, error) {
	id := string(job.StageRunID)
	path := filepath.Join(string(job.Paths.RunDir), tempFile)
	var record tempRecord
	found, err := readJSON(path, &record)
	if err != nil {
		return "", err
	}
	if found && record.Dir != "" {
		owned, err := ownsTemp(record.Dir, id)
		if err != nil {
			return "", err
		}
		if !owned {
			return "", errors.New("worker/prepare: temp directory " + record.Dir + " is not run " + id + "'s")
		}
		return record.Dir, nil
	}
	root, err := TempRoot(job)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("worker/prepare: temp root: %w", err)
	}
	dir, err := os.MkdirTemp(root, "t")
	if err != nil {
		return "", fmt.Errorf("worker/prepare: temp directory: %w", err)
	}
	if err := claim(dir, id); err != nil {
		return "", err
	}
	record.Dir = dir
	return dir, writeJSON(path, record)
}

// ownsTemp reports a directory at path that the run owns.
func ownsTemp(path, run string) (bool, error) {
	own, err := isDir(path)
	if err != nil || !own {
		return false, err
	}
	owner, err := readOwner(path)
	return owner == run, err
}
