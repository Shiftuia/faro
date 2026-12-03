package podman

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/claudecli"
	"github.com/Shiftuia/faro/worker"
)

const turnBinary = "claude"

// loopbackProxy is the HTTPS_PROXY every container turn is given explicitly:
// the image's own bridge from this loopback address to the trusted model
// proxy's mounted Unix socket.
const loopbackProxy = "http://127.0.0.1:8080"

// runTurn runs one CLI turn of job inside name, through podman exec, reading
// the Claude CLI's stream-json protocol through internal/claudecli, the same
// shared reader, watchdogs and cost accounting adapters/claude applies on the
// host. A plan refusal precedes every container side effect
// (INV-3); the caller verifies this before the container is ever touched.
func (r *Runtime) runTurn(ctx context.Context, name string, in worker.Invocation, secrets []worker.Secret) (worker.InvocationResult, error) {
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
	transcript := claudecli.TranscriptPath(plan.Home, plan.Workspace, plan.Session)
	before := claudecli.FileSize(transcript)
	events := claudecli.NewStream(plan.Session, keepOut)
	args := []string{"exec", "--interactive", "--workdir", plan.Workspace}
	for _, kv := range containerEnv(plan.Env) {
		args = append(args, "--env", kv)
	}
	for _, s := range secrets {
		// Bare, never "=<value>": podman reads the name from its own process
		// environment (cmd.Env below) and passes it through, so no secret
		// value ever appears in this argv (ADR 0029).
		args = append(args, "--env", s.Name)
	}
	args = append(args, name, turnBinary)
	args = append(args, plan.Args...)
	cmd := exec.Command(r.settings.executable(), args...)
	cmd.Stdin = bytes.NewReader(in.Stdin)
	cmd.Stdout, cmd.Stderr = events, keepErr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = plan.Limits.ExitGrace
	cmd.Env = execEnv(secrets)
	fired, err := claudecli.Supervise(ctx, cmd, events, plan.Limits)
	if fired != "" || ctx.Err() != nil {
		// The local exec client is reaped either way; what it started inside the
		// container is not. Nothing may reuse or recreate this run's container
		// once an interruption could not confirm that work had stopped.
		// A removal failure here means that confirmation never came, and must
		// surface rather than be swallowed: it is the one evidence that the
		// in-container process might still be running.
		if teardownErr := r.endContainer(name, in.Job.StageRunID); teardownErr != nil {
			if ctx.Err() != nil {
				// Returned on its own: joining it onto err, which can be
				// nothing more than ctx's own error, would let worker.turns
				// mistake an unconfirmed teardown for a clean cancellation.
				return worker.InvocationResult{}, fmt.Errorf("adapters/podman: remove container after interruption: %w", teardownErr)
			}
			err = errors.Join(err, fmt.Errorf("remove container after interruption: %w", teardownErr))
		}
	}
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
		LimitWindows:  read.LimitWindows(),
		Watchdog:      fired,
	}
	if plan.SessionFallback {
		fallback := contract.InvocationSessionFallbackSessionMissing
		out.SessionFallback = &fallback
	}
	out.Result, out.Failure = read.Outcome(plan.Output, in.Job.StageRunID, fired, out.ExitCode, ctx.Err() != nil)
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

// containerEnv is the turn's environment inside the container: the shared
// protocol's own entries, but never one of its RuntimeEnv names, which the
// host runner fills from the payload's own environment (claudecli.Plan):
// that choice is the image's alone inside a container, never the daemon
// host's. TMPDIR is the container's bounded tmpfs, and HTTPS_PROXY the
// image's own loopback bridge to the trusted model proxy, both explicit and
// never left to inheritance.
func containerEnv(planEnv []string) []string {
	out := make([]string, 0, len(planEnv)+2)
	for _, kv := range planEnv {
		if name, _, ok := strings.Cut(kv, "="); ok && slices.Contains(claudecli.RuntimeEnv, name) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TMPDIR=/tmp", "HTTPS_PROXY="+loopbackProxy)
}

// execEnv is the podman exec subprocess's own environment: the caller's,
// with any ambient value of a secret's name replaced by the value this turn
// validated from the account's token file, so podman's bare --env
// passthrough forwards the right value into the container regardless of
// what a poisoned host variable carried (ADR 0029).
func execEnv(secrets []worker.Secret) []string {
	named := make(map[string]bool, len(secrets))
	for _, s := range secrets {
		named[s.Name] = true
	}
	ambient := os.Environ()
	out := make([]string, 0, len(ambient)+len(secrets))
	for _, kv := range ambient {
		if name, _, ok := strings.Cut(kv, "="); ok && named[name] {
			continue
		}
		out = append(out, kv)
	}
	for _, s := range secrets {
		out = append(out, s.Name+"="+s.Value)
	}
	return out
}

// endContainer force-removes name and marks run's container unusable for any
// further turn: an interruption that could not confirm the in-container
// process had stopped must not let a repair, or any later call, reuse or
// recreate it beside it. Its removal failure is returned rather than
// swallowed: a caller that cannot confirm the container is gone must not
// treat the interruption as cleanly closed.
func (r *Runtime) endContainer(name string, run contract.UUID) error {
	r.mu.Lock()
	delete(r.containers, run)
	r.ended[run] = true
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := r.podman(ctx, "rm", "-f", "--ignore", name)
	return err
}
