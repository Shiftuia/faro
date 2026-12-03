// Package claude runs Claude CLI processes directly on the host, behind the
// worker's Process port: it frames internal/claudecli's shared
// command line and stream protocol as one host process, under the same
// watchdogs and cost accounting adapters/podman applies inside a container.
package claude

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"syscall"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/claudecli"
	"github.com/Shiftuia/faro/worker"
)

// Name is the runner identity of this adapter.
const Name = claudecli.Name

// binary is looked up on the PATH of the payload; which version is there is
// the host's to decide.
const binary = "claude"

// Runner runs Claude CLI processes.
type Runner struct{}

var (
	_ worker.Process          = (*Runner)(nil)
	_ worker.TranscriptKeeper = (*Runner)(nil)
)

// New returns the runner.
func New() *Runner { return &Runner{} }

// Secrets re-exports internal/claudecli's own validation of an account's
// token file (ADR 0029, ADR 0030): the runner alone owns that contract.
func Secrets(path string) ([]worker.Secret, error) { return claudecli.Secrets(path) }

// Run runs one CLI process to its end under the job's watchdogs. A runner
// identity, credential mode or job this runner does not serve is refused with
// worker.ErrRefused before any process starts.
func (r *Runner) Run(ctx context.Context, in worker.Invocation) (worker.InvocationResult, error) {
	plan, err := claudecli.Plan(in)
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("claude: %w: %w", worker.ErrRefused, err)
	}
	transcript := claudecli.TranscriptPath(plan.Home, plan.Workspace, plan.Session)
	before := claudecli.FileSize(transcript)

	// A stream without a destination of the invocation is returned whole.
	var stdout, stderr bytes.Buffer
	keepOut, keepErr := in.Stdout, in.Stderr
	if keepOut == nil {
		keepOut = &stdout
	}
	if keepErr == nil {
		keepErr = &stderr
	}
	events := claudecli.NewStream(plan.Session, keepOut)
	cmd := exec.Command(binary, plan.Args...)
	cmd.Dir, cmd.Env = plan.Workspace, plan.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(in.Stdin), events, keepErr
	// The CLI leads its own process group, so that what it starts ends with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// How long the streams may stay open after the process has gone.
	cmd.WaitDelay = plan.Limits.ExitGrace
	fired, err := claudecli.Supervise(ctx, cmd, events, plan.Limits)
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("claude: %w", err)
	}
	events.Finish()

	read := events.Reading()
	out := worker.InvocationResult{
		Stdout:        stdout.Bytes(),
		Stderr:        stderr.Bytes(),
		ExitCode:      claudecli.ExitCode(cmd.ProcessState),
		TerminalEvent: read.HasTerminalEvent(),
		ModelReported: read.ModelKey(),
		Warnings:      read.Warnings(),
		LimitWindows:  read.LimitWindows(),
		Watchdog:      fired,
	}
	if plan.SessionFallback {
		fallback := contract.InvocationSessionFallbackSessionMissing
		out.SessionFallback = &fallback
	}
	out.Result, out.Failure = read.Outcome(plan.Output, in.Job.StageRunID, fired, out.ExitCode, ctx.Err() != nil)
	// The handle resumes a session only once the CLI has shown that it runs it.
	if read.Confirmed() {
		session := plan.Session
		out.SessionID = &session
		out.Transcript = claudecli.TranscriptRef(plan.Home, transcript, before)
	}
	var total string
	out.Usage, total = read.Accounting()
	out.ReportedTotalCostUSD, out.Usage.CostUSD = claudecli.Charge(plan.CostBefore, total)
	return out, nil
}

// Identity names the calling process: its pid, its start time in clock ticks
// since boot, and the boot.
func (r *Runner) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return hostIdentity()
}
