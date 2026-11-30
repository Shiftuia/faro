package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/contract"
)

const (
	tempEnv   = "TMPDIR"
	ownerFile = ".faro-owner"
	// tempNames is how many names of other runs a temp directory may collide with.
	tempNames = 16
)

// isPrepared reports whether a run's Prepare completed: the job is its last file.
func isPrepared(job contract.Job) (bool, error) {
	return exists(filepath.Join(string(job.Paths.RunDir), jobFile))
}

// prepare makes the run directory, temp directory, workspace, prompt and, last,
// job.json. An earlier attempt's completed Prepare is left as it is, so the
// prompt a run started with never changes.
func (h *handling) prepare(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return fmt.Errorf("worker: run directory: %w", err)
	}
	if err := os.Chmod(runDir, 0o700); err != nil {
		return fmt.Errorf("worker: run directory: %w", err)
	}
	if done, err := isPrepared(job); err != nil || done {
		return err
	}
	adapter, err := adapterFor(job)
	if err != nil {
		return err
	}
	if _, err := tempDir(job); err != nil {
		return err
	}
	if err := h.prepareWorkspace(ctx, job); err != nil {
		return err
	}
	prompt, err := adapter.Prompt(ctx, job, h.w.deps.Instructions)
	if err != nil {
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
	return writeFile(filepath.Join(runDir, jobFile), raw)
}

func (h *handling) prepareWorkspace(ctx context.Context, job contract.Job) error {
	switch job.WorkspaceKind {
	case contract.WorkspaceKindDir:
		if err := os.MkdirAll(string(job.Paths.Workspace), 0o700); err != nil {
			return fmt.Errorf("worker: workspace: %w", err)
		}
		return nil
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet, contract.WorkspaceKindWorktree:
		if err := h.w.deps.Checkout(ctx, job); err != nil {
			return fmt.Errorf("worker: checkout: %w", err)
		}
		return nil
	default:
		return errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
}

// tempDir returns the run's temp directory, making it on first use: a short path
// on disk under the temp root, so that Unix sockets fit, owned through a file
// naming the run. A root out of inodes puts it in the run directory instead.
func tempDir(job contract.Job) (string, error) {
	id := string(job.StageRunID)
	fallback := filepath.Join(string(job.Paths.RunDir), "tmp")
	if owner, err := readOwner(fallback); err != nil || owner == id {
		return fallback, err
	}
	root := string(job.Paths.TempRoot)
	if err := os.MkdirAll(root, 0o700); err != nil {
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
			if err := os.MkdirAll(fallback, 0o700); err != nil {
				return "", fmt.Errorf("worker: temp directory: %w", err)
			}
			return fallback, claim(fallback, id)
		case !errors.Is(err, fs.ErrExist):
			return "", fmt.Errorf("worker: temp directory: %w", err)
		}
		if owner, err := readOwner(path); err != nil || owner == id {
			return path, err
		}
	}
	return "", errors.New("worker: no free temp directory for run " + id)
}

func claim(dir, run string) error {
	return writeFile(filepath.Join(dir, ownerFile), []byte(run))
}

// readOwner returns the run a temp directory belongs to, empty when none claimed it.
func readOwner(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, ownerFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("worker: temp owner: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}
