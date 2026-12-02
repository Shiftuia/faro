package step10_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const (
	runID        contract.UUID = "0193a1b2-c3d4-7e5f-8a9b-000000000002"
	instanceID   contract.UUID = "0193a1b2-c3d4-7e5f-8a9b-000000000040"
	deploymentID contract.UUID = "0193a1b2-c3d4-7e5f-8a9b-000000000041"
	image                      = "localhost/faro-fixture@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

type containerSettings struct {
	executable, image, proxySocket string
	instanceID, deploymentID       contract.UUID
	verifyPlacement                func(context.Context, int) error
	// proxyDial and proxyAllowed, when set, make the runtime serve the run's
	// own model proxy on proxySocket (X-49).
	proxyDial    func(context.Context, string, string) (net.Conn, error)
	proxyAllowed []string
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
