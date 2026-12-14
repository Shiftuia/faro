package codex_test

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/codexcli"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

func podmanState(f *fakeCodex, name string) []string {
	raw, _ := os.ReadFile(filepath.Join(f.root, "podman-state", name))
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// AC-2: a codex turn in the agent container sees its account's home, mounted read-write at the
// same path and named by CODEX_HOME, so Codex refreshes its own login in place: the refresh
// lands in the account's auth.json, and no copy of it exists anywhere the run owns. A review
// (ro) job's workspace stays mounted read-only: the mount, not Codex, keeps it unwritten. No
// login token reaches any podman argv, and the host's key variables are not passed through.
func TestCodexAccountHomeIsMountedNeverCopied(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux container runtime test")
	}
	f := newFakeCodex(t)
	must(t, fakebin.Write(filepath.Join(f.root, "podman"), read(t, "testdata/fake-podman"), 0o700))
	accounts := filepath.Join(f.root, "accounts")
	a := newAccount(t, accounts)
	job := codexJob(t, f.root, a)
	job.WorkspaceKind = contract.WorkspaceKindRoMain
	job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRo}
	refreshed := loginJSON("codex-fixture-access-refreshed", "codex-fixture-refresh-refreshed")
	p := succeed(t, researchBody(t))
	p.refresh = refreshed
	f.plan(t, p)

	rt := podman.New(podman.Settings{
		Executable: filepath.Join(f.root, "podman"),
		VerifyPlacement: func(_ context.Context, pid int) error {
			if pid != 4242 {
				return fmt.Errorf("unexpected pid %d", pid)
			}
			return nil
		},
	})
	t.Cleanup(func() {
		ctx, cancel := livewait.Detached(t)
		defer cancel()
		_ = rt.Close(ctx, job)
	})
	got, err := rt.Run(livewait.Context(t), worker.Invocation{Job: job, Runner: codexcli.New(), Stdin: []byte(prompt)})
	must(t, err)
	if got.Failure != nil || got.Result == nil {
		t.Fatalf("container turn: failure %+v, result %v", got.Failure, got.Result)
	}

	create := podmanState(f, "create-args")
	workspace := string(job.Paths.Workspace)
	if !slices.Contains(create, a.home+":"+a.home+":rw") && !slices.Contains(create, a.home+":"+a.home) {
		t.Errorf("podman create %q does not mount the account home %s read-write at its own path", create, a.home)
	}
	if !slices.Contains(create, workspace+":"+workspace+":ro") {
		t.Errorf("podman create %q does not mount the review workspace read-only", create)
	}
	execArgs := podmanState(f, "exec-args")
	if !slices.Contains(execArgs, "CODEX_HOME="+a.home) {
		t.Errorf("podman exec %q does not set CODEX_HOME to the account home", execArgs)
	}
	for _, arg := range slices.Concat(create, execArgs) {
		if strings.Contains(arg, accessCanary) || strings.Contains(arg, refreshCanary) {
			t.Errorf("a login token reached podman: %q", arg)
		}
		if strings.Contains(arg, a.auth) {
			t.Errorf("podman names the login file itself: %q", arg)
		}
		if arg == "OPENAI_API_KEY" || arg == "CODEX_API_KEY" || strings.HasPrefix(arg, "OPENAI_API_KEY=") || strings.HasPrefix(arg, "CODEX_API_KEY=") {
			t.Errorf("podman passes %q into the container", arg)
		}
	}
	if home := f.field(t, 1, "codex-home"); home != a.home {
		t.Errorf("the CLI in the container saw CODEX_HOME %q, want %s", home, a.home)
	}
	if login := read(t, a.auth); !bytes.Equal(login, refreshed) {
		t.Errorf("the account's auth.json = %q, want the CLI's refresh written in place", login)
	}
	for _, root := range []string{string(job.Paths.RunDir), workspace, string(job.Paths.TempRoot)} {
		must(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Name() == "auth.json" {
				t.Errorf("a copy of the login at %s", path)
			}
			return nil
		}))
	}
}

// AC-2: two codex accounts are two homes; each turn mounts and names its own route's home and
// no other, so concurrent turns on one account share it and turns on two accounts never cross.
func TestCodexEachTurnUsesItsOwnAccountsHome(t *testing.T) {
	f := newFakeCodex(t)
	first := newAccount(t, filepath.Join(f.root, "a"))
	second := newAccount(t, filepath.Join(f.root, "b"))
	for i, a := range []account{first, second} {
		job := codexJob(t, filepath.Join(f.root, fmt.Sprint("run", i)), a)
		job.Spec.Agent.Route.AccountID = contract.Key(fmt.Sprint("codex-", i))
		f.plan(t, succeed(t, researchBody(t)))
		if got := runTurn(t, job); got.Failure != nil {
			t.Fatalf("turn %d: %+v", i, got.Failure)
		}
		if home := f.field(t, i+1, "codex-home"); home != a.home {
			t.Errorf("turn %d ran with CODEX_HOME %q, want %s", i, home, a.home)
		}
	}
}
