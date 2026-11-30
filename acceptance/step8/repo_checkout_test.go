package step8_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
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

// K-26, ADR 0019. A Prepare with no published job can resume over an earlier
// checkout. Old files must give way to the new pin without replacing ownership.
func TestPrepareRetriesExistingCheckout(t *testing.T) {
	repo, pin := initPrepareRepo(t, repoTempRoot)
	clone := string(repo.Path)
	next := gitPrepare(t, clone, "rev-parse", "HEAD")
	synctest.Test(t, func(t *testing.T) {
		b := newLab(t, "none")
		defer b.close()
		b.cfg.Repos[0] = repo
		checkout := worker.RepoCheckout(0)
		b.bootWithWorker(worker.Dependencies{Checkout: checkout})
		run := b.admitted(b.intakeWithRepos("retry-repo-checkout", "research.repo", primaryRepo()), "execute")
		j := *b.capacity(contract.Job{StageRunID: run}).Job
		work := string(j.Paths.Workspace)
		must(t, os.MkdirAll(work, 0700))
		owner := filepath.Join(work, ".faro-owner")
		must(t, os.WriteFile(owner, []byte(run), 0600))
		original, err := os.Stat(owner)
		must(t, err)
		callFixtureRepoCheckout(t, checkout, j, repoPins{repo.ID: contract.GitSHA(pin)})
		checkRepoWorktree(t, work, repo, pin)
		must(t, os.WriteFile(filepath.Join(work, "tracked.txt"), []byte("interrupted checkout\n"), 0600))
		leftover := filepath.Join(work, "leftover.txt")
		must(t, os.WriteFile(leftover, []byte("untracked\n"), 0600))
		pointPrepareOriginAt(t, repo, next)

		b.redispatch(run)
		requireRepoLaunch(b, j)
		checkRepoWorktree(t, work, repo, next)
		want(t, string(read(t, filepath.Join(work, "tracked.txt"))), "local-only contents\n")
		_, err = os.Stat(leftover)
		want(t, os.IsNotExist(err), true)
		want(t, string(read(t, owner)), string(run))
		current, err := os.Stat(owner)
		must(t, err)
		want(t, os.SameFile(original, current), true)
		registeredPath, err := filepath.EvalSymlinks(work)
		must(t, err)
		list := gitPrepare(t, clone, "worktree", "list", "--porcelain")
		want(t, strings.Count("\n"+list+"\n", "\nworktree "+registeredPath+"\n"), 1)
		checkRepoTempRoot(b, j, "local-tmp")
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}

// K-44, ADR 0019. The owner marker claims the workspace directory. Git's
// existing link can still belong to another worktree or name an attached HEAD.
func TestPrepareRetryReplacesUnsafeWorktreeLink(t *testing.T) {
	for _, mode := range []string{"foreign-registration", "attached-head"} {
		t.Run(mode, func(t *testing.T) {
			repo, pin := initPrepareRepo(t, repoTempRoot)
			clone := string(repo.Path)
			old := gitPrepare(t, clone, "rev-parse", "HEAD")
			synctest.Test(t, func(t *testing.T) {
				b := newLab(t, "none")
				defer b.close()
				b.cfg.Repos[0] = repo
				b.bootWithRepoCheckout()
				task := b.intakeWithRepos("replace-unsafe-worktree", "research.repo", primaryRepo())
				run := b.admitted(task, "execute")
				j := *b.capacity(contract.Job{StageRunID: run}).Job
				work := string(j.Paths.Workspace)
				must(t, os.MkdirAll(work, 0700))
				owner := filepath.Join(work, ".faro-owner")
				must(t, os.WriteFile(owner, []byte(run), 0600))
				beforeOwner, err := os.Stat(owner)
				must(t, err)
				link := filepath.Join(work, ".git")

				var protected map[string]string
				const branch = "refs/heads/interrupted-checkout"
				if mode == "foreign-registration" {
					foreign := filepath.Join(t.TempDir(), "foreign")
					gitPrepare(t, clone, "worktree", "add", "--detach", foreign, old)
					registration := gitPrepare(t, foreign, "rev-parse", "--absolute-git-dir")
					protected = make(map[string]string)
					for _, path := range []string{filepath.Join(registration, "gitdir"), filepath.Join(registration, "HEAD"),
						filepath.Join(foreign, ".git"), filepath.Join(foreign, "tracked.txt")} {
						protected[path] = string(read(t, path))
					}
					must(t, os.WriteFile(link, []byte(protected[filepath.Join(foreign, ".git")]), 0600))
				} else {
					staging := filepath.Join(work, "faro-"+hexID(j))
					gitPrepare(t, clone, "worktree", "add", "--no-checkout", "-b", strings.TrimPrefix(branch, "refs/heads/"), staging, old)
					must(t, os.Rename(filepath.Join(staging, ".git"), link))
					must(t, os.Remove(staging))
					gitPrepare(t, clone, "worktree", "repair", work)
					want(t, gitPrepare(t, work, "symbolic-ref", "HEAD"), branch)
				}

				b.redispatch(run)
				requireRepoLaunch(b, j)
				for path, expected := range protected {
					if got, err := os.ReadFile(path); err != nil || string(got) != expected {
						t.Errorf("retry changed foreign worktree data at %s: got %q (%v), want %q", path, got, err, expected)
					}
				}
				if mode == "attached-head" {
					if got := gitPrepare(t, clone, "rev-parse", branch); got != old {
						t.Errorf("checkout moved %s from %s to %s through an attached HEAD", branch, old, got)
					}
				}
				checkRepoWorktree(t, work, repo, pin)
				want(t, string(read(t, owner)), string(run))
				afterOwner, err := os.Stat(owner)
				must(t, err)
				want(t, os.SameFile(beforeOwner, afterOwner), true)
				b.finish(j)
				b.terminal(j, "succeeded", "")
			})
		})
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

func callFixtureRepoCheckout(t *testing.T, checkout any, j contract.Job, pins repoPins) {
	t.Helper()
	port := reflect.ValueOf(checkout)
	args := []reflect.Value{reflect.ValueOf(t.Context()), reflect.ValueOf(j)}
	if port.Type().NumIn() == 3 {
		args = append(args, reflect.ValueOf(pins).Convert(port.Type().In(2)))
	}
	if err := port.Call(args)[0]; !err.IsNil() {
		t.Fatal(err.Interface())
	}
}

// Older pin tests put a precise commit on origin/main. Keep the local
// fixture's upstream at that commit so Prepare may fetch before pinning it.
func pointPrepareOriginAt(t *testing.T, repo contract.ConfigReposElem, pin string) {
	t.Helper()
	gitPrepare(t, repo.Remote, "config", "receive.denyCurrentBranch", "ignore")
	gitPrepare(t, string(repo.Path), "push", "--force", "origin", pin+":refs/heads/main")
	gitPrepare(t, string(repo.Path), "update-ref", originMainRef, pin)
}
