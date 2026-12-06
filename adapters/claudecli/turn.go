package claudecli

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// turn is one CLI process the runner has planned for an invocation.
type turn struct {
	args            []string
	env             []string
	home, workspace string
	session         string
	sessionFallback bool
	output          contract.OutputContract
	limits          worker.Limits
	// costBefore is what the session had cost already, nil when that is
	// unknown.
	costBefore       *big.Rat
	stageRunID       contract.UUID
	transcriptPath   string
	transcriptBefore int64
	stdin            []byte
	stdout, stderr   io.Writer
}

var _ worker.Turn = (*turn)(nil)

func (t *turn) Command() []string { return append([]string{binary}, t.args...) }
func (t *turn) Env() []string     { return t.env }
func (t *turn) Inherit() []string { return runtimeEnv }
func (t *turn) Workspace() string { return t.workspace }

// Turn plans in's CLI process, or says why it will not start one. Refused
// before any process starts.
func (r *Runner) Turn(in worker.Invocation) (worker.Turn, error) {
	agent := in.Job.Spec.Agent
	if agent == nil {
		return nil, fmt.Errorf("adapters/claudecli: %w: a %s job has no agent", worker.ErrRefused, in.Job.Kind)
	}
	if agent.OutputMode != contract.OutputModeNative {
		return nil, fmt.Errorf("adapters/claudecli: %w: unsupported output mode %q", worker.ErrRefused, agent.OutputMode)
	}
	t := &turn{
		output: agent.Result.ID, stageRunID: in.Job.StageRunID,
		home:      filepath.Join(string(in.Job.Paths.RunDir), "cli"),
		workspace: filepath.Clean(string(in.Job.Paths.Workspace)),
		stdin:     in.Stdin, stdout: in.Stdout, stderr: in.Stderr,
	}
	if !filepath.IsAbs(t.home) || !filepath.IsAbs(t.workspace) {
		return nil, fmt.Errorf("adapters/claudecli: %w: CLI home %q and workspace %q must be absolute", worker.ErrRefused, t.home, t.workspace)
	}
	t.session = agent.Session.SessionID
	var selector string
	var fresh bool
	var err error
	switch agent.Session.Mode {
	case contract.AgentSpecSessionModeNew:
		selector, fresh = "--session-id", true
		if t.session == "" {
			if t.session, err = newHandle(); err != nil {
				return nil, fmt.Errorf("adapters/claudecli: %w", err)
			}
		}
	case contract.AgentSpecSessionModeResume:
		selector = "--resume"
		// X-43: a retry's run directory is its own, never one an earlier
		// attempt kept (each attempt has its own), so every invocation of an
		// attempt beyond the first checks for the transcript the CLI's own
		// --resume lookup needs, repairs included: a repair resumes the
		// session the run's own turns so far actually used, fresh-started or
		// not, which this check is what confirms.
		if in.Job.Attempt > 1 && !hasTranscript(t.home, t.workspace, t.session) {
			if t.session, err = newHandle(); err != nil {
				return nil, fmt.Errorf("adapters/claudecli: %w", err)
			}
			selector, fresh, t.sessionFallback = "--session-id", true, true
		}
	default:
		return nil, fmt.Errorf("adapters/claudecli: %w: unknown session mode %q", worker.ErrRefused, agent.Session.Mode)
	}
	if !safeHandle(t.session) {
		return nil, fmt.Errorf("adapters/claudecli: %w: unusable session handle %q", worker.ErrRefused, t.session)
	}
	if agent.Route.Model == "" || agent.Route.Effort == "" {
		return nil, fmt.Errorf("adapters/claudecli: %w: the route names no model or effort", worker.ErrRefused)
	}
	t.costBefore = StartingCost(agent.Session, fresh)
	t.args = []string{
		"-p", "--output-format", "stream-json", "--verbose", "--json-schema", agent.Result.Wire,
		"--model", string(agent.Route.Model), "--effort", string(agent.Route.Effort),
	}
	// A writable (rw-main) turn pre-approves edits and shell inside the container, the run's own
	// isolation boundary (ADR 0026): the CLI never bypasses permissions on its own. A stage
	// declaring permission web pre-approves the CLI's own web tools the same way, beside rw's when
	// both apply. No turn denies a tool.
	var allowed []string
	if in.Job.WorkspaceKind == contract.WorkspaceKindRwMain {
		allowed = append(allowed, writableTools)
		t.args = append(t.args, "--strict-mcp-config")
	}
	if slices.Contains(agent.Permissions, contract.PermissionWeb) {
		allowed = append(allowed, webTools)
	}
	if len(allowed) > 0 {
		t.args = append(t.args, "--allowedTools", strings.Join(allowed, ","))
	}
	t.args = append(t.args, selector, t.session)
	t.env = []string{homeEnv + "=" + t.home, "PWD=" + t.workspace}
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	timeouts := in.Job.Timeouts
	t.limits = worker.Limits{
		Wall:      in.Wall,
		Stall:     seconds(timeouts.StallS),
		ExitGrace: seconds(timeouts.ExitGraceS),
		StopGrace: seconds(timeouts.StopGraceS),
	}
	if t.limits.Wall <= 0 {
		t.limits.Wall = seconds(timeouts.WallS)
	}
	t.transcriptPath = TranscriptPath(t.home, t.workspace, t.session)
	t.transcriptBefore = worker.FileSize(t.transcriptPath)
	return t, nil
}

