package opencodecli

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// configContent is the CLI's config for an unattended turn: no tool asks for permission, nothing is shared
// and the binary never replaces itself. Inside faro's container the container is the sandbox (ADR 0026), and
// a read-only stage is held by the container's read-only workspace mount, not by the CLI; a host turn has no
// container, so it runs as the worker's own user, as the other runners' host turns do.
const configContent = `{"permission":{"edit":"allow","bash":"allow","webfetch":"allow","external_directory":"allow","doom_loop":"allow"},` +
	`"share":"disabled","autoupdate":false}`

// resultSection ends the prompt: the CLI has no schema flag, so the stage's wire schema is part of what the
// model reads, and the final message is the candidate.
const resultSection = "\n\n## Result\n\nEnd with one JSON object as your final message and nothing after it. " +
	"The object must satisfy this JSON schema:\n\n"

// turn is one CLI process the runner has planned for an invocation.
type turn struct {
	args            []string
	env             []string
	home, workspace string
	// session is the one a resume runs, empty for a fresh turn.
	session    string
	output     contract.OutputContract
	limits     worker.Limits
	stageRunID contract.UUID
	stdin      []byte
	stdout     io.Writer
	stderr     io.Writer
}

var _ worker.Turn = (*turn)(nil)

func (t *turn) Command() []string { return append([]string{binary}, t.args...) }
func (t *turn) Env() []string     { return t.env }
func (t *turn) Workspace() string { return t.workspace }

// Inherit is the shared runtime environment less HOME, which the turn sets to the account's home.
func (t *turn) Inherit() []string {
	var inherit []string
	for _, v := range worker.RuntimeEnv {
		if v != homeEnv {
			inherit = append(inherit, v)
		}
	}
	return inherit
}

// Mounts names the account's home, which a container mounts read-write at its own path: the CLI keeps its
// sign-in and sessions there, so the one home is shared and never copied (ADR 0034).
func (t *turn) Mounts() []string { return []string{t.home} }

// Turn plans in's CLI process, or says why it will not start one. Refused before any process starts.
func (r *Runner) Turn(in worker.Invocation) (worker.Turn, error) {
	agent := in.Job.Spec.Agent
	if agent == nil {
		return nil, fmt.Errorf("adapters/opencodecli: %w: a %s job has no agent", worker.ErrRefused, in.Job.Kind)
	}
	if len(agent.McpServers) > 0 {
		return nil, fmt.Errorf("adapters/opencodecli: %w: this CLI gives a turn no MCP servers", worker.ErrRefused)
	}
	if agent.OutputMode != contract.OutputModeNative {
		return nil, fmt.Errorf("adapters/opencodecli: %w: unsupported output mode %q", worker.ErrRefused, agent.OutputMode)
	}
	if agent.Route.Model == "" || agent.Route.Effort == "" {
		return nil, fmt.Errorf("adapters/opencodecli: %w: the route names no model or effort", worker.ErrRefused)
	}
	t := &turn{
		output: agent.Result.ID, stageRunID: in.Job.StageRunID,
		home:      string(agent.TokenFile),
		workspace: filepath.Clean(string(in.Job.Paths.TurnDir())),
		stdin:     append(append([]byte{}, in.Stdin...), resultSection+agent.Result.Wire+"\n"...),
		stdout:    in.Stdout, stderr: in.Stderr,
	}
	if !filepath.IsAbs(t.home) || filepath.Clean(t.home) != t.home || !filepath.IsAbs(t.workspace) {
		return nil, fmt.Errorf("adapters/opencodecli: %w: account home %q and workspace %q must be absolute", worker.ErrRefused, t.home, t.workspace)
	}
	// The pinned v2 CLI has no --variant: the effort is the model's #variant. --standalone gives the turn its
	// own server, so no background server outlives it or keeps another turn's config and HOME.
	model := string(agent.Route.Model)
	if agent.Route.Effort != contract.EffortNone {
		model += "#" + string(agent.Route.Effort)
	}
	t.args = []string{"run", "--format", "json", "--standalone", "--model", model}
	switch agent.Session.Mode {
	case contract.AgentSpecSessionModeNew:
	case contract.AgentSpecSessionModeResume:
		t.session = agent.Session.SessionID
		if !validSession(t.session) {
			return nil, fmt.Errorf("adapters/opencodecli: %w: unusable session %q", worker.ErrRefused, t.session)
		}
		t.args = append(t.args, "--session", t.session)
	default:
		return nil, fmt.Errorf("adapters/opencodecli: %w: unknown session mode %q", worker.ErrRefused, agent.Session.Mode)
	}
	t.env = []string{
		homeEnv + "=" + t.home, "OPENCODE_CONFIG_CONTENT=" + configContent, "OPENCODE_DISABLE_AUTOUPDATE=true",
		"PWD=" + t.workspace,
	}
	t.limits = worker.InvocationLimits(in)
	return t, nil
}

// validSession reports a session id that can be an argument as it is: printable and bounded.
func validSession(id string) bool { return worker.Printable(id, maxSessionBytes) }

// Run supervises cmd under the job's watchdogs through the shared CLI runner and reads its JSON events into a
// typed result. cmd's path, args, env and dir are the host's to set, before Run is called.
func (t *turn) Run(ctx context.Context, cmd *exec.Cmd) (worker.InvocationResult, error) {
	read := &reading{want: t.session}
	out, err := worker.RunCLI(ctx, cmd, worker.CLIRun{Stdin: t.stdin, Stdout: t.stdout, Stderr: t.stderr, Limits: t.limits},
		func(keep io.Writer) worker.CLIStream { return worker.NewLineStream(keep, read.line) })
	if err != nil {
		return out, fmt.Errorf("adapters/opencodecli: %w", err)
	}
	out.TerminalEvent = len(read.terminals) > 0
	out.Usage = read.accounting()
	out.Result, out.Failure = read.outcome(t.output, t.stageRunID, out.Watchdog, out.ExitCode, ctx.Err() != nil, time.Now())
	// The handle resumes a session only once the CLI has shown that it runs it.
	if read.confirmed && !read.foreign {
		session := read.session
		out.SessionID = &session
	}
	return out, nil
}
