package worker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/worker/prepare"
)

// pinNamespace holds the private pins of Prepares, one ref per run.
const pinNamespace = "refs/faro/pin/"

// keptNamespace holds the last tip fetched of each branch. Checkouts borrow the clone's objects, and once a pin is
// gone this ref is what keeps the clone's gc from pruning them. The name is hex, so branches "a" and "a/b" cannot
// collide as a ref and a directory.
const keptNamespace = "refs/faro/branch/"

// pinRepos fetches the main branch of each repo of a read-only workspace and then
// pins the commit it names. A deliver job's Deliverer fetches as part of its own
// delivery, outside Prepare.
func (w *Worker) pinRepos(ctx context.Context, job contract.Job) (prepare.Pins, error) {
	pins := prepare.Pins{}
	switch job.WorkspaceKind {
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet:
	case contract.WorkspaceKindDir, contract.WorkspaceKindRwMain, contract.WorkspaceKindWorkdir:
		return pins, nil
	default:
		return nil, errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
	for _, repo := range job.Repos {
		// A checkout already names a commit (an earlier run's harvested output): it already lives
		// in the repo's clone, from the harvest that recorded it, so pinRepos fetches nothing more
		// (work-types-and-roles: "Review input").
		if repo.Checkout != nil {
			pins[repo.RepoID] = repo.Checkout.Commit
			continue
		}
		remote := w.deps.Repos[repo.RepoID].Remote
		if remote == "" {
			w.dropPins(ctx, job, pins)
			return nil, errors.New("worker: repo " + string(repo.RepoID) + " has no declared remote")
		}
		if err := w.ensureClone(ctx, repo, remote); err != nil {
			w.dropPins(ctx, job, pins)
			return nil, err
		}
		ref := pinNamespace + string(job.StageRunID)
		// The destination must be absent: a ref already there may be symbolic, and a
		// fetch into it would move what it points at.
		if err := w.requireAbsent(ctx, repo, ref); err != nil {
			w.dropPins(ctx, job, pins)
			return nil, err
		}
		pins[repo.RepoID] = ""
		if err := w.fetchPin(ctx, repo, remote, repo.MainBranch, ref); err != nil {
			w.dropPins(ctx, job, pins)
			return nil, err
		}
		// show-ref takes a full ref name only, never a revision expression.
		raw, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "show-ref", "--verify", "--hash", ref)
		if err != nil {
			w.dropPins(ctx, job, pins)
			return nil, err
		}
		pins[repo.RepoID] = contract.GitSHA(strings.TrimSpace(string(raw)))
	}
	return pins, nil
}

// rwMainRef names one of the two private pin refs an rw-main Prepare may hold for its repo: the
// main branch, always, since its contract is read there, never at the task's base; the checkout,
// only when the job's checkout carries no commit of its own.
func rwMainRef(run contract.UUID, part string) string {
	return pinNamespace + string(run) + "-" + part
}

// pinRwMain fetches the repo's main branch, always, so Prepare reads its contract there, never at
// the task's base. When the job's checkout carries no commit it also fetches the task's
// base_branch (the main branch when none) for the checkout itself; a job whose checkout already
// names a commit (an earlier run's harvested output) fetches nothing more, since that commit
// already lives in the repo's clone. It returns the main branch's pin, the checkout's own commit,
// and every ref it made, for the caller to remove once Prepare is done with them.
func (w *Worker) pinRwMain(
	ctx context.Context, job contract.Job, repo contract.JobReposElem,
) (mainPin, checkoutCommit contract.GitSHA, refs []string, err error) {
	remote := w.deps.Repos[repo.RepoID].Remote
	if remote == "" {
		return "", "", nil, errors.New("worker: repo " + string(repo.RepoID) + " has no declared remote")
	}
	if err := w.ensureClone(ctx, repo, remote); err != nil {
		return "", "", nil, err
	}
	pinBranch := func(branch contract.Key, part string) (contract.GitSHA, error) {
		ref := rwMainRef(job.StageRunID, part)
		if err := w.requireAbsent(ctx, repo, ref); err != nil {
			return "", err
		}
		refs = append(refs, ref)
		if err := w.fetchPin(ctx, repo, remote, branch, ref); err != nil {
			return "", err
		}
		raw, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "show-ref", "--verify", "--hash", ref)
		if err != nil {
			return "", err
		}
		return contract.GitSHA(strings.TrimSpace(string(raw))), nil
	}
	if mainPin, err = pinBranch(repo.MainBranch, "main"); err != nil {
		return "", "", refs, err
	}
	if repo.Checkout != nil {
		return mainPin, repo.Checkout.Commit, refs, nil
	}
	base := repo.MainBranch
	if repo.BaseBranch != nil {
		base = *repo.BaseBranch
	}
	checkoutCommit, err = pinBranch(base, "checkout")
	return mainPin, checkoutCommit, refs, err
}

