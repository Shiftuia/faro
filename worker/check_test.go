package worker

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/worker/prepare"
)

// selfContainingSandbox fails as a node's does when the git that makes the workspace self-contained fails.
type selfContainingSandbox struct{ window time.Duration }

func (s selfContainingSandbox) RunCommand(ctx context.Context, spec CommandSpec) (CommandResult, error) {
	return CommandResult{}, prepare.SelfContain(ctx, s.window, spec.Job)
}

// A transient end, unlike spawn_error, keeps the retry on the backoff ladder and says nothing against the node.
func TestANodeChecksDeadRepackIsTransientForItsRunAndAnExitIsNot(t *testing.T) {
	for name, tc := range map[string]struct {
		git    string
		window time.Duration
		class  contract.FailureClass
		detail string
	}{
		"killed":  {"kill -KILL $$", time.Minute, contract.FailureClassTransient, "00000000-0000-4000-8000-000000000001"},
		"stalled": {"exec sleep 30", 100 * time.Millisecond, contract.FailureClassTransient, "00000000-0000-4000-8000-000000000001"},
		"refused": {"exit 128", time.Minute, contract.FailureClassSpawnError, "sandbox"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			bin, workspace, runDir := filepath.Join(root, "bin"), filepath.Join(root, "ws"), filepath.Join(root, "run")
			writeTree(t, workspace, map[string]string{".git/objects/info/alternates": "/clone/.git/objects\n"})
			writeTree(t, bin, map[string]string{"git": "#!/bin/sh\n" + tc.git + "\n"})
			if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(runDir, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			outputBytes, timeoutS, node := 4096, 600, contract.Key("node")
			job := contract.Job{StageRunID: "00000000-0000-4000-8000-000000000001", Kind: contract.StageKindCheck,
				WorkspaceKind: contract.WorkspaceKindRoMain, Placement: &node,
				Paths: contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace)},
				Spec:  contract.JobSpec{Check: &contract.CheckSpec{Image: "toolchain", OutputBytes: &outputBytes, TimeoutS: &timeoutS}},
				Dev:   &contract.DevSpec{CheckArgv: []string{"make", "check"}},
				Repos: []contract.JobReposElem{{RepoID: "faro", ClonePath: "/clone", Checkout: &contract.JobReposElemCheckout{}}}}

			w := New(Dependencies{Sandbox: selfContainingSandbox{window: tc.window}})
			if err := w.execCheck(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(runDir, exitFile))
			if err != nil {
				t.Fatal(err)
			}
			var got exitRecord
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			want := failure(tc.class, tc.detail, "", nil)
			if got.Failure == nil || got.Failure.Class != want.Class || got.Failure.Signature != want.Signature {
				t.Fatalf("failure %+v, want %s signed by %q", got.Failure, tc.class, tc.detail)
			}
		})
	}
}

// Every run of a repo writes a branch's one kept ref, so a lock a dead git left there must not outlive it.
func TestAFetchClearsTheLockADeadGitLeftOnAKeptRef(t *testing.T) {
	root := t.TempDir()
	remote, clone := filepath.Join(root, "remote"), filepath.Join(root, "clone")
	git := func(dir string, args ...string) {
		t.Helper()
		flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Faro", "-c", "user.email=faro@example.invalid"}
		if _, err := gitx.Run(t.Context(), gitx.Options{Timeout: time.Minute}, dir, append(flags, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	git(root, "init", "-q", "-b", "main", remote)
	git(remote, "commit", "-q", "--allow-empty", "-m", "base")
	git(root, "clone", "-q", remote, clone)
	kept := keptNamespace + hex.EncodeToString([]byte("main"))
	writeTree(t, clone, map[string]string{".git/" + kept + ".lock": ""})

	w := New(Dependencies{GitFetchTimeout: time.Minute})
	repo := contract.JobReposElem{RepoID: "faro", ClonePath: contract.AbsPath(clone), MainBranch: "main"}
	if err := w.fetchPin(t.Context(), repo, remote, "main", pinNamespace+"run"); err != nil {
		t.Fatal(err)
	}
	git(clone, "show-ref", "--verify", "--quiet", kept)
}
