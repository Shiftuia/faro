package step10_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const (
	runID      contract.UUID = "0193a1b2-c3d4-7e5f-8a9b-000000000002"
	instanceID contract.UUID = "0193a1b2-c3d4-7e5f-8a9b-000000000040"
	image                    = "localhost/faro-fixture@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

type containerSettings struct {
	executable, image, proxySocket string
	instanceID                     contract.UUID
	verifyPlacement                func(context.Context, int) error
}

// The overlay only binds the test to the adapter's public constructor.
func withAdapter(t *testing.T, test func(*testing.T)) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux container adapter")
	}
	if productionBinding {
		test(t)
		return
	}
	root, err := filepath.Abs("../..")
	must(t, err)
	_, err = os.Stat(filepath.Join(root, "adapters", "podman"))
	if errors.Is(err, fs.ErrNotExist) {
		test(t)
		return
	}
	must(t, err)
	here := filepath.Join(root, "acceptance", "step10")
	overlay := filepath.Join(t.TempDir(), "overlay.json")
	writeJSON(t, overlay, map[string]any{"Replace": map[string]string{
		filepath.Join(here, "binding_test.go"): filepath.Join(here, "testdata", "production.go"),
	}})
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-overlay", overlay, "-run", t.Name(), "./acceptance/step10")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	must(t, err)
}

func withTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(cancel)
	return ctx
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

func example[T any](t *testing.T, name string) T {
	t.Helper()
	var envelope struct{ Instance T }
	must(t, json.Unmarshal(read(t, filepath.Join("..", "..", "contracts", "examples", name+".json")), &envelope))
	return envelope.Instance
}

func exampleJob(t *testing.T) contract.Job {
	t.Helper()
	return example[struct{ Payload struct{ Job contract.Job } }](t, "command.start-job").Payload.Job
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "faro-t10-")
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
