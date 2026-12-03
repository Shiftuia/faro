package prepare

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/Shiftuia/faro/contract"
)

// tempNames is how many names of other runs a temp directory may collide with.
const tempNames = 16

// TempDir returns the run's temp directory, making it on first use: a short path
// on disk under the run's temp root, so that Unix sockets fit, owned through a
// file naming the run. A root out of inodes puts it in the run directory instead.
func TempDir(job contract.Job) (string, error) {
	id := string(job.StageRunID)
	fallback := filepath.Join(string(job.Paths.RunDir), "tmp")
	if owned, err := ownsTemp(fallback, id); err != nil || owned {
		return fallback, err
	}
	root, err := TempRoot(job)
	if err != nil {
		return "", err
	}
	if err := OwnDirs(root); err != nil {
		return "", errors.New("worker/prepare: temp root: " + err.Error())
	}
	for n := range tempNames {
		sum := sha256.Sum256([]byte(id + strconv.Itoa(n)))
		path := filepath.Join(root, "t"+hex.EncodeToString(sum[:4]))
		err := os.Mkdir(path, 0o700)
		switch {
		case err == nil:
			return path, claim(path, id)
		case errors.Is(err, syscall.ENOSPC):
			return fallback, claimFallback(fallback, id)
		case !errors.Is(err, fs.ErrExist):
			return "", errors.New("worker/prepare: temp directory: " + err.Error())
		}
		if owned, err := ownsTemp(path, id); err != nil || owned {
			return path, err
		}
	}
	return "", errors.New("worker/prepare: no free temp directory for run " + id)
}

// ownsTemp reports a directory at path that the run owns.
func ownsTemp(path, run string) (bool, error) {
	if own, err := IsDir(path); err != nil || !own {
		return false, err
	}
	owner, err := readOwner(path)
	return owner == run, err
}

// claimFallback takes the temp directory inside the run directory, unless
// another run's marker is in it.
func claimFallback(path, run string) error {
	if err := OwnDirs(path); err != nil {
		return errors.New("worker/prepare: temp directory: " + err.Error())
	}
	switch owner, err := readOwner(path); {
	case err != nil:
		return err
	case owner == run:
		return nil
	case owner != "":
		return errors.New("worker/prepare: temp directory " + path + " belongs to run " + owner)
	default:
		return claim(path, run)
	}
}
