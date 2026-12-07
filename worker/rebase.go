package worker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
)

// errRebaseConflict marks a rebasing check whose change does not apply on the main branch's pin: the run
// ends rebase_conflict before any container.
var errRebaseConflict = errors.New("worker: the change does not apply on the main branch")

// rebasing reports a check job that checks its change on the main branch's pin (job.v1 checkout.rebase).
func rebasing(repo contract.JobReposElem) bool {
	return repo.Checkout != nil && repo.Checkout.Rebase != nil && *repo.Checkout.Rebase
}

// outRefOf is the run's own out ref, the one a harvest would create (run-isolation: "Out refs and crashes").
func outRefOf(run contract.UUID) string {
	return "refs/faro/out/" + strings.ReplaceAll(string(run), "-", "")
}

// rebaseOntoMain puts the change from the checkout's diff_base to its commit on mainPin as one commit whose
// parent is mainPin, held by the run's out ref, and returns it. The input commit, its run's output and out ref
// stay as they are. A change that does not apply is errRebaseConflict and leaves no ref.
func (w *Worker) rebaseOntoMain(
	ctx context.Context, job contract.Job, repo contract.JobReposElem, mainPin contract.GitSHA,
) (contract.GitSHA, error) {
	co := repo.Checkout
	if co.DiffBase == nil {
		return "", fmt.Errorf("worker: rebasing check of repo %s names no diff base: %w", repo.RepoID, errRebaseNoBase)
	}
	clone := string(repo.ClonePath)
	// --write-tree puts the merged tree in the clone's object store without touching any index or ref; exit 1 is a conflict.
	raw, err := gitx.Run(ctx, gitx.Options{Timeout: w.deps.GitTimeout}, clone,
		"merge-tree", "--write-tree", "--no-messages", "--merge-base="+string(*co.DiffBase), string(mainPin), string(co.Commit))
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", errRebaseConflict
		}
		return "", err
	}
	tree, _, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	message := fmt.Sprintf("Rebase %s onto %s\n\nFaro-Task: %s\nFaro-Run: %s\n", co.Commit, mainPin, job.TaskID, job.StageRunID)
	commit, err := w.commitTree(ctx, clone, job.Dev.Harvest.Author, tree, mainPin, message)
	if err != nil {
		return "", err
	}
	// No old value: a Prepare that ran before and did not finish leaves its own ref, which this one replaces.
	if _, err := runGit(ctx, w.deps.GitTimeout, clone, "update-ref", outRefOf(job.StageRunID), string(commit)); err != nil {
		return "", err
	}
	return commit, nil
}

// commitTree writes tree as a commit of parent in clone, authored and committed by who at the worker's clock, message
// verbatim.
func (w *Worker) commitTree(
	ctx context.Context, clone string, who contract.GitIdentity, tree string, parent contract.GitSHA, message string,
) (contract.GitSHA, error) {
	stamp := fmt.Sprintf("@%d +0000", w.deps.Now().Unix())
	out, err := gitx.Run(ctx, gitx.Options{Timeout: w.deps.GitTimeout, Env: []string{
		"GIT_AUTHOR_NAME=" + who.Name, "GIT_AUTHOR_EMAIL=" + who.Email, "GIT_AUTHOR_DATE=" + stamp,
		"GIT_COMMITTER_NAME=" + who.Name, "GIT_COMMITTER_EMAIL=" + who.Email, "GIT_COMMITTER_DATE=" + stamp,
	}}, clone, "commit-tree", tree, "-p", string(parent), "-m", message)
	if err != nil {
		return "", err
	}
	return contract.GitSHA(strings.TrimSpace(string(out))), nil
}

// errRebaseNoBase marks a rebasing check job without the diff base its change starts from: a job the core never builds.
var errRebaseNoBase = errors.New("worker: no diff base")

// rebasedOutput is the output a rebasing check records: its commit (job.dev.base, Prepare's record of the commit it
// checked), the main pin that commit's only parent is, and the run's out ref.
func (w *Worker) rebasedOutput(ctx context.Context, job contract.Job) (*contract.StageOutput, error) {
	repo := job.Repos[0]
	if job.Dev.Base == nil {
		return nil, errors.New("worker: rebased check carries no dev.base")
	}
	parent, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "rev-parse", "--verify", string(*job.Dev.Base)+"^")
	if err != nil {
		return nil, err
	}
	return &contract.StageOutput{
		RepoID: repo.RepoID, Base: contract.GitSHA(strings.TrimSpace(string(parent))), Commit: *job.Dev.Base, Ref: outRefOf(job.StageRunID),
	}, nil
}
