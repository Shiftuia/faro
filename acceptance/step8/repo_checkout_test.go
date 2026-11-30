package step8_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

const extraRepoID = contract.Key("supporting")
const extraRepoTempRoot = "extra-tmp"
const originMainRef = "refs/remotes/origin/main"

// K-26, ADR 0019. Each repo in a set has its own detached checkout under
// its id. Only the primary's override applies, even if it is listed second.
func TestPrepareChecksOutRepoSet(t *testing.T) {
	primary, primaryPin := initPrepareRepo(t, repoTempRoot)
	extra, extraPin := initNamedPrepareRepo(t, extraRepoID, extraRepoTempRoot)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = primary
		b.cfg.Repos = append(b.cfg.Repos, extra)
		b.bootWithRepoCheckout()
		repos := append([]contract.TaskRepo{{RepoID: extra.ID, Kind: contract.RepoKindExtra}}, primaryRepo()...)
		j := b.start(b.intakeWithRepos("checkout-repo-set", "research.multi", repos), "execute")
		requireRepoLaunch(b, j)
		want(t, j.WorkspaceKind, contract.WorkspaceKindRoMainSet)
		work := string(j.Paths.Workspace)
		want(t, string(read(t, filepath.Join(work, ".faro-owner"))), string(j.StageRunID))
		checkRepoWorktree(t, filepath.Join(work, string(primary.ID)), primary, primaryPin)
		checkRepoWorktree(t, filepath.Join(work, string(extra.ID)), extra, extraPin)
		want(t, string(read(t, filepath.Join(work, string(primary.ID), "tracked.txt"))), repoMainContents)
		want(t, string(read(t, filepath.Join(work, string(extra.ID), "tracked.txt"))), repoMainContents)
		checkRepoTempRoot(b, j, repoTempRoot)
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}

// K-26, ADR 0019. Move both refs immediately after Git answers the first
// resolution of each. Checkout and declaration loading must use that answer.
func TestPrepareReusesRepoPinsAfterRefsMove(t *testing.T) {
	primary, primaryPin := initPrepareRepo(t, repoTempRoot)
	extra, extraPin := initNamedPrepareRepo(t, extraRepoID, extraRepoTempRoot)
	primaryNext := commitRepoContract(t, primary, repoDeclaration(primary.ID, "moved-tmp"))
	// The new extra commit would invalidate this run if its contract were read.
	extraNext := commitRepoContract(t, extra, repoDeclaration(primary.ID, extraRepoTempRoot))
	moveRepoRefOnLookup(t, primary, primaryNext)
	moveRepoRefOnLookup(t, extra, extraNext)
	trace := tracePrepareGit(t)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = primary
		b.cfg.Repos = append(b.cfg.Repos, extra)
		b.bootWithRepoCheckout()
		repos := append(primaryRepo(), contract.TaskRepo{RepoID: extra.ID, Kind: contract.RepoKindExtra})
		j := b.start(b.intakeWithRepos("checkout-moving-refs", "research.multi", repos), "execute")
		b.until("checkout evaluation", func() bool {
			return b.state(j) == "failed" || b.units.callCounts().starts != 0
		})
		refReads := map[string]int{}
		for line := range strings.SplitSeq(string(read(t, trace)), "\n") {
			if dir, ok := strings.CutPrefix(line, "ref\t"); ok {
				refReads[dir]++
			}
		}
		for _, repo := range []contract.ConfigReposElem{primary, extra} {
			if count := refReads[string(repo.Path)]; count != 1 {
				t.Errorf("Prepare resolved %s's origin/main %d times, want 1", repo.ID, count)
			}
		}
		want(t, gitPrepare(t, string(primary.Path), "rev-parse", originMainRef), primaryNext)
		want(t, gitPrepare(t, string(extra.Path), "rev-parse", originMainRef), extraNext)
		work := string(j.Paths.Workspace)
		checkRepoWorktree(t, filepath.Join(work, string(primary.ID)), primary, primaryPin)
		checkRepoWorktree(t, filepath.Join(work, string(extra.ID)), extra, extraPin)
		requireRepoLaunch(b, j)
		checkRepoTempRoot(b, j, repoTempRoot)
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}

