package worker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/harvest"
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

// mergeChange is the tree of the three-way merge that puts the change from from to commit on onto, written into the
// clone's object store with no index or ref touched, and the paths it conflicts at: those hold conflict markers in
// the tree (git exit 1). Only a failure of git itself is an error. Merge attributes come from onto's tree, because
// a bare clone has no work tree to read .gitattributes from; only git's built-in drivers (union, binary, text)
// apply, a custom one needs git config this clone never has.
func (w *Worker) mergeChange(ctx context.Context, clone string, onto, from, commit contract.GitSHA) (string, []string, error) {
	raw, err := gitx.Run(ctx, gitx.Options{Timeout: w.deps.GitTimeout}, clone,
		"--attr-source="+string(onto), "merge-tree", "--write-tree", "--name-only", "-z", "--no-messages", "--merge-base="+string(from), string(onto), string(commit))
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return "", nil, err
		}
	}
	fields := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	var conflicted []string
	for _, p := range fields[1:] {
		if p != "" {
			conflicted = append(conflicted, p)
		}
	}
	return fields[0], conflicted, nil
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
	tree, conflicted, err := w.mergeChange(ctx, string(repo.ClonePath), mainPin, *co.DiffBase, co.Commit)
	if err != nil {
		return "", err
	}
	if len(conflicted) > 0 {
		return "", errRebaseConflict
	}
	return w.holdRebase(ctx, job, repo, tree, mainPin, outRefOf(job.StageRunID))
}

// startRefOf is the run's start ref, which holds a rebased run's start commit (run-isolation: "A conflict return
// starts rebased").
func startRefOf(run contract.UUID) string {
	return "refs/faro/start/" + strings.ReplaceAll(string(run), "-", "")
}

// rebaseStart puts the change from rb.From to the checkout's commit on rb.Onto as one start commit whose parent is
// rb.Onto, held by the run's start ref, and returns it. Conflicted ordinary files hold their markers in it for the run
// to resolve; a conflicted path the run may not edit (dev.protected, dev.protected_exact) is errRebaseConflict and
// leaves no ref, since the run could neither resolve it nor have the owner's edit of it recorded.
func (w *Worker) rebaseStart(ctx context.Context, job contract.Job, repo contract.JobReposElem) (contract.GitSHA, error) {
	rb := job.Dev.Rebase
	tree, conflicted, err := w.mergeChange(ctx, string(repo.ClonePath), rb.Onto, rb.From, repo.Checkout.Commit)
	if err != nil {
		return "", err
	}
	for _, path := range conflicted {
		if harvest.Protects(job.Dev.Protected, job.Dev.ProtectedExact, path) {
			return "", fmt.Errorf("worker: protected path %s conflicts on %s: %w", path, rb.Onto, errRebaseConflict)
		}
	}
	return w.holdRebase(ctx, job, repo, tree, rb.Onto, startRefOf(job.StageRunID))
}

// holdRebase commits tree on parent as the run's rebase of its checkout and points ref at it. No old value: a Prepare
// that ran before and did not finish leaves its own ref, which this one replaces.
func (w *Worker) holdRebase(
	ctx context.Context, job contract.Job, repo contract.JobReposElem, tree string, parent contract.GitSHA, ref string,
) (contract.GitSHA, error) {
	message := fmt.Sprintf("Rebase %s onto %s\n\nFaro-Task: %s\nFaro-Run: %s\n", repo.Checkout.Commit, parent, job.TaskID, job.StageRunID)
	commit, err := w.commitTree(ctx, string(repo.ClonePath), job.Dev.Harvest.Author, tree, parent, message)
	if err != nil {
		return "", err
	}
	if _, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "update-ref", ref, string(commit)); err != nil {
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
