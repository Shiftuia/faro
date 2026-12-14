package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/worker/checkresult"
	"github.com/Shiftuia/faro/worker/prepare"
)

// checkLogFile is the check's capped combined stdout and stderr (run-isolation: "Check output and
// time").
const checkLogFile = "check.log"

// Sandbox isolates a check stage's one command inside its own fresh container (run-isolation:
// "One container per check run"): one call does its whole lifecycle, create through removal,
// whatever its command does. An error is the sandbox failing, never a verdict of the command: one wrapping
// prepare.ErrToolchainMissing ends the run toolchain_missing, any other spawn_error.
type Sandbox interface {
	RunCommand(ctx context.Context, spec CommandSpec) (CommandResult, error)
}

// CommandSpec is the one command a Sandbox runs for Job, its combined stdout and stderr written
// to Output as they arrive, never withheld to apply any cap: the caller does that.
type CommandSpec struct {
	Job    contract.Job
	Output io.Writer
}

// CommandResult is what RunCommand's one command left: an exit code, the signal that ended it, or
// a timeout past job.Spec.Check.TimeoutS, at most one of the first two ever set.
type CommandResult struct {
	ExitCode *int64
	Signal   *string
	TimedOut bool
}

// execCheck runs job's check inside its own container and writes what it found: result.json a
// faro/result.check.v1 value with routing_key = status, or exit.json a typed failure. Neither
// file holds an invocation: no CLI process runs for this job (run-isolation: "One container per
// check run").
func (w *Worker) execCheck(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	out := exitRecord{Invocations: []contract.Invocation{}}
	if job.Spec.Check == nil || job.Dev == nil || len(job.Repos) != 1 || job.Repos[0].Checkout == nil ||
		job.Spec.Check.TimeoutS == nil || job.Spec.Check.OutputBytes == nil {
		out.Failure = failure(contract.FailureClassProtocolError, "check", nil)
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	if w.deps.Sandbox == nil {
		out.Failure = failure(contract.FailureClassSpawnError, "sandbox", nil)
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	log, err := os.OpenFile(filepath.Join(runDir, checkLogFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	capped := checkresult.NewWriter(log, *job.Spec.Check.OutputBytes)
	got, err := w.deps.Sandbox.RunCommand(ctx, CommandSpec{Job: job, Output: capped})
	if err != nil {
		if ctx.Err() != nil {
			out.Interrupted = true
			return writeJSON(filepath.Join(runDir, exitFile), out)
		}
		class := contract.FailureClassSpawnError
		// A node the toolchain's read-only sources are missing on is no transient spawn failure.
		if errors.Is(err, prepare.ErrToolchainMissing) {
			class = contract.FailureClassToolchainMissing
		}
		slog.WarnContext(ctx, "worker_check_sandbox_failed", "stage_run_id", string(job.StageRunID), "class", string(class), "error", err.Error())
		out.Failure = failure(class, "sandbox", nil)
		return writeJSON(filepath.Join(runDir, exitFile), out)
	}
	result := checkresult.Result(job, got.ExitCode, got.Signal, got.TimedOut, capped.Len(), capped.Truncated(), capped.Tail())
	if rebasing(job.Repos[0]) && job.Dev.Base != nil {
		// The commit checked is the rebased one Prepare recorded, not the input commit the job names.
		result.Commit = *job.Dev.Base
	}
	body, err := checkresult.Body(result)
	if err != nil {
		return err
	}
	stored := contract.EventPayloadStageRunEndedResult{
		Schema: contract.OutputContractFaroResultCheckV1, RoutingKey: contract.StageOutcome(result.Status), Body: body,
	}
	if rebasing(job.Repos[0]) {
		if stored.Output, err = w.rebasedOutput(ctx, job); err != nil {
			if ctx.Err() != nil {
				out.Interrupted = true
				return writeJSON(filepath.Join(runDir, exitFile), out)
			}
			if errors.Is(err, gitx.ErrKilled) {
				out.Failure = failure(contract.FailureClassTransient, string(job.StageRunID), nil)
				return writeJSON(filepath.Join(runDir, exitFile), out)
			}
			out.Failure = failure(contract.FailureClassProtocolError, "rebase", nil)
			return writeJSON(filepath.Join(runDir, exitFile), out)
		}
	}
	if err := writeJSON(filepath.Join(runDir, resultFile), stored); err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, exitFile), out)
}
