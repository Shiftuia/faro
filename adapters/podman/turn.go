package podman

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/internal/claudecli"
	"github.com/Shiftuia/faro/worker"
)

const turnBinary = "claude"

// runTurn runs one CLI turn of job inside name, through podman exec, reading
// the Claude CLI's stream-json protocol through internal/claudecli, the same
// shared reader, watchdogs and cost accounting adapters/claude applies on the
// host (ADR 0025).
func (r *Runtime) runTurn(ctx context.Context, name string, in worker.Invocation) (worker.InvocationResult, error) {
	plan, err := claudecli.Plan(in)
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("%w: %w", worker.ErrRefused, err)
	}
	var stdoutBuf, stderrBuf bytes.Buffer
	keepOut, keepErr := in.Stdout, in.Stderr
	if keepOut == nil {
		keepOut = &stdoutBuf
	}
	if keepErr == nil {
		keepErr = &stderrBuf
	}
	events := claudecli.NewStream(plan.Session, keepOut)
	args := []string{"exec", "--interactive", "--workdir", plan.Workspace}
	for _, kv := range containerEnv(plan.Env) {
		args = append(args, "--env", kv)
	}
	args = append(args, name, turnBinary)
	args = append(args, plan.Args...)
	cmd := exec.Command(r.settings.executable(), args...)
	cmd.Stdin = bytes.NewReader(in.Stdin)
	cmd.Stdout, cmd.Stderr = events, keepErr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = plan.Limits.ExitGrace
	fired, err := claudecli.Supervise(ctx, cmd, events, plan.Limits)
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("adapters/podman: %w", err)
	}
	events.Finish()

	read := events.Reading()
	out := worker.InvocationResult{
		Stdout: stdoutBuf.Bytes(), Stderr: stderrBuf.Bytes(),
		ExitCode:      claudecli.ExitCode(cmd.ProcessState),
		TerminalEvent: read.HasTerminalEvent(),
		ModelReported: read.ModelKey(),
		Warnings:      read.Warnings(),
		Watchdog:      fired,
	}
	out.Result, out.Failure = read.Outcome(plan.Output, in.Job.StageRunID, fired, out.ExitCode, ctx.Err() != nil)
	if read.Confirmed() {
		session := plan.Session
		out.SessionID = &session
	}
	var total string
	out.Usage, total = read.Accounting()
	out.ReportedTotalCostUSD, out.Usage.CostUSD = claudecli.Charge(plan.CostBefore, total)
	return out, nil
}

// containerEnv is the turn's environment inside the container: the shared
// protocol's own list, with TMPDIR replaced by the container's bounded
// tmpfs, never the host temp directory the payload's own TMPDIR names.
func containerEnv(planEnv []string) []string {
	out := make([]string, 0, len(planEnv)+1)
	for _, kv := range planEnv {
		if name, _, ok := strings.Cut(kv, "="); ok && name == "TMPDIR" {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TMPDIR=/tmp")
}
