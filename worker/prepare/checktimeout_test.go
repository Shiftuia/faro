package prepare

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
)

// contractAt is a repo whose main holds a faro-contract.toml with a [dev.check] timeout_s, read the way Prepare reads it.
func contractAt(t *testing.T, timeoutS int) (*contract.RepoContract, error) {
	t.Helper()
	ctx := context.Background()
	clone := filepath.Join(t.TempDir(), "clone")
	if err := os.Mkdir(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := gitx.Run(ctx, gitx.Options{Timeout: time.Minute, Env: []string{
			"GIT_AUTHOR_NAME=Faro", "GIT_AUTHOR_EMAIL=faro@example.invalid",
			"GIT_COMMITTER_NAME=Faro", "GIT_COMMITTER_EMAIL=faro@example.invalid",
		}}, clone, append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		if err != nil {
			t.Fatalf("git %q: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	body := "contract = \"faro.repo-contract.v1\"\nrepo_id = \"fixture\"\nenv = []\n\n[dev]\ntoolchain = \"build\"\n" +
		"protected_paths = []\nscratch_mib = 1024\n\n[dev.check]\nargv = [\"make\", \"check\"]\ntimeout_s = " + strconv.Itoa(timeoutS) + "\n"
	if err := os.WriteFile(filepath.Join(clone, repoContractFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	repo := contract.JobReposElem{RepoID: "fixture", ClonePath: contract.AbsPath(clone)}
	return ReadRepoContract(ctx, time.Minute, repo, contract.GitSHA(git("rev-parse", "HEAD")))
}

// The largest [dev.check] timeout_s a contract may declare is read and published as the check's own: the step10
// landing flow runs 3600 s end to end, this pins the inclusive upper bound (contract.MaxCheckTimeoutS) that flow never
// submits, and one past it, which the contract's owner must be told about.
func TestTheLargestCheckTimeoutIsPublishedAndOnePastItIsRefused(t *testing.T) {
	declared, err := contractAt(t, contract.MaxCheckTimeoutS)
	if err != nil {
		t.Fatalf("a contract with timeout_s %d: %v", contract.MaxCheckTimeoutS, err)
	}
	_, spec, err := ResolveCheck("fixture", &contract.DevSpec{}, declared, 4096, "check-image")
	if err != nil {
		t.Fatal(err)
	}
	if spec.TimeoutS == nil || *spec.TimeoutS != contract.MaxCheckTimeoutS {
		t.Errorf("published check spec %+v, want timeout_s %d", spec, contract.MaxCheckTimeoutS)
	}
	if _, err := contractAt(t, contract.MaxCheckTimeoutS+1); !errors.Is(err, ErrRepoContract) {
		t.Errorf("a contract with timeout_s %d: %v, want ErrRepoContract", contract.MaxCheckTimeoutS+1, err)
	}
}
