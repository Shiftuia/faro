package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/adapters/claude"
	"github.com/Shiftuia/faro/adapters/vault"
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
	// a container has already started (INV-3).
	agentRuntime, err := agentContainerRuntime(runDir)
	if err != nil {
		slog.Error("worker_exec_failed", "error", err.Error())
		return 1
	}
	deliverers, err := buildDeliverers()
	if err != nil {
		slog.Error("worker_exec_failed", "error", err.Error())
		return 1
	}
	deps := worker.Dependencies{
		Process: claude.New(), AgentRuntime: agentRuntime, Now: time.Now, Rules: resultRules, Deliverers: deliverers,
	}
	payload := worker.New(deps)
	// A clean cancellation is never worth a failed exit or this log line:
	// Exec returns nil for it, and non-nil only for a failure worth
	// surfacing, teardown failures included.
	if err := payload.Exec(ctx, runDir); err != nil {
		slog.Error("worker_exec_failed", "error", err.Error())
		return 1
	}
	return 0
}

// buildDeliverers is the payload's own registry of Deliverer adapters, by the
// key a declaration's deliver_target may name (ADR 0030). Every adapter's
// trusted settings come through the unit environment (ADR 0031): a deliver
// job reads no config.
func buildDeliverers() (map[contract.Key]worker.Deliverer, error) {
	gitS, err := envSeconds(gitSEnv)
	if err != nil {
		return nil, err
	}
	gitFetchS, err := envSeconds(gitFetchSEnv)
	if err != nil {
		return nil, err
	}
	settings := vault.Settings{
		CredentialHelper: os.Getenv(gitCredentialHelperEnv),
		GitTimeout:       time.Duration(gitS) * time.Second,
		FetchTimeout:     time.Duration(gitFetchS) * time.Second,
	}
	return map[contract.Key]worker.Deliverer{"vault": vault.New(settings)}, nil
}

// envSeconds reads a seconds count from the named environment variable, zero
// (no timeout, only ctx) when it is unset.
func envSeconds(name string) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("faro: %s: %w", name, err)
	}
	return n, nil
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
