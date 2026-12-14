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

	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/adapters/localbranch"
	"github.com/Shiftuia/faro/adapters/vault"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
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
	deps, err := payloadDependencies(agentRuntime)
	if err != nil {
		slog.Error("worker_exec_failed", "error", err.Error())
		return 1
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

// payloadDependencies is the payload's worker, built from the unit environment alone (ADR 0031): no config, so
// the trusted git settings an integrate or deliver run needs come here and its remote comes in the job.
func payloadDependencies(agentRuntime worker.AgentRuntime) (worker.Dependencies, error) {
	deliverers, err := buildDeliverers()
	if err != nil {
		return worker.Dependencies{}, err
	}
	// FARO_GIT_S bounds the harvest's own git calls too.
	gitS, err := envSeconds(gitSEnv)
	if err != nil {
		return worker.Dependencies{}, err
	}
	gitFetchS, err := envSeconds(gitFetchSEnv)
	if err != nil {
		return worker.Dependencies{}, err
	}
	// The same placement-verified runtime serves both ports: *podman.Runtime
	// implements worker.Sandbox too, and a nil AgentRuntime (no container
	// isolation on this platform) carries no Sandbox either.
	sandbox, _ := agentRuntime.(worker.Sandbox)
	nodes, err := nodesFromEnv()
	if err != nil {
		return worker.Dependencies{}, err
	}
	sandbox = newPlacedSandbox(sandbox, nodes)
	deps := worker.Dependencies{
		Process: worker.HostProcess{}, AgentRuntime: agentRuntime, Sandbox: sandbox, Now: time.Now, Deliverers: deliverers,
		Runners: buildRunners(), SecretScanner: buildSecretScanner(), GitTimeout: time.Duration(gitS) * time.Second,
		GitFetchTimeout: time.Duration(gitFetchS) * time.Second, GitCredentialHelper: os.Getenv(gitCredentialHelperEnv),
		SensitivePaths: sensitivePaths,
	}
	// An integrate run checks out the tree it merges itself, after its fetch of the live_path's main.
	deps.Checkout = prepare.IndependentCheckout(deps.GitTimeout)
	return deps, nil
}

// sensitivePaths are Faro's own sensitive entries, then the Claude CLI's (ADR 0030): named in a
// harvest commit's Faro-Sensitive trailers, never refused.
var sensitivePaths = []contract.RelPath{
	".github/", ".gitattributes", ".gitmodules", ".envrc", ".vscode/", ".devcontainer/", ".claude/", ".mcp.json",
}

// buildDeliverers is the payload's own registry of Deliverer adapters, by the
// key a declaration's deliver stage's target may name (ADR 0030). Every adapter's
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
	return map[contract.Key]worker.Deliverer{
		"vault":        vault.New(settings),
		"local-branch": localbranch.New(localbranch.Settings{GitTimeout: time.Duration(gitS) * time.Second}),
	}, nil
}

// buildSecretScanner is the payload's own harvest.SecretScanner, over FARO_GITLEAKS (ADR 0031):
// unset leaves nil, which makes every rw-main run's harvest fail loudly rather than skip the scan.
func buildSecretScanner() harvest.SecretScanner {
	binary := os.Getenv(gitleaksEnv)
	if binary == "" {
		return nil
	}
	return gitleaks.New(binary)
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
