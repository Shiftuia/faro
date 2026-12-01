package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/adapters/claude"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worker"
)

// runPayload is `faro worker exec`, the payload of a stage run's unit: it needs
// no config, database or daemon, only the run directory. A unit's stop ends it
// and the CLI it runs. It returns the process's exit status.
func runPayload(runDir string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Per-run container isolation is verified before any podman command can
	// run: a misconfigured or unplaced payload is refused here, never after
	// a container has already started (K-90, INV-3).
	agentRuntime, err := agentContainerRuntime(runDir)
	if err != nil {
		slog.Error("worker_exec_failed", "error", err.Error())
		return 1
	}
	deps := worker.Dependencies{Process: claude.New(), AgentRuntime: agentRuntime, Now: time.Now, Rules: resultRules}
	payload := worker.New(deps)
	// A clean cancellation is never worth a failed exit or this log line:
	// Exec returns nil for it, and non-nil only for a failure worth
	// surfacing, teardown failures included (K-87, kfix7 round 2).
	if err := payload.Exec(ctx, runDir); err != nil {
		slog.Error("worker_exec_failed", "error", err.Error())
		return 1
	}
	return 0
}

// resultRules are the rules of an output contract that its schema does not state,
// which a payload checks before it asks for a repair, under the policy its job
// carries from the declaration the writer checks the result against.
func resultRules(
	output contract.OutputContract,
	body map[string]any,
	decisionAutoDefault bool,
) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	return task.ResultViolations(output, body, decisionAutoDefault)
}
