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

// IndependentCheckout returns the Checkout of the read-only workspaces built
// for container isolation (ADR 0026): a full, independent clone of a repo's
// clone at the repo's pin, with its own object storage, at the workspace
// itself for one repo and under it, by repo id, for several. Unlike
// RepoCheckout it registers no linked worktree in the source clone, so the
// checkout reads at its pin with the source clone absent or moved. It fetches
// nothing. timeout bounds every git call.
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

// attach makes target an independent, detached clone of the repo at its pin:
// its own object storage copied from the clone, never hardlinked or shared
// through alternates, so it reads at its pin with the clone absent. What an
// earlier call left at target, but its owner marker, is discarded first.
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
	// --no-hardlinks and --dissociate: an independent copy of every object this
	// pin needs, never a hardlink or an alternate into the clone's own object
	// store, even when the clone itself borrows its objects from an upstream.
	if _, err := runGit(ctx, c.timeout, filepath.Dir(staging),
		"clone", "--quiet", "--no-hardlinks", "--dissociate", "--", string(repo.ClonePath), staging); err != nil {
		return err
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
