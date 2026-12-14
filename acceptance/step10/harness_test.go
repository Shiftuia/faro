package step10_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

const runID contract.UUID = "0193a1b2-c3d4-7e5f-8a9b-000000000002"

const image = "localhost/faro-fixture@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type containerSettings struct {
	executable      string
	verifyPlacement func(context.Context, int) error
	// environ is the environment Podman runs with, standing in for the daemon's own: nil leaves the adapter's
	// default, a test's host variables go here rather than into the process environment it shares.
	environ []string
}

// keepHostPATH leaves PATH as go test started it, for the realproc build alone.
var keepHostPATH bool

// hostPATH is the PATH go test started with. Only a host tool a test names itself (go, gitleaks) is looked up on
// it, and only with an explicit environment.
var hostPATH string

// TestMain fixes the process environment once, before any test, so tests share it and run in parallel: PATH holds
// the host's git alone, so a fake a test fails to inject cannot resolve a host agent CLI or Podman. The fake Podman
// process (fakeDirEnv) re-enters this binary and needs none of it; the realproc build keeps the host's PATH.
func TestMain(m *testing.M) {
	hostPATH = os.Getenv("PATH")
	if os.Getenv(fakeDirEnv) != "" || keepHostPATH {
		os.Exit(m.Run())
	}
	os.Exit(runWithGitOnlyPath(m))
}

func runWithGitOnlyPath(m *testing.M) int {
	bin, err := os.MkdirTemp("", "faro-t10-bin-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(bin) }()
	// Without a host git, every test that needs one fails on its own lookGit. The host's git is reached through
	// faultingGit, which runs it unchanged unless a test planted a git fault.
	if git, err := exec.LookPath("git"); err == nil {
		rm, err := exec.LookPath("rm")
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := fakebin.Write(filepath.Join(bin, "git"), []byte(faultingGit(git, rm)), 0o700); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if err := os.Setenv("PATH", bin); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}

// lookHost resolves name on hostPATH, as exec.LookPath would on the PATH go test started with.
func lookHost(name string) (string, error) {
	for _, dir := range filepath.SplitList(hostPATH) {
		if dir == "" {
			continue
		}
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

func inSet(set map[string]string, name string) bool {
	_, ok := set[name]
	return ok
}

// hostCommand is name from hostPATH with the process environment but hostPATH, for a host tool the suite runs.
func hostCommand(t *testing.T, ctx context.Context, name string, args ...string) *exec.Cmd {
	t.Helper()
	path, err := lookHost(name)
	must(t, err)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "PATH="+hostPATH)
	return cmd
}

// environWith is the process environment with each of set in place of any variable of its name.
func environWith(set map[string]string) []string {
	out := make([]string, 0, len(set))
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !inSet(set, name) {
			out = append(out, kv)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(set)) {
		out = append(out, name+"="+set[name])
	}
	return out
}

func withAdapter(t *testing.T, test func(*testing.T)) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux container adapter")
	}
	test(t)
}

// withTimeout bounds calls and child processes the test only needs to end.
func withTimeout(t *testing.T) context.Context {
	t.Helper()
	return livewait.Context(t)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	must(t, err)
	return raw
}

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	must(t, err)
	must(t, os.WriteFile(path, raw, 0600))
}

func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }

func exampleJob(t *testing.T) contract.Job {
	t.Helper()
	return example[struct{ Payload struct{ Job contract.Job } }](t, "command.start-job").Payload.Job
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "faro-t10-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(dir)) })
	return dir
}

func runName(run contract.UUID) string {
	return "faro-" + strings.ReplaceAll(string(run), "-", "")
}

type forbiddenHostProcess struct{}

func (forbiddenHostProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{
		Pid: 901, PidStartTime: 1234, BootID: "6f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b",
	}, nil
}

func (forbiddenHostProcess) Run(context.Context, worker.Invocation) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, errors.New("agent reached host process: isolated container runtime missing or bypassed")
}

func optional[T ~string](value *T) string {
	if value == nil {
		return ""
	}
	return string(*value)
}
