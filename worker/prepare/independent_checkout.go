package prepare

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// IndependentCheckout returns the Checkout of the workspaces built for
// container isolation (ADR 0026): a detached clone of a repo's clone at the
// repo's pin, at the workspace itself for one repo and under it, by repo id,
// for several. Its refs, index, config and new objects are its own; the
// objects that exist are read from the clone's store (ObjectStores), so it
// costs its work tree and not the repo's history. Unlike RepoCheckout it
// registers no linked worktree in the source clone. It fetches nothing.
// timeout is how long a git call may make no progress.
func IndependentCheckout(timeout time.Duration) func(context.Context, contract.Job, Pins) error {
	c := &independentCheckout{timeout: timeout}
	return c.run
}

type independentCheckout struct {
	timeout time.Duration
}

func (c *independentCheckout) run(ctx context.Context, job contract.Job, pins Pins) error {
	// A checkout discards what it finds at its paths, so they must be the run's.
	if err := OwnsWorkspace(job); err != nil {
		return err
	}
	workspace, run := string(job.Paths.Workspace), string(job.StageRunID)
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain:
		if len(job.Repos) != 1 {
			return errors.New("worker/prepare: a ro-main workspace takes exactly one repo")
		}
		return c.attach(ctx, job.Repos[0], pins, workspace, run)
	case contract.WorkspaceKindRoMainSet:
		for _, repo := range job.Repos {
			name := string(repo.RepoID)
			if name != filepath.Base(name) || !filepath.IsLocal(name) || name == "." || name == ownerFile {
				return errors.New("worker/prepare: repo id " + name + " cannot name a directory")
			}
			target := filepath.Join(workspace, name)
			if err := os.MkdirAll(target, 0o700); err != nil {
				return fmt.Errorf("worker/prepare: directory: %w", err)
			}
			if err := c.attach(ctx, repo, pins, target, run); err != nil {
				return err
			}
		}
		return nil
	case contract.WorkspaceKindRwMain:
		if len(job.Repos) != 1 {
			return errors.New("worker/prepare: an rw-main workspace takes exactly one repo")
		}
		return c.attach(ctx, job.Repos[0], pins, workspace, run)
	case contract.WorkspaceKindDir, contract.WorkspaceKindWorkdir:
		return errors.New("worker/prepare: no repo checkout is built for a " + string(job.WorkspaceKind) + " workspace")
	default:
		return errors.New("worker/prepare: unknown workspace kind " + string(job.WorkspaceKind))
	}
}

// attach makes target a detached clone of the repo at its pin that borrows the
// clone's objects. What an earlier call left at target, but its owner marker,
// is discarded first.
func (c *independentCheckout) attach(
	ctx context.Context,
	repo contract.JobReposElem,
	pins Pins,
	target, run string,
) error {
	pin, err := pinOf(pins, repo)
	if err != nil {
		return err
	}
	commit := string(pin)
	marker, err := treeEntry(ctx, c.timeout, repo, commit, ownerFile)
	if err != nil {
		return err
	}
	if marker != "" {
		return errors.New("worker/prepare: repo " + string(repo.RepoID) + " tracks " + ownerFile)
	}
	at, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("worker/prepare: checkout: %w", err)
	}
	if err := discard(at); err != nil {
		return err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("worker/prepare: checkout: %w", err)
	}
	staging := filepath.Join(at, "faro-stage-"+strings.ReplaceAll(run, "-", "")+"-"+hex.EncodeToString(suffix))
	if err := os.Mkdir(staging, 0o700); err != nil {
		return fmt.Errorf("worker/prepare: checkout: %w", err)
	}
	// --shared, never hardlinks: a run has this process's uid, so it could rewrite a
	// linked object in the clone, where a borrowed store is mounted read-only.
	// --no-checkout: only the pin is worth writing out, not the clone's own HEAD.
	if _, err := runGit(ctx, c.timeout, filepath.Dir(staging),
		"clone", "--quiet", "--shared", "--no-checkout", "--", string(repo.ClonePath), staging); err != nil {
		return err
	}
	// git records the store's resolved path; a container mounts it under the configured one.
	if err := os.WriteFile(alternatesFile(staging), []byte(objectStore(repo)+"\n"), 0o600); err != nil {
		return fmt.Errorf("worker/prepare: checkout: %w", err)
	}
	if _, err := runGit(ctx, c.timeout, staging, "checkout", "--quiet", "--detach", commit); err != nil {
		return err
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		return fmt.Errorf("worker/prepare: checkout: %w", err)
	}
	for _, entry := range entries {
		if err := os.Rename(filepath.Join(staging, entry.Name()), filepath.Join(at, entry.Name())); err != nil {
			return fmt.Errorf("worker/prepare: checkout: %w", err)
		}
	}
	if err := os.Remove(staging); err != nil {
		return fmt.Errorf("worker/prepare: checkout: %w", err)
	}
	return nil
}
