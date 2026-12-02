package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/Shiftuia/faro/contract"
)

const (
	tempEnv = "TMPDIR"
	// tempNames is how many names of other runs a temp directory may collide with.
	tempNames = 16
)

// errStopped ends a Prepare that the run's stop overtook.
var errStopped = errors.New("worker: the run's stop came before its Prepare completed")

// isPrepared reports whether a run's Prepare completed: the job is its last file.
func isPrepared(job contract.Job) (bool, error) {
	if own, err := hasRunDir(job); err != nil || !own {
		return false, err
	}
	return exists(filepath.Join(string(job.Paths.RunDir), jobFile))
}

// prepare makes the run directory, temp directory, workspace, prompt and, last,
// job.json. An earlier attempt's completed Prepare is only checked and left as it
// is, so the prompt a run started with never changes.
func (h *handling) prepare(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	if err := ownDirs(filepath.Dir(runDir), runDir); err != nil {
		return err
	}
	if err := os.Chmod(runDir, 0o700); err != nil {
		return fmt.Errorf("worker: run directory: %w", err)
	}
	done, err := isPrepared(job)
	if err != nil {
		return err
	}
	if done {
		if _, err := tempDir(job); err != nil {
			return err
		}
		return ownsWorkspace(job)
	}
	adapter, err := adapterFor(job)
	if err != nil {
		return err
	}
	pins, err := h.prepareWorkspace(ctx, job)
	// The pins serve the checkout and the repo contracts, and go with this Prepare.
	defer h.w.dropPins(ctx, job, pins)
	if err != nil {
		return err
	}
	if err := h.chooseTempRoot(ctx, job, pins); err != nil {
		return err
	}
	if _, err := tempDir(job); err != nil {
		return err
	}
	prompt, err := adapter.Prompt(ctx, job, h.w.deps.Instructions, pins)
	if err != nil {
		return err
	}
	// The baseline is taken once the workspace is completely filled and the
	// pinned role and stage instructions are resolved.
	if err := h.w.snapshotWorkspace(job); err != nil {
		return err
	}
	if prompt != nil {
		if err := writeFile(filepath.Join(runDir, promptFile), prompt); err != nil {
			return err
		}
	}
	raw, err := encode(job)
	if err != nil {
		return err
	}
	// The unit reads the job strictly, so one it would refuse is never written.
	if _, err := decodeAs[contract.Job]("faro/job.v1", raw); err != nil {
		return fmt.Errorf("worker: job: %w", err)
	}
	return h.publishJob(ctx, runDir, raw)
}

// publishJob writes job.json under the run's spawn mutex: once a stop has passed
// it, a run that is not prepared stays so.
func (h *handling) publishJob(ctx context.Context, runDir string, raw []byte) error {
	unlock, err := h.fence.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if h.fence.stopped {
		return errStopped
	}
	return writeFile(filepath.Join(runDir, jobFile), raw)
}

// prepareWorkspace claims the workspace, fills it and returns the pins it was
// filled at, which the repo contracts are read at too. A dir workspace (a
// deliver job) builds no checkout; it only makes sure its target's clone
// exists, which its Deliverer fetches and reads at its own pin.
func (h *handling) prepareWorkspace(ctx context.Context, job contract.Job) (Pins, error) {
	switch job.WorkspaceKind {
	case contract.WorkspaceKindDir:
		if err := claimWorkspace(job); err != nil {
			return nil, err
		}
		for _, repo := range job.Repos {
			remote := h.w.deps.Repos[repo.RepoID].Remote
			if remote == "" {
				return nil, errors.New("worker: repo " + string(repo.RepoID) + " has no declared remote")
			}
			if err := h.w.ensureClone(ctx, repo, remote); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet:
		if err := claimWorkspace(job); err != nil {
			return nil, err
		}
		pins, err := h.w.pinRepos(ctx, job)
		if err != nil {
			return nil, err
		}
		// The checkout gets a copy: it cannot change what the contracts are read at.
		if err := h.w.deps.Checkout(ctx, job, maps.Clone(pins)); err != nil {
			return pins, fmt.Errorf("worker: checkout: %w", err)
		}
		return pins, ownsWorkspace(job)
	default:
		return nil, errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
}

// tempDir returns the run's temp directory, making it on first use: a short path
// on disk under the run's temp root, so that Unix sockets fit, owned through a
// file naming the run. A root out of inodes puts it in the run directory instead.
func tempDir(job contract.Job) (string, error) {
	id := string(job.StageRunID)
	fallback := filepath.Join(string(job.Paths.RunDir), "tmp")
	if owned, err := ownsTemp(fallback, id); err != nil || owned {
		return fallback, err
	}
	root, err := tempRoot(job)
	if err != nil {
		return "", err
	}
	if err := ownDirs(root); err != nil {
		return "", fmt.Errorf("worker: temp root: %w", err)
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
			return "", fmt.Errorf("worker: temp directory: %w", err)
		}
		if owned, err := ownsTemp(path, id); err != nil || owned {
			return path, err
		}
	}
	return "", errors.New("worker: no free temp directory for run " + id)
}

// ownsTemp reports a directory at path that the run owns.
func ownsTemp(path, run string) (bool, error) {
	if own, err := isDir(path); err != nil || !own {
		return false, err
	}
	owner, err := readOwner(path)
	return owner == run, err
}

// claimFallback takes the temp directory inside the run directory, unless
// another run's marker is in it.
func claimFallback(path, run string) error {
	if err := ownDirs(path); err != nil {
		return fmt.Errorf("worker: temp directory: %w", err)
	}
	switch owner, err := readOwner(path); {
	case err != nil:
		return err
	case owner == run:
		return nil
	case owner != "":
		return errors.New("worker: temp directory " + path + " belongs to run " + owner)
	default:
		return claim(path, run)
	}
}
