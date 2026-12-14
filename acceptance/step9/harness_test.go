package step9_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
)

type replay struct {
	heartbeat      []byte
	stdout, stderr []byte
	transcript     string
	code           int
	action         string
	bindSession    bool
}

type fakeCLI struct {
	root, home, tokenFile string
}

func fakeClaude(t *testing.T, plans ...replay) fakeCLI {
	t.Helper()
	// macOS can put the temporary directory under the /var symlink.
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for _, name := range []string{"calls", "plan", "account/projects", "home"} {
		must(t, os.MkdirAll(filepath.Join(root, name), 0700))
	}
	tokenFile := filepath.Join(root, "account.token")
	write(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN=step9-fixture-token\n"))
	f := fakeCLI{root, filepath.Join(root, "account"), tokenFile}
	for i, p := range plans {
		f.plan(t, i+1, p)
	}
	must(t, fakebin.Write(filepath.Join(root, "claude"), read(t, "testdata/fake-claude"), 0700))
	// Install an exclusive PATH. Even a failed fake lookup cannot find a host CLI.
	t.Setenv("PATH", root)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "home"))
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	return f
}

// plan scripts the fake's nth process.
func (f fakeCLI) plan(t *testing.T, n int, p replay) {
	t.Helper()
	prefix := filepath.Join(f.root, "plan", strconv.Itoa(n))
	write(t, prefix+".stdout", p.stdout)
	write(t, prefix+".stderr", p.stderr)
	write(t, prefix+".exit", []byte(strconv.Itoa(p.code)))
	write(t, prefix+".action", []byte(p.action))
	if p.heartbeat != nil {
		write(t, prefix+".heartbeat", p.heartbeat)
	}
	if p.bindSession {
		write(t, prefix+".bind-session", nil)
	}
	if p.transcript != "" {
		write(t, prefix+".transcript", []byte(p.transcript))
	}
}

func (f fakeCLI) call(t *testing.T, n int, field string) []byte {
	t.Helper()
	return read(t, filepath.Join(f.root, "calls", strconv.Itoa(n), field))
}

func (f fakeCLI) argv(t *testing.T, n int) []string {
	t.Helper()
	return strings.Split(strings.TrimSuffix(string(f.call(t, n, "argv")), "\x00"), "\x00")
}

func (f fakeCLI) count(t *testing.T, want int) {
	t.Helper()
	got, err := os.ReadDir(filepath.Join(f.root, "calls"))
	must(t, err)
	eq(t, "CLI invocation count", len(got), want)
}

// testContext bounds a fake CLI turn the test only needs to end; watchdogs
// under test run on the job's own timeouts.
func (f fakeCLI) testContext(t *testing.T) context.Context {
	t.Helper()
	return livewait.Context(t)
}

// AC-1. The PATH fake is executable and can deliver the fixture bytes and status.
func TestFakeClaudeReplay(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fake executable runs on Linux")
	}
	raw := fixture(t, "sigterm")
	bound := withSession(fixture(t, "structured-ok"), "a1", "__FARO_SESSION__")
	f := fakeClaude(t,
		replay{stdout: raw, stderr: []byte("fake stderr\n"), code: 143},
		replay{stdout: bound, bindSession: true, transcript: "native transcript bytes\n"},
	)
	cmd := exec.CommandContext(f.testContext(t), filepath.Join(f.root, "claude"), "--fake-replay")
	cmd.Stdin = strings.NewReader("test prompt")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	got, err := cmd.Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 143 {
		t.Fatalf("fake exit = %v, want 143", err)
	}
	eq(t, "raw stdout", string(got), string(raw))
	eq(t, "raw stderr", stderr.String(), "fake stderr\n")
	eq(t, "stdin", string(f.call(t, 1, "stdin")), "test prompt")

	cwd := filepath.Join(f.root, "with.dot")
	must(t, os.Mkdir(cwd, 0700))
	t.Setenv("CLAUDE_CONFIG_DIR", f.home)
	cmd = exec.CommandContext(f.testContext(t), filepath.Join(f.root, "claude"), "--session-id", initialSession)
	cmd.Dir = cwd
	got, err = cmd.Output()
	must(t, err)
	eq(t, "bound fixture", string(got), string(forSession(fixture(t, "structured-ok"), "a1")))
	project := strings.NewReplacer("/", "-", ".", "-").Replace(cwd)
	path := filepath.Join(f.home, "projects", project, initialSession+".jsonl")
	eq(t, "fake native transcript", string(read(t, path)), "native transcript bytes\n")
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	return read(t, filepath.Join("..", "..", "testdata", "claude", name+".stdout.jsonl"))
}

func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	must(t, err)
	return raw
}

func write(t *testing.T, path string, raw []byte) {
	t.Helper()
	must(t, os.WriteFile(path, raw, 0600))
}

func encode(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	must(t, err)
	return raw
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eq[T comparable](t *testing.T, field string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", field, got, want)
	}
}

func hash(raw []byte) contract.SHA256 {
	return contract.SHA256(fmt.Sprintf("%x", sha256.Sum256(raw)))
}

func flag(t *testing.T, args []string, name string) string {
	t.Helper()
	for i, arg := range args {
		if arg == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	t.Fatalf("%s missing from CLI argv %q", name, args)
	return ""
}
