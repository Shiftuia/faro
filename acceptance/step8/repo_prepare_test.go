package step8_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Shiftuia/faro/contract"
)

const repoFixtureID = contract.Key("hostres")
const repoTempRoot = "repo-tmp"
const repoMainContents = "contents from origin/main\n"
const repoContractName = "faro-contract.toml"

// K-26. The worker uses the validated origin/main override for the invocation
// while the declared job keeps the configured default. Invalid paths fail closed.
func TestPrepareValidatesRepoTempRoot(t *testing.T) {
	for _, tt := range []struct {
		name, override string
	}{
		{name: "origin-main", override: repoTempRoot},
		{name: "traversal", override: "../escape"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, _ := initPrepareRepo(t, tt.override)
			synctest.Test(t, func(t *testing.T) {
				b := newLab(t, "none")
				defer b.close()
				b.cfg.Repos[0] = repo
				b.bootWithCheckout(func(_ context.Context, j contract.Job) error {
					work := string(j.Paths.Workspace)
					gitPrepare(t, work, "init", "-q")
					gitPrepare(t, work, "fetch", "-q", string(repo.Path), "refs/remotes/origin/main:refs/remotes/origin/main")
					gitPrepare(t, work, "checkout", "-q", "--detach", "origin/main")
					// A working-tree edit is not the declaration on origin/main.
					return os.WriteFile(filepath.Join(work, "faro-contract.toml"),
						read(t, filepath.Join(string(repo.Path), "faro-contract.toml")), 0600)
				})
				j := b.start(b.intakeWithRepos("repo-temp-root", "research.repo", primaryRepo()), "execute")
				want(t, j.Paths.TempRoot, b.cfg.Server.TempRoot)
				if tt.name == "traversal" {
					b.until("invalid override refusal or unexpected start", func() bool {
						return b.state(j) == "failed" || b.units.callCounts().starts > 0
					})
					if b.units.callCounts().starts != 0 {
						t.Fatal("Prepare launched a unit with a parent traversal in origin/main:temp_root")
					}
					b.terminal(j, "failed", "protocol_error")
					b.noPayload(j)
					return
				}
				process := b.invocation(j)
				started := b.started(j, false, true, 1)
				published := parse[contract.Job](t, read(t, b.file(j, "job.json")))
				want(t, published.Paths.TempRoot, b.cfg.Server.TempRoot)
				temp := process.input.Env["TMPDIR"]
				want(t, temp, string(*started.TempDir))
				if filepath.Base(filepath.Dir(temp)) != repoTempRoot {
					t.Fatalf("TMPDIR = %q, want a per-run directory under the origin/main override %q", temp, repoTempRoot)
				}
				b.finish(j)
				b.terminal(j, "succeeded", "")
			})
		})
	}
}

func primaryRepo() []contract.TaskRepo {
	return []contract.TaskRepo{{RepoID: repoFixtureID, Kind: contract.RepoKindPrimary}}
}

func initPrepareRepo(t *testing.T, override string) (contract.ConfigReposElem, string) {
	t.Helper()
	return initNamedPrepareRepo(t, repoFixtureID, override)
}

func initNamedPrepareRepo(t *testing.T, id contract.Key, override string) (contract.ConfigReposElem, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", os.DevNull)
	upstream, clone := t.TempDir(), t.TempDir()
	clone, err := filepath.EvalSymlinks(clone)
	must(t, err)
	write := func(dir, contents, root string) {
		must(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte(contents), 0600))
		must(t, os.WriteFile(filepath.Join(dir, "faro-contract.toml"), []byte(repoDeclaration(id, root)), 0600))
	}
	gitPrepare(t, upstream, "init", "-q", "-b", "main")
	write(upstream, repoMainContents, override)
	gitPrepare(t, upstream, "add", "tracked.txt", "faro-contract.toml")
	gitPrepare(t, upstream, "commit", "-qm", "origin main fixture")
	gitPrepare(t, clone, "clone", "-q", upstream, ".")
	pin := gitPrepare(t, clone, "rev-parse", "origin/main")
	write(clone, "local-only contents\n", "local-tmp")
	gitPrepare(t, clone, "commit", "-qam", "local-only fixture")
	return contract.ConfigReposElem{ID: id, Path: contract.AbsPath(clone), Remote: upstream, MainBranch: "main"}, pin
}

func repoDeclaration(id contract.Key, root string) string {
	return fmt.Sprintf("contract = %q\nrepo_id = %q\nenv = []\ntemp_root = %q\n", "faro.repo-contract.v1", id, root)
}

func gitPrepare(t *testing.T, dir string, args ...string) string {
	t.Helper()
	args = append([]string{"-c", "user.name=Faro", "-c", "user.email=test@example.invalid"}, args...)
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, raw)
	}
	return strings.TrimSpace(string(raw))
}
