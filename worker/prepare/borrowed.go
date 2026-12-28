package prepare

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// objectStore is the object store a checkout of repo borrows from.
func objectStore(repo contract.JobReposElem) string {
	return filepath.Join(string(repo.ClonePath), ".git", "objects")
}

// alternatesFile is where a checkout at dir names the store it borrows from.
func alternatesFile(dir string) string {
	return filepath.Join(dir, ".git", "objects", "info", "alternates")
}

// checkouts is each directory job's workspace holds a checkout in, with its repo; none without a checkout.
func checkouts(job contract.Job) map[string]contract.JobReposElem {
	out := map[string]contract.JobReposElem{}
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRwMain:
		for _, repo := range job.Repos {
			out[string(job.Paths.Workspace)] = repo
		}
	case contract.WorkspaceKindRoMainSet:
		for _, repo := range job.Repos {
			out[filepath.Join(string(job.Paths.Workspace), string(repo.RepoID))] = repo
		}
	case contract.WorkspaceKindDir, contract.WorkspaceKindWorkdir:
	}
	return out
}

// ObjectStores is the stores job's checkouts borrow from, in the order of its repos: what a container running the
// job mounts, read-only, at the same path.
func ObjectStores(job contract.Job) []string {
	if len(checkouts(job)) == 0 {
		return nil
	}
	out := make([]string, len(job.Repos))
	for i, repo := range job.Repos {
		out[i] = objectStore(repo)
	}
	return out
}

// SelfContain copies into each checkout of job what it borrows and ends the borrowing, for a workspace that goes to
// a machine without the clones. timeout is how long a git call may make no progress.
func SelfContain(ctx context.Context, timeout time.Duration, job contract.Job) error {
	for dir := range checkouts(job) {
		switch _, err := os.Stat(alternatesFile(dir)); {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return fmt.Errorf("worker/prepare: self-contain: %w", err)
		}
		// Without -l, repack packs what the refs and HEAD reach, borrowed or not.
		if _, err := runGit(ctx, timeout, dir, "repack", "-a", "-d", "--quiet"); err != nil {
			return err
		}
		if err := os.Remove(alternatesFile(dir)); err != nil {
			return fmt.Errorf("worker/prepare: self-contain: %w", err)
		}
	}
	return nil
}
