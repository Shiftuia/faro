package opencode_test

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
	"github.com/Shiftuia/faro/adapters/opencodecli"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// AC-1: an opencode account is a HOME directory checked by worker.CheckHomeAccount, never a file
// or symlink, yielding no secret, and errors never leak its auth content.
func TestOpencodeAccountIsItsHomeCheckedNeverHandedOver(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	runner := opencodecli.New()
	a := newAccount(t, root)
	secrets, err := runner.Secrets(a.home)
	if err != nil || len(secrets) != 0 {
		t.Fatalf("Secrets(account home) = %d secrets, %v; want none and no error", len(secrets), err)
	}
	for _, tc := range []struct {
		name    string
		corrupt func(t *testing.T) string
	}{
		{"missing", func(t *testing.T) string { return filepath.Join(root, "absent", "opencode-home") }},
		{"a-file", func(t *testing.T) string { return a.login }},
		{"a-link", func(t *testing.T) string {
			link := filepath.Join(root, "linked-home")
			must(t, os.Symlink(a.home, link))
			return link
		}},
		{"relative", func(t *testing.T) string { return "opencode-home" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.Secrets(tc.corrupt(t))
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), loginCanary) {
				t.Errorf("error names the sign-in: %v", err)
			}
		})
	}
}

func podmanState(f *fakeOpencode, name string) []string {
	raw, _ := os.ReadFile(filepath.Join(f.root, "podman-state", name))
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// AC-1: in a container, the opencode account's HOME is mounted read-write at its own path and
// never copied; a read-only stage's workspace stays read-only, and no host API key reaches podman.
func TestOpencodeAccountHomeIsMountedNeverCopied(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux container runtime test")
	}
	f := newFakeOpencode(t)
	must(t, fakebin.Write(filepath.Join(f.root, "podman"), read(t, "testdata/fake-podman"), 0o700))
	a := newAccount(t, filepath.Join(f.root, "accounts"))
	job := opencodeJob(t, f.root, a, freeModel)
	job.WorkspaceKind = contract.WorkspaceKindRoMain
	job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRo}
	refreshed := loginJSON("opencode-fixture-login-refreshed")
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
	got, err := rt.Run(livewait.Context(t), worker.Invocation{Job: job, Runner: opencodecli.New(), Stdin: []byte(prompt)})
	must(t, err)
	if got.Failure != nil || got.Result == nil {
		t.Fatalf("container turn: failure %+v, result %v", got.Failure, got.Result)
	}
	checkContainerIsolation(t, f, job, a, refreshed)
}

func checkContainerIsolation(t *testing.T, f *fakeOpencode, job contract.Job, a account, refreshed []byte) {
	t.Helper()
	create := podmanState(f, "create-args")
	workspace := string(job.Paths.Workspace)
	if !slices.Contains(create, a.home+":"+a.home+":rw") && !slices.Contains(create, a.home+":"+a.home) {
		t.Errorf("podman create %q does not mount account home %s read-write", create, a.home)
	}
	if !slices.Contains(create, workspace+":"+workspace+":ro") {
		t.Errorf("podman create %q does not mount ro workspace read-only", create)
	}
	execArgs := podmanState(f, "exec-args")
	if !slices.Contains(execArgs, "HOME="+a.home) {
		t.Errorf("podman exec %q does not set HOME=%s", execArgs, a.home)
	}
	for _, arg := range slices.Concat(create, execArgs) {
		if strings.Contains(arg, loginCanary) || strings.Contains(arg, hostKeyCanary) {
			t.Errorf("a credential reached podman: %q", arg)
		}
		for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY", "OPENCODE_API_KEY"} {
			if arg == key || strings.HasPrefix(arg, key+"=") {
				t.Errorf("podman passes %q into the container", arg)
			}
		}
	}
	if login := read(t, a.login); !bytes.Equal(login, refreshed) {
		t.Errorf("account sign-in = %q, want in-place refresh", login)
	}
	for _, root := range []string{string(job.Paths.RunDir), workspace, string(job.Paths.TempRoot)} {
		must(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Name() == "auth.json" {
				t.Errorf("a copy of the account's auth file at %s", path)
			}
			return nil
		}))
	}
}
