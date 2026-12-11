package step10_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// AC-5. The checkout is pinned, has separate object storage and leaves clone administration alone.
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
		checkIndependentObject(t, clone, work, pin)
		must(t, os.Rename(clone, clone+"-parked"))
		if got := git(t, work, "show", "HEAD:pinned.txt"); got != "pinned version" {
			t.Errorf("pinned object cannot be read with the clone absent, got %q", got)
		}
	})
}

func checkIndependentObject(t *testing.T, clone, work, pin string) {
	t.Helper()
	loose := filepath.Join("objects", pin[:2], pin[2:])
	original, err := os.Stat(filepath.Join(clone, ".git", loose))
	must(t, err)
	admin := git(t, work, "rev-parse", "--absolute-git-dir")
	local, err := os.Stat(filepath.Join(admin, loose))
	if os.IsNotExist(err) {
		// The checkout may store the commit in a private pack.
		return
	}
	must(t, err)
	if os.SameFile(original, local) {
		t.Error("the pinned Git object is hard-linked to the source clone")
	}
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

// Round 2 AC-5. An independent checkout must dissociate from an upstream
// object store even when the Faro clone itself borrows all its objects.
func TestIndependentCheckoutDissociatesAlternates(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		root := t.TempDir()
		upstream, clone := filepath.Join(root, "upstream"), filepath.Join(root, "clone")
		work, runDir := filepath.Join(root, "work"), filepath.Join(root, "run")
		for _, dir := range []string{upstream, work, runDir} {
			must(t, os.Mkdir(dir, 0700))
		}
		git(t, upstream, "init", "-b", "main", "--object-format=sha1")
		must(t, os.WriteFile(filepath.Join(upstream, "pinned.txt"), []byte("borrowed fixture object"), 0600))
		git(t, upstream, "add", "pinned.txt")
		git(t, upstream, "commit", "-qm", "fixture pin")
		pin := git(t, upstream, "rev-parse", "HEAD")
		git(t, root, "clone", "--shared", upstream, clone)

		job := exampleJob(t)
		job.Repos[0].ClonePath = contract.AbsPath(clone)
		job.Paths.Workspace, job.Paths.RunDir = contract.AbsPath(work), contract.AbsPath(runDir)
		must(t, os.WriteFile(filepath.Join(work, ".faro-owner"), []byte(job.StageRunID), 0600))
		must(t, pinnedCheckout(t.Context(), job, prepare.Pins{job.Repos[0].RepoID: contract.GitSHA(pin)}))
		for _, dir := range []string{upstream, clone} {
			must(t, os.Rename(dir, dir+"-parked"))
		}
		if got := git(t, work, "show", "HEAD:pinned.txt"); got != "borrowed fixture object" {
			t.Errorf("independent checkout read %q after the original stores disappeared", got)
		}
	})
}