// K-26, ADR 0019. An invalid extra declaration still fails Prepare when
// origin/main advances to a commit that fixes it during the lookup.
func TestPrepareValidatesPinnedExtraRepoContract(t *testing.T) {
	primary, _ := initPrepareRepo(t, repoTempRoot)
	extra, valid := initNamedPrepareRepo(t, extraRepoID, extraRepoTempRoot)
	invalid := commitRepoContract(t, extra, repoDeclaration(primary.ID, extraRepoTempRoot))
	pointPrepareOriginAt(t, extra, invalid)
	moveRepoRefOnLookup(t, extra, valid)
	tracePrepareGit(t)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = primary
		b.cfg.Repos = append(b.cfg.Repos, extra)
		b.bootWithRepoCheckout()
		repos := append(primaryRepo(), contract.TaskRepo{RepoID: extra.ID, Kind: contract.RepoKindExtra})
		j := b.start(b.intakeWithRepos("invalid-pinned-extra", "research.multi", repos), "execute")
		b.until("rejection of invalid repo contract or unexpected launch", func() bool {
			return b.state(j) == "failed" || b.units.callCounts().starts != 0
		})
		want(t, gitPrepare(t, string(extra.Path), "rev-parse", originMainRef), valid)
		if b.units.callCounts().starts != 0 {
			t.Fatal("Prepare launched with an invalid extra repo contract on the pinned commit")
		}
		b.terminal(j, "failed", "protocol_error")
		b.noPayload(j)
	})
}

// K-26. A valid declaration one byte over the limit is a protocol error.
// Check the size query at the Git boundary, before any contract body read.
func TestPrepareRejectsOversizedRepoContractBeforeReading(t *testing.T) {
	repo, _ := initPrepareRepo(t, repoTempRoot)
	declaration := repoDeclaration(repo.ID, repoTempRoot)
	oversized := declaration + strings.Repeat(" ", decode.DefaultMaxMessageBytes+1-len(declaration))
	pin := commitRepoContract(t, repo, oversized)
	clone := string(repo.Path)
	pointPrepareOriginAt(t, repo, pin)
	object := pin + ":" + repoContractName
	blob := gitPrepare(t, clone, "rev-parse", object)
	want(t, gitPrepare(t, clone, "cat-file", "-s", blob), fmt.Sprint(len(oversized)))
	trace := tracePrepareGit(t)
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.bootWithRepoCheckout()
		j := b.start(b.intakeWithRepos("oversized-repo-contract", "research.repo", primaryRepo()), "execute")
		b.terminal(j, "failed", "protocol_error")
		want(t, b.units.callCounts().starts, 0)
		b.noPayload(j)
		_, err := os.Stat(b.file(j, "job.json"))
		want(t, os.IsNotExist(err), true)
		checkOversizedContractGitCalls(t, trace, clone, blob, object)
	})
}

