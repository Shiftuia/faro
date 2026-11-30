package step9_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

var errRunnerUnavailable = errors.New("step 9 runner unavailable: adapters/claude has no implementation of worker.Process")

type candidate struct {
	worker.InvocationResult
	session       *string
	sevenDayReset *contract.Timestamp
}

type binding struct {
	process worker.Process
	run     func(context.Context, worker.Invocation, string, string) (candidate, error)
}

// TestClaudeRunner substitutes the constructor binding when the adapter exists.
// This keeps the same port assertions buildable before the implementation lands.
func TestClaudeRunner(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		t.Run("fixtures", testFixtures)
		t.Run("repair", testRepair)
		t.Run("resume-and-transcript", testResume)
		t.Run("watchdogs", testWatchdogs)
		t.Run("runner-and-credentials", testRunnerIdentity)
		t.Run("prompt", testPrompt)
	})
}

func TestClaudeRoundTwo(t *testing.T) {
	withProductionRunner(t, testRoundTwo)
}

func withProductionRunner(t *testing.T, run func(*testing.T)) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the fake executable and unit scenarios run on Linux")
	}
	if !productionBinding && adapterExists(t) {
		root, err := filepath.Abs("../..")
		must(t, err)
		here := filepath.Join(root, "acceptance", "step9")
		overlay := filepath.Join(t.TempDir(), "overlay.json")
		write(t, overlay, encode(t, map[string]any{"Replace": map[string]string{
			filepath.Join(here, "binding_test.go"): filepath.Join(here, "testdata", "production.go"),
		}}))
		cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-overlay", overlay,
			"-run", t.Name(), "./acceptance/step9")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		must(t, err)
		return
	}
	run(t)
}

func adapterExists(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat("../../adapters/claude")
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	must(t, err)
	return true
}
