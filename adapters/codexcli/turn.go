package codexcli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// schemaFile is the stage's wire schema as the CLI reads it, in the run's own CLI directory,
// which a container mounts at the same path (ADR 0026).
const schemaFile = "output-schema.json"

// turn is one CLI process the runner has planned for an invocation.
type turn struct {
	args            []string
	env             []string
	home, workspace string
	// thread is the one a resume runs, empty for a fresh turn.
	thread           string
	sessionFallback  bool
	output           contract.OutputContract
	limits           worker.Limits
	stageRunID       contract.UUID
	transcriptBefore int64
	stdin            []byte
	stdout, stderr   io.Writer
}

var _ worker.Turn = (*turn)(nil)

func (t *turn) Command() []string { return append([]string{binary}, t.args...) }
func (t *turn) Env() []string     { return t.env }
func (t *turn) Inherit() []string { return worker.RuntimeEnv }
func (t *turn) Workspace() string { return t.workspace }

// Mounts names the account's home, which a container mounts read-write at its own path: the CLI
// refreshes its login there in place, so the one home is shared and never copied (ADR 0029,
// amended).
func (t *turn) Mounts() []string { return []string{t.home} }

// Turn plans in's CLI process, or says why it will not start one. Refused before any process
// starts.
//
// The CLI runs without its own sandbox or approvals: inside faro's container the container is the
// sandbox (ADR 0026), and a read-only stage is held by the container's read-only workspace mount,
// not by the CLI. A host turn has no container, so it runs as the worker's own user, exactly as
// the Claude CLI's host turns do.
func (r *Runner) Turn(in worker.Invocation) (worker.Turn, error) {
	agent := in.Job.Spec.Agent
	if agent == nil {
		return nil, fmt.Errorf("adapters/codexcli: %w: a %s job has no agent", worker.ErrRefused, in.Job.Kind)
	}
	if len(agent.McpServers) > 0 {
		return nil, fmt.Errorf("adapters/codexcli: %w: this CLI gives a turn no MCP servers", worker.ErrRefused)
	}
	if agent.OutputMode != contract.OutputModeNative {
		return nil, fmt.Errorf("adapters/codexcli: %w: unsupported output mode %q", worker.ErrRefused, agent.OutputMode)
	}
	if agent.Route.Model == "" || agent.Route.Effort == "" {
		return nil, fmt.Errorf("adapters/codexcli: %w: the route names no model or effort", worker.ErrRefused)
	}
	t := &turn{
		output: agent.Result.ID, stageRunID: in.Job.StageRunID,
		home:      homeOf(string(agent.TokenFile)),
		workspace: filepath.Clean(string(in.Job.Paths.TurnDir())),
		stdin:     in.Stdin, stdout: in.Stdout, stderr: in.Stderr,
	}
	runCLI := filepath.Join(string(in.Job.Paths.RunDir), "cli")
	if !filepath.IsAbs(t.home) || !filepath.IsAbs(t.workspace) || !filepath.IsAbs(runCLI) ||
		filepath.Base(string(agent.TokenFile)) != loginFile {
		return nil, fmt.Errorf("adapters/codexcli: %w: account home %q and workspace %q must be absolute", worker.ErrRefused, t.home, t.workspace)
	}
	switch agent.Session.Mode {
	case contract.AgentSpecSessionModeNew:
	case contract.AgentSpecSessionModeResume:
		t.thread = agent.Session.SessionID
		if !validThread(t.thread) {
			return nil, fmt.Errorf("adapters/codexcli: %w: unusable thread %q", worker.ErrRefused, t.thread)
		}
		// X-43: a retry's run is its own, so every invocation of an attempt beyond the first checks
		// for the rollout the CLI's own resume lookup needs, repairs included.
		if rollout := findRollout(t.home, t.thread); rollout != "" {
			t.transcriptBefore = worker.FileSize(rollout)
		} else if in.Job.Attempt > 1 {
			t.thread, t.sessionFallback = "", true
		}
	default:
		return nil, fmt.Errorf("adapters/codexcli: %w: unknown session mode %q", worker.ErrRefused, agent.Session.Mode)
	}
	schema, err := writeSchema(runCLI, agent.Result.Wire)
	if err != nil {
		return nil, fmt.Errorf("adapters/codexcli: output schema: %w", err)
	}
	t.args = []string{
		"exec", "--json", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox",
		"--model", string(agent.Route.Model),
		"--output-schema", schema,
	}
	if agent.Route.Effort != contract.EffortNone {
		t.args = append(t.args, "-c", "model_reasoning_effort="+string(agent.Route.Effort))
	}
	if t.thread != "" {
		t.args = append(t.args, "resume", t.thread)
	}
	// The prompt is read from stdin.
	t.args = append(t.args, "-")
	t.env = []string{homeEnv + "=" + t.home, "PWD=" + t.workspace}
	t.limits = worker.InvocationLimits(in)
	return t, nil
}

// writeSchema keeps the stage's wire schema where the CLI reads it, in dir, never through a link,
// and returns its path. The same schema is written again by every turn of the run.
func writeSchema(dir, wire string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	file, err := root.OpenFile(schemaFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(file, wire); err != nil {
		_ = file.Close()
		return "", err
	}
	return filepath.Join(dir, schemaFile), file.Close()
}

// headLimit bounds the standard error held to be read: the refusal comes first.
const headLimit = 64 << 10

// head keeps the first headLimit bytes written to it and drops the rest.
type head struct{ b []byte }

func (h *head) Write(p []byte) (int, error) {
	h.b = append(h.b, p[:min(len(p), headLimit-len(h.b))]...)
	return len(p), nil
}

// Run supervises cmd under the job's watchdogs through the shared CLI runner and reads its JSONL
// events into a typed result. cmd's path, args, env and dir are the host's to set, before Run is
// called.
func (t *turn) Run(ctx context.Context, cmd *exec.Cmd) (worker.InvocationResult, error) {
	read := &reading{want: t.thread}
	// A refused turn/start says why on standard error alone. A caller's writer is teed; without one
	// RunCLI keeps the stream in its result, which then serves both the caller and the reading.
	var seen head
	var stderr io.Writer
	if t.stderr != nil {
		stderr = io.MultiWriter(t.stderr, &seen)
	}
	out, err := worker.RunCLI(ctx, cmd, worker.CLIRun{Stdin: t.stdin, Stdout: t.stdout, Stderr: stderr, Limits: t.limits},
		func(keep io.Writer) worker.CLIStream { return worker.NewLineStream(keep, read.line) })
	if err != nil {
		return out, fmt.Errorf("adapters/codexcli: %w", err)
	}
	out.TerminalEvent = len(read.terminals) > 0
	read.stderr = string(seen.b)
	if stderr == nil {
		read.stderr = string(out.Stderr[:min(len(out.Stderr), headLimit)])
	}
	out.Usage = read.accounting()
	if t.sessionFallback {
		fallback := contract.InvocationSessionFallbackSessionMissing
		out.SessionFallback = &fallback
	}
	out.Result, out.Failure = read.outcome(t.output, t.stageRunID, out.Watchdog, out.ExitCode, ctx.Err() != nil, time.Now())
	// The handle resumes a thread only once the CLI has shown that it runs it.
	if read.confirmed && !read.foreign {
		thread := read.thread
		out.SessionID = &thread
		if rollout := findRollout(t.home, thread); rollout != "" {
			out.Transcript = worker.TranscriptRef(t.home, rollout, t.transcriptBefore)
			out.LimitWindows = rolloutLimits(t.home, rollout, t.transcriptBefore)
		}
	}
	return out, nil
}
