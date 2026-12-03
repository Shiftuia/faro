package step9_test

import (
	"context"
	"runtime"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

type candidate struct {
	worker.InvocationResult
	session       *string
	sevenDayReset *contract.Timestamp
}

type binding struct {
	process worker.Process
	// runners is the payload's registry of Runner adapters by route cli.
	runners map[contract.CLI]worker.Runner
	run     func(context.Context, worker.Invocation) (candidate, error)
}

// TestClaudeRunner runs the Claude CLI runner on the host against the fake CLI.
func TestClaudeRunner(t *testing.T) {
	requireLinuxRunner(t)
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
	requireLinuxRunner(t)
	withProductionRunner(t, testRoundTwo)
}

func requireLinuxRunner(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the original runner scenarios use the Linux payload identity")
	}
}

func withProductionRunner(t *testing.T, run func(*testing.T)) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the runner scenarios use a Unix shell and process groups")
	}
	run(t)
}