// protectedExactPaths is every path git diff --no-renames --name-only names in Faro's own clone,
// across every protected output outputs lists, sorted and unique, for Prepare to publish as
// dev.protected_exact (run-isolation: "Protected outputs match exactly"). A diff that fails, or a
// path outside the checkout filepath.IsLocal refuses, is prepare.ErrDevSettings: the run ends
// protocol_error before any container.
func (w *Worker) protectedExactPaths(ctx context.Context, repo contract.JobReposElem, outputs []contract.ProtectedOutput) ([]contract.RelPath, error) {
	seen := make(map[contract.RelPath]bool, len(outputs))
	var out []contract.RelPath
	for _, po := range outputs {
		raw, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath),
			"diff", "--no-renames", "--name-only", "-z", string(po.Base), string(po.Commit))
		if err != nil {
			return nil, fmt.Errorf("worker: protected output %s diff: %w: %w", po.Stage, prepare.ErrDevSettings, err)
		}
		for _, p := range strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
			if p == "" {
				continue
			}
			if !filepath.IsLocal(p) {
				return nil, fmt.Errorf("worker: protected output %s diff names path %q outside the checkout: %w",
					po.Stage, p, prepare.ErrDevSettings)
			}
			rp := contract.RelPath(p)
			if !seen[rp] {
				seen[rp] = true
				out = append(out, rp)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// reviewPatch is `git diff --no-renames <base> <commit>` in Faro's own clone, under the fetch
// lock, for an ro-main review job's prompt (agent-turns: "What the review prompt names"); the
// agent image has no git and a deleted file is absent from the checkout, so the prompt carries the
// change itself. It is budgeted when the prompt is built, once the rest of the prompt is known. A
// failing diff is prepare.ErrDevSettings: the run ends protocol_error before any container.
func (w *Worker) reviewPatch(ctx context.Context, repo contract.JobReposElem, base, commit contract.GitSHA) (*reviewDiff, error) {
	unlock, err := w.fetchLock(ctx, repo.ClonePath)
	if err != nil {
		return nil, err
	}
	defer unlock()
	d, err := readReviewDiff(ctx, w.deps.GitTimeout, string(repo.ClonePath), base, commit)
	if err != nil {
		return nil, fmt.Errorf("worker: review diff %s to %s: %w: %w", base, commit, prepare.ErrDevSettings, err)
	}
	return d, nil
}

// dropRwMainPins removes every ref pinRwMain made, whatever became of the run's context.
func (w *Worker) dropRwMainPins(ctx context.Context, repo contract.JobReposElem, refs []string) {
	ctx = context.WithoutCancel(ctx)
	for _, ref := range refs {
		unlock, err := w.fetchLock(ctx, repo.ClonePath)
		if err != nil {
			continue
		}
		_, err = runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "update-ref", "--no-deref", "-d", ref)
		unlock()
		if err != nil {
			slog.WarnContext(ctx, "worker_pin_removal_failed", "repo_id", string(repo.RepoID), "error", err.Error())
		}
	}
}

// requireAbsent refuses a destination that exists in any form, a symbolic ref
// and a dangling one included.
func (w *Worker) requireAbsent(ctx context.Context, repo contract.JobReposElem, ref string) error {
	clone := string(repo.ClonePath)
	if _, err := runGit(ctx, w.deps.GitTimeout, clone, "symbolic-ref", "--quiet", ref); err == nil {
		return errors.New("worker: pin " + ref + " of repo " + string(repo.RepoID) + " is symbolic")
	}
	raw, err := runGit(ctx, w.deps.GitTimeout, clone, "for-each-ref", "--format=%(refname)", ref)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) != 0 {
		return errors.New("worker: pin " + ref + " of repo " + string(repo.RepoID) + " already exists")
	}
	return nil
}

// dropPins removes the pins this Prepare made, whatever became of the run's
// context: an ended one must not leave a ref behind. A pin it did not make, a
// refused symbolic one, is not in pins and stays.
func (w *Worker) dropPins(ctx context.Context, job contract.Job, pins prepare.Pins) {
	ctx = context.WithoutCancel(ctx)
	for _, repo := range job.Repos {
		if _, ok := pins[repo.RepoID]; !ok {
			continue
		}
		unlock, err := w.fetchLock(ctx, repo.ClonePath)
		if err != nil {
			continue
		}
		// --no-deref: the ref itself goes, never what it might point at.
		_, err = runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath),
			"update-ref", "--no-deref", "-d", pinNamespace+string(job.StageRunID))
		unlock()
		if err != nil {
			slog.WarnContext(ctx, "worker_pin_removal_failed", "repo_id", string(repo.RepoID), "error", err.Error())
		}
	}
}

// reconcilePins removes every pin a previous daemon left in the clones. Nothing
// fetches yet, and the previous daemon's fetches have ended with it.
func (w *Worker) reconcilePins(ctx context.Context) {
	for _, clone := range w.deps.Clones {
		raw, err := runGit(ctx, w.deps.GitTimeout, string(clone), "for-each-ref", "--format=%(refname)", pinNamespace)
		if err != nil {
			slog.WarnContext(ctx, "worker_pin_reconcile_failed", "clone", string(clone), "error", err.Error())
			continue
		}
		for ref := range strings.SplitSeq(string(raw), "\n") {
			if ref = strings.TrimSpace(ref); ref == "" {
				continue
			}
			if _, err := runGit(ctx, w.deps.GitTimeout, string(clone), "update-ref", "--no-deref", "-d", ref); err != nil {
				slog.WarnContext(ctx, "worker_pin_reconcile_failed", "ref", ref, "error", err.Error())
			}
		}
	}
}

