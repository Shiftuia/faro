package agy_test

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
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// An agy account is a HOME directory, named by the account's token_file, as a Codex account is
// its CODEX_HOME (ADR 0033): checked to be an existing directory, never a link, and never read
// into a secret, since agy signs in and refreshes in place there. A missing home, a file and a
// link are refused, and an error never names what the home holds.
func TestAgyAccountIsItsHomeCheckedNeverHandedOver(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	runner := agycli.New()
	a := newAccount(t, root)
	secrets, err := runner.Secrets(a.home)
	if err != nil || len(secrets) != 0 {
		t.Fatalf("Secrets(account home) = %d secrets, %v; want none and no error", len(secrets), err)
	}
	for _, tc := range []struct {
		name    string
		corrupt func(t *testing.T) string
	}{
		{"missing", func(t *testing.T) string { return filepath.Join(root, "absent", "agy-home") }},
		{"a-file", func(t *testing.T) string { return a.login }},
		{"a-link", func(t *testing.T) string {
			link := filepath.Join(root, "linked-home")
			must(t, os.Symlink(a.home, link))
			return link
		}},
		{"relative", func(t *testing.T) string { return "agy-home" }},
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

func podmanState(f *fakeAgy, name string) []string {
	raw, _ := os.ReadFile(filepath.Join(f.root, "podman-state", name))
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// An agy turn in the agent container sees its account's home mounted read-write at the same
// path and named by HOME, so agy refreshes its own sign-in in place: the refresh lands in the
// account's home, and nothing of the home exists anywhere the run owns. A review (ro) job's
// workspace stays mounted read-only. No sign-in reaches any podman argv, and the host's API
// key variables are not passed through.
func TestAgyAccountHomeIsMountedNeverCopied(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux container runtime test")
	}
	f := newFakeAgy(t)
	must(t, fakebin.Write(filepath.Join(f.root, "podman"), read(t, "testdata/fake-podman"), 0o700))
	a := newAccount(t, filepath.Join(f.root, "accounts"))
	job := agyJob(t, f.root, a, geminiModel)
	job.WorkspaceKind = contract.WorkspaceKindRoMain
	job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRo}
	refreshed := loginJSON("agy-fixture-login-refreshed")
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
	got, err := rt.Run(livewait.Context(t), worker.Invocation{Job: job, Runner: agycli.New(), Stdin: []byte(prompt)})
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
	if !slices.Contains(execArgs, "HOME="+a.home) {
		t.Errorf("podman exec %q does not set HOME to the account home", execArgs)
	}
	for _, arg := range slices.Concat(create, execArgs) {
		if strings.Contains(arg, loginCanary) || strings.Contains(arg, hostKeyCanary) {
			t.Errorf("a credential reached podman: %q", arg)
		}
		if strings.Contains(arg, a.login) {
			t.Errorf("podman names the sign-in file itself: %q", arg)
		}
		for _, key := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS"} {
			if arg == key || strings.HasPrefix(arg, key+"=") {
				t.Errorf("podman passes %q into the container", arg)
			}
		}
	}
	if home := f.field(t, 1, "home"); home != a.home {
		t.Errorf("the CLI in the container saw HOME %q, want %s", home, a.home)
	}
	if login := read(t, a.login); !bytes.Equal(login, refreshed) {
		t.Errorf("the account's sign-in = %q, want the CLI's refresh written in place", login)
	}
	for _, root := range []string{string(job.Paths.RunDir), workspace, string(job.Paths.TempRoot)} {
		must(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Name() == ".gemini" || d.Name() == "oauth_creds.json" {
				t.Errorf("a copy of the account's home at %s", path)
			}
			return nil
		}))
	}
}

// Two agy accounts are two homes; each turn names and mounts its own route's home and no
// other, so turns on two accounts never cross.
func TestAgyEachTurnUsesItsOwnAccountsHome(t *testing.T) {
	f := newFakeAgy(t)
	first := newAccount(t, filepath.Join(f.root, "a"))
	second := newAccount(t, filepath.Join(f.root, "b"))
	for i, a := range []account{first, second} {
		job := agyJob(t, filepath.Join(f.root, fmt.Sprint("run", i)), a, geminiModel)
		job.Spec.Agent.Route.AccountID = contract.Key(fmt.Sprint("agy-", i))
		f.plan(t, succeed(t, researchBody(t)))
		if got := runTurn(t, job); got.Failure != nil {
			t.Fatalf("turn %d: %+v", i, got.Failure)
		}
		if home := f.field(t, i+1, "home"); home != a.home {
			t.Errorf("turn %d ran with HOME %q, want %s", i, home, a.home)
		}
		plan, err := agycli.New().Turn(worker.Invocation{Job: job, Runner: agycli.New(), Stdin: []byte(prompt)})
		must(t, err)
		if mounts := plan.Mounts(); !slices.Equal(mounts, []string{a.home}) {
			t.Errorf("turn %d mounts %q, want only its account's home %s", i, mounts, a.home)
		}
	}
}