// K-44. A failed run keeps its checkout. The retry checks out its own pin at
// a path keyed by its new run ID, even if Git has stale metadata at the old path.
func TestPrepareRetryUsesFreshCheckout(t *testing.T) {
	for _, mode := range []string{"detached", "stale-registration"} {
		t.Run(mode, func(t *testing.T) {
			repo, pin := initPrepareRepo(t, repoTempRoot)
			clone := string(repo.Path)
			next := gitPrepare(t, clone, "rev-parse", "HEAD")
			trace := tracePrepareGit(t)
			synctest.Test(t, func(t *testing.T) {
				b := newLab(t, "none")
				defer b.close()
				b.cfg.Repos[0] = repo
				b.instructions = func(context.Context, contract.Job) (string, string, error) {
					return "", "", errors.New("stop Prepare after checkout")
				}
				b.bootWithRepoCheckout()
				first := b.start(b.intakeWithRepos("retry-repo-checkout", "research.repo", primaryRepo()), "execute")
				b.terminal(first, "failed", "spawn_error")
				b.noPayload(first)
				_, err := os.Stat(b.file(first, "job.json"))
				want(t, os.IsNotExist(err), true)

				work := string(first.Paths.Workspace)
				checkRepoWorktree(t, work, repo, pin)
				registration := gitPrepare(t, work, "rev-parse", "--absolute-git-dir")
				protected := map[string]string{}
				if mode == "detached" {
					must(t, os.WriteFile(filepath.Join(work, "tracked.txt"), []byte("interrupted checkout\n"), 0600))
					owner := filepath.Join(work, ".faro-owner")
					protected[owner] = string(read(t, owner))
					want(t, protected[owner], string(first.StageRunID))
				} else {
					other := t.TempDir()
					gitPrepare(t, other, "clone", "-q", clone, ".")
					must(t, os.RemoveAll(work))
					gitPrepare(t, other, "worktree", "add", "--detach", work, pin)
					want(t, gitPrepare(t, work, "rev-parse", "--path-format=absolute", "--git-common-dir"),
						filepath.Join(other, ".git"))
					saveWorktreeFiles(t, protected, work)
				}
				const leftover = "leftover.txt"
				must(t, os.WriteFile(filepath.Join(work, leftover), []byte("untracked\n"), 0600))
				for _, path := range []string{filepath.Join(work, ".git"), filepath.Join(work, "tracked.txt"),
					filepath.Join(work, leftover), filepath.Join(registration, "gitdir"), filepath.Join(registration, "HEAD")} {
					protected[path] = string(read(t, path))
				}
				pointPrepareOriginAt(t, repo, next)
				b.instructions = nil
				b.retry(first, "")
				retry := b.start(first.TaskID, string(first.Stage))
				requireRepoLaunch(b, retry)
				want(t, retry.Attempt, 2)
				fresh := string(retry.Paths.Workspace)
				if retry.StageRunID == first.StageRunID || fresh == work {
					t.Fatalf("retry reused run %s or its workspace %s", first.StageRunID, work)
				}
				want(t, filepath.Base(fresh), hexID(retry))
				checkRepoWorktree(t, fresh, repo, next)
				want(t, string(read(t, filepath.Join(fresh, "tracked.txt"))), "local-only contents\n")
				want(t, string(read(t, filepath.Join(fresh, ".faro-owner"))), string(retry.StageRunID))
				_, err = os.Stat(filepath.Join(fresh, leftover))
				want(t, os.IsNotExist(err), true)
				registeredPath, err := filepath.EvalSymlinks(fresh)
				must(t, err)
				list := gitPrepare(t, clone, "worktree", "list", "--porcelain")
				want(t, strings.Count("\n"+list+"\n", "\nworktree "+registeredPath+"\n"), 1)
				checkWorktreeFiles(t, protected)
				checkRepoTempRoot(b, retry, "local-tmp")
				b.finish(retry)
				b.terminal(retry, "succeeded", "")
				checkNoWorktreeRepair(t, trace)
			})
		})
	}
}

func saveWorktreeFiles(t *testing.T, files map[string]string, work string) {
	t.Helper()
	registration := gitPrepare(t, work, "rev-parse", "--absolute-git-dir")
	for _, path := range []string{filepath.Join(work, ".git"), filepath.Join(work, "tracked.txt"),
		filepath.Join(registration, "gitdir"), filepath.Join(registration, "HEAD")} {
		files[path] = string(read(t, path))
	}
}

func checkWorktreeFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for path, expected := range files {
		if got, err := os.ReadFile(path); err != nil || string(got) != expected {
			t.Errorf("retry changed worktree data at %s: got %q (%v), want %q", path, got, err, expected)
		}
	}
}

