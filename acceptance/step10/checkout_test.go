package step10_test

import (
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// The detached checkout borrows history and writes new objects only to its own store.
func TestIndependentPinnedCheckout(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		root := t.TempDir()
		clone := filepath.Join(root, "clone")
		work := filepath.Join(root, "independent")
		runDir := filepath.Join(root, "run")
		for _, dir := range []string{clone, work, runDir} {
			must(t, os.Mkdir(dir, 0700))
		}
		git(t, clone, "init", "-b", "main", "--object-format=sha1")
		file := filepath.Join(clone, "pinned.txt")
		must(t, os.WriteFile(file, []byte("pinned version"), 0600))
		git(t, clone, "add", "pinned.txt")
		git(t, clone, "commit", "-qm", "fixture pin")
		pin := git(t, clone, "rev-parse", "HEAD")
		must(t, os.WriteFile(file, []byte("later checkout"), 0600))
		git(t, clone, "commit", "-qam", "later main")
		before := git(t, clone, "worktree", "list", "--porcelain")
		job := exampleJob(t)
		job.Repos[0].ClonePath = contract.AbsPath(clone)
		job.Paths.Workspace, job.Paths.RunDir = contract.AbsPath(work), contract.AbsPath(runDir)
		owner := filepath.Join(work, ".faro-owner")
		must(t, os.WriteFile(owner, []byte(job.StageRunID), 0600))
		must(t, pinnedCheckout(t.Context(), job, prepare.Pins{job.Repos[0].RepoID: contract.GitSHA(pin)}))
		if got := string(read(t, filepath.Join(work, "pinned.txt"))); got != "pinned version" {
			t.Errorf("checked out %q from moving main instead of the pin", got)
		}
		if got := string(read(t, owner)); got != string(job.StageRunID) {
			t.Errorf("workspace owner changed to %q", got)
		}
		if after := git(t, clone, "worktree", "list", "--porcelain"); after != before {
			t.Errorf("checkout added a linked worktree to the source clone:\n%s", after)
		}
		checkIndependentCheckout(t, job, pin)
		// count-objects counts only local objects, including those in packs.
		for line := range strings.SplitSeq(git(t, work, "count-objects", "-v"), "\n") {
			key, value, _ := strings.Cut(line, ": ")
			if key == "count" || key == "in-pack" {
				equal(t, "checkout "+key, value, "0")
			}
		}
		objects := git(t, clone, "count-objects", "-v")
		refs := git(t, clone, "show-ref")
		commitFiles(t, work, map[string]string{"local.txt": "run private"}, "workspace commit")
		equal(t, "workspace parent", git(t, work, "rev-parse", "HEAD^"), pin)
		equal(t, "clone objects after commit", git(t, clone, "count-objects", "-v"), objects)
		equal(t, "clone refs after commit", git(t, clone, "show-ref"), refs)
	})
}

func checkIndependentCheckout(t *testing.T, job contract.Job, commit string) {
	t.Helper()
	ws := string(job.Paths.Workspace)
	equal(t, "checkout HEAD", git(t, ws, "rev-parse", "HEAD"), commit)
	equal(t, "detached HEAD", git(t, ws, "branch", "--show-current"), "")
	alternates := read(t, filepath.Join(ws, ".git", "objects", "info", "alternates"))
	equal(t, "borrowed store", strings.TrimSuffix(string(alternates), "\n"), objectStore(job.Repos[0]))
}

func objectStore(repo contract.JobReposElem) string {
	return filepath.Join(string(repo.ClonePath), ".git", "objects")
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{"--no-replace-objects", "-c", "core.hooksPath=/dev/null",
		"-c", "user.name=Faro Acceptance", "-c", "user.email=faro@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in fixture checkout: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Both branches were created after the mirror. Their names cannot coexist as
// ordinary Git refs, but a checkout may still borrow the first after it goes.
func TestPrepareKeepsBorrowedBranchTipsThroughPruning(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		repo := devFixtureRepo(t)
		clone := string(repo.Path)
		stale := git(t, clone, "rev-parse", "HEAD")
		commitFiles(t, repo.Remote, map[string]string{"main.txt": "new main"}, "advance main")
		kept := func(name contract.Key) string {
			return refIn(t, repo.Path, "refs/faro/branch/"+hex.EncodeToString([]byte(name)))
		}
		main := git(t, repo.Remote, "rev-parse", "HEAD")
		tips := map[contract.Key]string{}
		for _, branch := range []contract.Key{"a", "a/b"} {
			git(t, repo.Remote, "switch", "-c", string(branch), "main")
			commitFiles(t, repo.Remote, map[string]string{"base.txt": string(branch)}, "advance base")
			tips[branch] = git(t, repo.Remote, "rev-parse", "HEAD")
			git(t, repo.Remote, "switch", "main")
			f := preparedRun(t)
			withGit(t, f, lookGit(t))
			out := runDev(t, f, devRun{repo: repo, base: &branch, memMiB: 4096, edit: func(t *testing.T, ws string) {
				equal(t, "temporary pins", refIn(t, repo.Path, "refs/faro/pin/"), "")
				equal(t, "clone main", git(t, clone, "rev-parse", "HEAD"), stale)
				git(t, clone, "reflog", "expire", "--expire=now", "--all")
				git(t, clone, "gc", "--prune=now")
				equal(t, "main after pruning", kept("main"), main)
				for name, pin := range tips {
					equal(t, string(name)+" after pruning", kept(name), pin)
				}
				equal(t, "borrowed contents", git(t, ws, "show", "HEAD:base.txt"), string(branch))
				addNote(t, ws)
			}})
			succeededOnce(t, out.detail)
			git(t, repo.Remote, "branch", "-D", string(branch))
		}
	})
}