// fetchPin fetches branch into Prepare's pin ref and into the branch's kept ref, which outlives the pin.
func (w *Worker) fetchPin(ctx context.Context, repo contract.JobReposElem, remote string, branch contract.Key, ref string) error {
	from := "+refs/heads/" + string(branch) + ":"
	return w.fetch(ctx, repo, remote, from+ref, from+keptNamespace+hex.EncodeToString([]byte(branch)))
}

// fetch updates the refs that refspecs name in the repo's clone from its declared remote, fetched directly by URL
// rather than through whatever "origin" the clone's own git config names (ADR 0031): the clone's existing refs and
// origin stay as they were. Fetches of one clone take turns, as two that move one ref can fail each other; a unit's
// own process does not share that turn, so it fetches only into refs of its run.
func (w *Worker) fetch(ctx context.Context, repo contract.JobReposElem, remote string, refspecs ...string) error {
	unlock, err := w.fetchLock(ctx, repo.ClonePath)
	if err != nil {
		return err
	}
	defer unlock()
	if err := dropKeptLocks(string(repo.ClonePath), refspecs); err != nil {
		return err
	}
	// An empty refmap keeps the clone's own fetch mappings from moving other refs. Tags come in
	// without a force, so a tag the origin moved is refused and named in git's error rather than
	// overwritten (a tag made after the clone must reach it); no --quiet, which hides that name.
	args := append([]string{"fetch", "--no-recurse-submodules", "--no-prune", "--no-prune-tags",
		"--no-write-fetch-head", "--refmap=", "--", remote}, refspecs...)
	_, err = runGitWithHelper(ctx, w.deps.GitFetchTimeout, string(repo.ClonePath), w.deps.GitCredentialHelper,
		append(args, "refs/tags/*:refs/tags/*")...)
	return err
}

// dropKeptLocks removes what a git that died left locking a kept ref refspecs write. Only the daemon writes kept
// refs, under the clone's lock, which the caller holds: such a file is nobody's, and every run of the repo shares
// the ref it would block.
func dropKeptLocks(clone string, refspecs []string) error {
	for _, spec := range refspecs {
		_, ref, _ := strings.Cut(spec, ":")
		if !strings.HasPrefix(ref, keptNamespace) {
			continue
		}
		err := os.Remove(filepath.Join(clone, ".git", filepath.FromSlash(ref)+".lock"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("worker: kept ref lock: %w", err)
		}
	}
	return nil
}

// ensureClone creates repo's configured clone from its declared remote when
// Prepare finds nothing at its path yet. The clone is staged under a
// run-unique name and moved into place only once complete, so a crash
// mid-clone never leaves a half-made directory at the configured path, and a
// retried Prepare that finds one already there clones nothing again. The
// remote operation stalls as a fetch does, and its partial clone is removed.
func (w *Worker) ensureClone(ctx context.Context, repo contract.JobReposElem, remote string) error {
	clone := string(repo.ClonePath)
	unlock, err := w.fetchLock(ctx, repo.ClonePath)
	if err != nil {
		return err
	}
	defer unlock()
	switch _, err := os.Stat(filepath.Join(clone, ".git")); {
	case err == nil:
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	parent := filepath.Dir(clone)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	staging := clone + "-staging-" + hex.EncodeToString(suffix)
	if _, err := runGitWithHelper(ctx, w.deps.GitFetchTimeout, parent, w.deps.GitCredentialHelper,
		"clone", "--quiet", "--origin", "origin", "--branch", string(repo.MainBranch), "--", remote, staging); err != nil {
		_ = os.RemoveAll(staging)
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	if err := os.Rename(staging, clone); err != nil {
		_ = os.RemoveAll(staging)
		return fmt.Errorf("worker: repo %s: %w", repo.RepoID, err)
	}
	return nil
}

// runGit runs git in dir with the hardened settings of gitx (ADR 0031). timeout
// is how long git may make no progress; zero leaves only ctx.
func runGit(ctx context.Context, timeout time.Duration, dir string, args ...string) ([]byte, error) {
	return runGitWithHelper(ctx, timeout, dir, "", args...)
}

// runGitWithHelper is runGit with one addition: a non-empty helper becomes
// git's only configured credential helper for this call alone (ADR 0031),
// explicit and never combined with any other. Every other call keeps none,
// so a local operation that carries no credential helper of its own never
// gains one by inheriting a prior call's configuration.
func runGitWithHelper(ctx context.Context, timeout time.Duration, dir, helper string, args ...string) ([]byte, error) {
	out, err := gitx.Run(ctx, gitx.Options{Timeout: timeout, Helper: helper}, dir, args...)
	if err != nil {
		return nil, err
	}
	return out, nil
}