// K-44. A retry can discard residue at its own claimed path. A foreign
// link or an attached HEAD must leave the foreign worktree and branch intact.
func TestPrepareRetryReplacesOwnedCheckoutResidue(t *testing.T) {
	for _, mode := range []string{"detached", "foreign-link", "attached-head", "stale-registration"} {
		t.Run(mode, func(t *testing.T) {
			repo, pin := initPrepareRepo(t, repoTempRoot)
			clone := string(repo.Path)
			next := gitPrepare(t, clone, "rev-parse", "HEAD")
			trace := tracePrepareGit(t)
			synctest.Test(t, func(t *testing.T) {
				b := newLab(t, "none")
				defer b.close()
				b.cfg.Repos[0] = repo
				b.instructions = func(context.Context, contract.Job) (string, string, error) {
					return "", "", errors.New("stop Prepare after checkout")
				}
				b.bootWithRepoCheckout()
				first := b.start(b.intakeWithRepos("retry-own-checkout", "research.repo", primaryRepo()), "execute")
				b.terminal(first, "failed", "spawn_error")
				b.instructions = nil
				run := b.admitted(first.TaskID, string(first.Stage))
				job := *b.capacity(contract.Job{StageRunID: run}).Job
				want(t, job.Attempt, 2)
				work := string(job.Paths.Workspace)
				gitPrepare(t, clone, "worktree", "add", "--detach", work, pin)
				must(t, os.WriteFile(filepath.Join(work, ".faro-owner"), []byte(run), 0600))
				registration := gitPrepare(t, work, "rev-parse", "--absolute-git-dir")
				residue := filepath.Join(registration, "interrupted-checkout")
				must(t, os.WriteFile(residue, []byte("prior Git registration"), 0600))
				protected := map[string]string{}
				const branch = "interrupted-checkout"
				const branchRef = "refs/heads/" + branch
				link := filepath.Join(work, ".git")
				switch mode {
				case "foreign-link":
					foreign := filepath.Join(t.TempDir(), "foreign")
					gitPrepare(t, clone, "worktree", "add", "--detach", foreign, pin)
					saveWorktreeFiles(t, protected, foreign)
					must(t, os.WriteFile(link, read(t, filepath.Join(foreign, ".git")), 0600))
				case "attached-head":
					gitPrepare(t, work, "checkout", "-qb", branch, pin)
					want(t, gitPrepare(t, work, "symbolic-ref", "HEAD"), branchRef)
				case "stale-registration":
					must(t, os.Remove(link))
				}

				pointPrepareOriginAt(t, repo, next)
				b.redispatch(run)
				requireRepoLaunch(b, job)
				checkWorktreeFiles(t, protected)
				if mode == "attached-head" {
					want(t, gitPrepare(t, clone, "rev-parse", branchRef), pin)
				}
				checkRepoWorktree(t, work, repo, next)
				want(t, string(read(t, filepath.Join(work, ".faro-owner"))), string(run))
				if _, err := os.Stat(residue); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("retry kept its prior checkout registration at %s: stat returned %v", residue, err)
				}
				b.finish(job)
				b.terminal(job, "succeeded", "")
				checkNoWorktreeRepair(t, trace)
			})
		})
	}
}

func checkNoWorktreeRepair(t *testing.T, trace string) {
	t.Helper()
	for line := range strings.SplitSeq(string(read(t, trace)), "\n") {
		if strings.Contains(line+"\t", "\tworktree\trepair\t") {
			t.Errorf("checkout called git worktree repair: %s", line)
		}
	}
}