// Run sets cmd's stdin, stdout, stderr, process group and WaitDelay,
// supervises it under the job's watchdogs, and reads its stream-json
// protocol into a typed result. cmd's path, args, env and dir are the host's
// to set, before Run is called.
func (t *turn) Run(ctx context.Context, cmd *exec.Cmd) (worker.InvocationResult, error) {
	var stdoutBuf, stderrBuf bytes.Buffer
	keepOut, keepErr := t.stdout, t.stderr
	if keepOut == nil {
		keepOut = &stdoutBuf
	}
	if keepErr == nil {
		keepErr = &stderrBuf
	}
	events := NewStream(t.session, keepOut)
	cmd.Stdin = bytes.NewReader(t.stdin)
	cmd.Stdout, cmd.Stderr = events, keepErr
	// The CLI leads its own process group, so that what it starts ends with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// How long the streams may stay open after the process has gone.
	cmd.WaitDelay = t.limits.ExitGrace
	fired, err := worker.Supervise(ctx, cmd, events, t.limits)
	if err != nil {
		// The result still names the watchdog if one fired, so a container
		// host can end its container even though there is no result to settle.
		return worker.InvocationResult{Watchdog: fired}, fmt.Errorf("adapters/claudecli: %w", err)
	}
	events.Finish()

	read := events.Reading()
	out := worker.InvocationResult{
		Stdout:        stdoutBuf.Bytes(),
		Stderr:        stderrBuf.Bytes(),
		ExitCode:      worker.ExitCode(cmd.ProcessState),
		TerminalEvent: read.HasTerminalEvent(),
		ModelReported: read.ModelKey(),
		Warnings:      read.Warnings(),
		LimitWindows:  read.LimitWindows(),
		Watchdog:      fired,
	}
	if t.sessionFallback {
		fallback := contract.InvocationSessionFallbackSessionMissing
		out.SessionFallback = &fallback
	}
	out.Result, out.Failure = read.Outcome(t.output, t.stageRunID, fired, out.ExitCode, ctx.Err() != nil)
	// The handle resumes a session only once the CLI has shown that it runs it.
	if read.Confirmed() {
		session := t.session
		out.SessionID = &session
		out.Transcript = worker.TranscriptRef(t.home, t.transcriptPath, t.transcriptBefore)
	}
	var total string
	out.Usage, total = read.Accounting()
	out.ReportedTotalCostUSD, out.Usage.CostUSD = Charge(t.costBefore, total)
	return out, nil
}

// safeHandle reports a session handle that can be an argument and a file
// name as it is. Beyond that it is the CLI's business.
func safeHandle(handle string) bool {
	if handle == "" || len(handle) > maxHandleBytes || !utf8.ValidString(handle) ||
		strings.HasPrefix(handle, "-") || handle == "." || handle == ".." {
		return false
	}
	return !strings.ContainsFunc(handle, func(r rune) bool {
		return r <= ' ' || r == 0x7f || r == '/' || r == '\\'
	})
}

// newHandle issues a session handle in the form the CLI accepts, a random
// UUID that identifies nothing of faro's.
func newHandle() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("session handle: %w", err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
