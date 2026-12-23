package agycli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/worker"
)

// defaultEffort is the effort of a route that names none; the CLI's max effort is never run.
const defaultEffort = contract.EffortHigh

// turn is one CLI process the runner has planned for an invocation.
type turn struct {
	args            []string
	env             []string
	home, workspace string
	// conversation is the one a resume runs, empty for a fresh turn.
	conversation string
	// model is the route's, which chooses the limit pool a limit failure names.
	model      string
	usage      quota.Prober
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

// Inherit is what every CLI child of this adapter takes from the host, a turn and a usage probe alike.
func (t *turn) Inherit() []string { return inherited() }

// inherited is the shared runtime environment less HOME, which is set to the account's home.
func inherited() []string {
	return slices.DeleteFunc(slices.Clone(worker.RuntimeEnv), func(v string) bool { return v == homeEnv })
}

// Mounts names the account's home, which a container mounts read-write at its own path: the CLI
// refreshes its sign-in there in place, so the one home is shared and never copied (ADR 0033).
func (t *turn) Mounts() []string { return []string{t.home} }

// Turn plans in's CLI process, or says why it will not start one. Refused before any process
// starts.
//
// The CLI skips its permission prompts: inside faro's container the container is the sandbox
// (ADR 0026), and a read-only stage is held by the container's read-only workspace mount, not by
// the CLI. A host turn has no container, so it runs as the worker's own user, as the other
// runners' host turns do. The CLI's -p takes a value and reads no plain prompt from stdin, so
// the prompt goes in as one stream-json user message there and the flag stays empty.
func (r *Runner) Turn(in worker.Invocation) (worker.Turn, error) {
	agent := in.Job.Spec.Agent
	if agent == nil {
		return nil, fmt.Errorf("adapters/agycli: %w: a %s job has no agent", worker.ErrRefused, in.Job.Kind)
	}
	if len(agent.McpServers) > 0 {
		return nil, fmt.Errorf("adapters/agycli: %w: this CLI gives a turn no MCP servers", worker.ErrRefused)
	}
	if agent.OutputMode != contract.OutputModeNative {
		return nil, fmt.Errorf("adapters/agycli: %w: unsupported output mode %q", worker.ErrRefused, agent.OutputMode)
	}
	effort := agent.Route.Effort
	if effort == "" {
		effort = defaultEffort
	}
	if agent.Route.Model == "" || effort == contract.EffortMax {
		return nil, fmt.Errorf("adapters/agycli: %w: the route names no model, or effort max", worker.ErrRefused)
	}
	message, err := streamMessage(in.Stdin)
	if err != nil {
		return nil, fmt.Errorf("adapters/agycli: %w: %w", worker.ErrRefused, err)
	}
	t := &turn{
		output: agent.Result.ID, stageRunID: in.Job.StageRunID, model: string(agent.Route.Model), usage: r.usage,
		home:      string(agent.TokenFile),
		workspace: filepath.Clean(string(in.Job.Paths.TurnDir())),
		stdin:     message, stdout: in.Stdout, stderr: in.Stderr,
	}
	if !filepath.IsAbs(t.home) || filepath.Clean(t.home) != t.home || !filepath.IsAbs(t.workspace) {
		return nil, fmt.Errorf("adapters/agycli: %w: account home %q and workspace %q must be absolute", worker.ErrRefused, t.home, t.workspace)
	}
	t.args = []string{
		"--print=", "--input-format", "stream-json", "--output-format", "stream-json", "--json-schema", agent.Result.Wire,
		"--model", t.model, "--effort", string(effort), "--dangerously-skip-permissions",
	}
	switch agent.Session.Mode {
	case contract.AgentSpecSessionModeNew:
	case contract.AgentSpecSessionModeResume:
		t.conversation = agent.Session.SessionID
		if !validConversation(t.conversation) {
			return nil, fmt.Errorf("adapters/agycli: %w: unusable conversation %q", worker.ErrRefused, t.conversation)
		}
		t.args = append(t.args, "--conversation", t.conversation)
	default:
		return nil, fmt.Errorf("adapters/agycli: %w: unknown session mode %q", worker.ErrRefused, agent.Session.Mode)
	}
	// The pinned binary never replaces itself: the image's digest is the version.
	t.env = []string{homeEnv + "=" + t.home, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "PWD=" + t.workspace}
	t.limits = worker.InvocationLimits(in)
	return t, nil
}

// streamMessage wraps the prompt as the one NDJSON user message the CLI reads on stdin. The
// encoder escapes the prompt, so any bytes in it stay data.
func streamMessage(prompt []byte) ([]byte, error) {
	type content struct {
		Content string `json:"content"`
	}
	line, err := json.Marshal(struct {
		Event   string  `json:"event"`
		Message content `json:"message"`
	}{Event: "user", Message: content{Content: string(prompt)}})
	if err != nil {
		return nil, fmt.Errorf("encode the prompt: %w", err)
	}
	return append(line, '\n'), nil
}

// validConversation reports a conversation id that can be an argument as it is: letters, digits
// and dashes.
func validConversation(id string) bool {
	if id == "" || len(id) > maxConversationBytes {
		return false
	}
	return !strings.ContainsFunc(id, func(r rune) bool {
		letter, digit := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z', r >= '0' && r <= '9'
		return !letter && !digit && r != '-'
	})
}

// Run supervises cmd under the job's watchdogs through the shared CLI runner and reads its
// stream-json events into a typed result. cmd's path, args, env and dir are the host's to set,
// before Run is called.
func (t *turn) Run(ctx context.Context, cmd *exec.Cmd) (worker.InvocationResult, error) {
	read := &reading{want: t.conversation}
	// The result keeps stderr when the run names no destination, as RunCLI does.
	var kept bytes.Buffer
	keep := t.stderr
	if keep == nil {
		keep = &kept
	}
	tail := worker.NewLineTail(keep, isErrorLine)
	out, err := worker.RunCLI(ctx, cmd, worker.CLIRun{Stdin: t.stdin, Stdout: t.stdout, Stderr: tail, Limits: t.limits},
		func(keep io.Writer) worker.CLIStream { return worker.NewLineStream(keep, read.line) })
	if err != nil {
		return out, fmt.Errorf("adapters/agycli: %w", err)
	}
	if t.stderr == nil {
		out.Stderr = kept.Bytes()
	}
	read.explained = readErrorLine(tail.Last())
	// An AGY_ERROR line is quoted in its own words, not as its JSON.
	if last := readErrorLine([]byte(out.StderrLine)); last != nil {
		out.StderrLine = last.said()
	}
	out.TerminalEvent = len(read.results) > 0
	out.Usage = read.accounting()
	pool := poolOf(t.model)
	var unsettled bool
	out.Result, out.Failure, unsettled = read.outcome(t.output, t.stageRunID, pool, out.Watchdog, out.ExitCode, ctx.Err() != nil, time.Now())
	if unsettled {
		t.askUsage(ctx, &out, pool)
	}
	if out.Failure != nil && out.Failure.Class == contract.FailureClassLimit && pool != "" {
		rejected := contract.LimitWindowStatusRejected
		// The pool is the meter; agy names no window inside it, and the failure's reset is the pool's.
		out.LimitWindows = []contract.LimitWindow{{Pool: &pool, Window: quota.GenericBlockWindow, Status: &rejected, ResetsAt: out.Failure.ResetsAt}}
	}
	// The handle resumes a conversation only once the CLI has shown that it runs it.
	if read.confirmed && !read.foreign {
		conversation := read.conversation
		out.SessionID = &conversation
	}
	return out, nil
}

// askUsage settles out's failure by the account's usage, asked once. A stop during the lookup
// leaves an unexplained failure to whatever stopped the payload.
func (t *turn) askUsage(ctx context.Context, out *worker.InvocationResult, pool string) {
	if t.usage == nil {
		addDetail(out.Failure, "no usage lookup is configured")
		return
	}
	windows, err := t.usage.Usage(ctx, contract.Account{CLI: contract.CLIAgy, TokenFile: contract.AbsPath(t.home)})
	if ctx.Err() != nil && out.Failure.Class == contract.FailureClassProtocolError {
		out.Failure = nil
		return
	}
	settleByUsage(out.Failure, out.ExitCode, pool, windows, err)
}