// K-26. A temporarily unavailable worktree in the same clone is outside this
// run's ownership, even if its Git registration is eligible for pruning.
func TestPreparePreservesUnrelatedWorktreeRegistration(t *testing.T) {
	repo, pin := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	parent := t.TempDir()
	unrelated, parked := filepath.Join(parent, "unrelated"), filepath.Join(parent, "parked")
	gitPrepare(t, clone, "worktree", "add", "--detach", unrelated, pin)
	registration := gitPrepare(t, unrelated, "rev-parse", "--absolute-git-dir")
	must(t, os.Rename(unrelated, parked))
	old := time.Unix(1, 0)
	must(t, os.Chtimes(filepath.Join(registration, "gitdir"), old, old))
	preview := gitPrepare(t, clone, "worktree", "prune", "--dry-run", "--verbose")
	if !strings.Contains(preview, filepath.Base(registration)) {
		t.Fatalf("unrelated worktree is not eligible for prune: %q", preview)
	}
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		b.bootWithRepoCheckout()
		j := b.start(b.intakeWithRepos("preserve-unrelated-worktree", "research.repo", primaryRepo()), "execute")
		requireRepoLaunch(b, j)
		checkRepoWorktree(t, string(j.Paths.Workspace), repo, pin)
		must(t, os.Rename(parked, unrelated))
		if _, err := os.Stat(registration); err != nil {
			t.Fatalf("Prepare removed the unrelated worktree registration: %v", err)
		}
		checkRepoWorktree(t, unrelated, repo, pin)
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}

func requireRepoLaunch(b *lab, j contract.Job) {
	b.t.Helper()
	b.until("repository checkout and launch", func() bool {
		return b.state(j) == "failed" || b.units.callCounts().starts != 0
	})
	if b.units.callCounts().starts != 1 {
		b.t.Fatalf("repository Prepare did not launch: state=%s, failure=%s", b.state(j),
			scalar[string](b.t, b.peer, "SELECT coalesce(failure_class,'') FROM stage_runs WHERE id=?", j.StageRunID))
	}
}

func checkRepoTempRoot(b *lab, j contract.Job, root string) {
	b.t.Helper()
	process := b.invocation(j)
	want(b.t, filepath.Dir(process.input.Env["TMPDIR"]), filepath.Join(string(j.Paths.TempRoot), root))
}

func checkRepoWorktree(t *testing.T, dir string, repo contract.ConfigReposElem, pin string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(dir)
	must(t, err)
	want(t, gitPrepare(t, dir, "rev-parse", "HEAD"), pin)
	want(t, gitPrepare(t, dir, "rev-parse", "--show-toplevel"), dir)
	want(t, gitPrepare(t, dir, "rev-parse", "--path-format=absolute", "--git-common-dir"),
		filepath.Join(string(repo.Path), ".git"))
	list := gitPrepare(t, string(repo.Path), "worktree", "list", "--porcelain")
	if !strings.Contains("\n"+list+"\n", "\nworktree "+dir+"\nHEAD "+pin+"\ndetached\n") {
		t.Fatalf("detached worktree at %s (%s) missing from Git registrations:\n%s", dir, pin, list)
	}
}

func commitRepoContract(t *testing.T, repo contract.ConfigReposElem, declaration string) string {
	t.Helper()
	clone := string(repo.Path)
	must(t, os.WriteFile(filepath.Join(clone, repoContractName), []byte(declaration), 0600))
	gitPrepare(t, clone, "commit", "-qam", "change fixture contract")
	return gitPrepare(t, clone, "rev-parse", "HEAD")
}

// Older pin tests put a precise commit on origin/main. Keep the local
// fixture's upstream at that commit so Prepare may fetch before pinning it.
func pointPrepareOriginAt(t *testing.T, repo contract.ConfigReposElem, pin string) {
	t.Helper()
	gitPrepare(t, repo.Remote, "config", "receive.denyCurrentBranch", "ignore")
	gitPrepare(t, string(repo.Path), "push", "--force", "origin", pin+":refs/heads/main")
	gitPrepare(t, string(repo.Path), "update-ref", originMainRef, pin)
}
