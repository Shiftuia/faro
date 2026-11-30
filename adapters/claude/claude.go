// Package claude is the runner of the Claude CLI behind the worker's Process
// port: the command line, environment, session and output mode of one CLI
// process, the watchdogs over it, and what its typed event stream says. It holds
// a result against nothing but the CLI's own protocol; the worker holds it
// against the stage's contract.
package claude

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contracts"
	"github.com/Shiftuia/faro/worker"
)

const (
	// Name is the runner identity of this adapter.
	Name = "claude"
	// subscription is the one credential mode it serves: the account the CLI is
	// logged in to in the account home.
	subscription = "subscription"
	// binary is looked up on the PATH of the payload; which version is there is
	// the host's to decide.
	binary         = "claude"
	homeEnv        = "CLAUDE_CONFIG_DIR"
	maxHandleBytes = 128
)

// Runner runs Claude CLI processes.
type Runner struct{}

var _ worker.Process = (*Runner)(nil)

// New returns the runner.
func New() *Runner { return &Runner{} }

// launch is one CLI process as the runner will start it.
type launch struct {
	args      []string
	env       []string
	home      string
	workspace string
	// session is the handle the process is started with; fresh marks one that
	// starts the session.
	session string
	fresh   bool
	output  contract.OutputContract
	limits  limits
}

// Run runs one CLI process to its end under the job's watchdogs. A runner
// identity, credential mode or job this runner does not serve is refused with
// worker.ErrRefused before any process starts.
func (r *Runner) Run(ctx context.Context, in worker.Invocation) (worker.InvocationResult, error) {
	plan, err := planLaunch(in)
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("claude: %w: %w", worker.ErrRefused, err)
	}
	transcript := transcriptPath(plan.home, plan.workspace, plan.session)
	before := fileSize(transcript)
	costs := openLedger(plan.home, plan.session, plan.fresh)

	events := newStream(plan.session)
	var stderr bytes.Buffer
	cmd := exec.Command(binary, plan.args...)
	cmd.Dir, cmd.Env = plan.workspace, plan.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(in.Stdin), events, &stderr
	// The CLI leads its own process group, so that what it starts ends with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// How long the streams may stay open after the process has gone.
	cmd.WaitDelay = plan.limits.exitGrace
	fired, err := supervise(ctx, cmd, events, plan.limits)
	if err != nil {
		return worker.InvocationResult{}, fmt.Errorf("claude: %w", err)
	}
	events.finish()

	read := &events.reading
	out := worker.InvocationResult{
		Stdout:        events.raw,
		Stderr:        stderr.Bytes(),
		ExitCode:      exitCode(cmd.ProcessState),
		TerminalEvent: len(read.results) > 0,
		ModelReported: read.modelKey(),
		SessionID:     &plan.session,
		Warnings:      read.warnings(),
		Watchdog:      fired,
		Transcript:    transcriptRef(transcript, before),
	}
	out.Result, out.Failure = read.outcome(plan.output, in.Job.StageRunID, fired, out.ExitCode, ctx.Err() != nil)
	var total string
	out.Usage, total = read.accounting()
	if total != "" {
		out.Usage.CostUSD = costs.charge(total)
	}
	return out, nil
}

// planLaunch turns an invocation into the process to start, or says why this
// runner will not start one.
func planLaunch(in worker.Invocation) (launch, error) {
	var out launch
	// Identity and credential mode are two questions: neither answers the other.
	if in.RunnerID != Name {
		return out, fmt.Errorf("unknown runner %q", in.RunnerID)
	}
	if in.CredentialMode != subscription {
		return out, fmt.Errorf("unsupported credential mode %q", in.CredentialMode)
	}
	agent := in.Job.Spec.Agent
	if agent == nil {
		return out, fmt.Errorf("a %s job has no agent", in.Job.Kind)
	}
	if agent.OutputMode != contract.OutputModeNative {
		return out, fmt.Errorf("unsupported output mode %q", agent.OutputMode)
	}
	schema, err := wireSchema(agent.OutputContract)
	if err != nil {
		return out, err
	}
	out.output = agent.OutputContract
	out.home, out.workspace = string(agent.AccountHome), filepath.Clean(string(in.Job.Paths.Workspace))
	if !filepath.IsAbs(out.home) || !filepath.IsAbs(out.workspace) {
		return out, fmt.Errorf("account home %q and workspace %q must be absolute", out.home, out.workspace)
	}
	out.session = agent.Session.SessionID
	var selector string
	switch agent.Session.Mode {
	case contract.AgentSpecSessionModeNew:
		selector, out.fresh = "--session-id", true
		if out.session == "" {
			if out.session, err = newHandle(); err != nil {
				return out, err
			}
		}
	case contract.AgentSpecSessionModeResume:
		selector = "--resume"
	default:
		return out, fmt.Errorf("unknown session mode %q", agent.Session.Mode)
	}
	if !safeHandle(out.session) {
		return out, fmt.Errorf("unusable session handle %q", out.session)
	}
	if agent.Route.Model == "" || agent.Route.Effort == "" {
		return out, fmt.Errorf("the route names no model or effort")
	}
	out.args = []string{
		"-p", "--output-format", "stream-json", "--verbose", "--json-schema", schema,
		"--model", string(agent.Route.Model), "--effort", string(agent.Route.Effort),
		selector, out.session,
	}
	out.env = environment(in.Env, out.home, out.workspace)
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	timeouts := in.Job.Timeouts
	out.limits = limits{
		wall:      in.Wall,
		stall:     seconds(timeouts.StallS),
		exitGrace: seconds(timeouts.ExitGraceS),
		stopGrace: seconds(timeouts.StopGraceS),
	}
	if out.limits.wall <= 0 {
		out.limits.wall = seconds(timeouts.WallS)
	}
	return out, nil
}

// wireSchema is the agent-facing copy of an output contract's schema, on one line.
func wireSchema(output contract.OutputContract) (string, error) {
	var name string
	switch output {
	case contract.OutputContractFaroResultResearchV1:
		name = "wire/result.research.v1.json"
	case contract.OutputContractFaroDeliveryV1:
		return "", fmt.Errorf("faro produces %s itself: no agent answers with it", output)
	default:
		return "", fmt.Errorf("unknown output contract %q", output)
	}
	raw, err := contracts.Wire.ReadFile(name)
	if err != nil {
		return "", err
	}
	return compact(raw)
}

// environment is the payload's own, plus what the job adds, in which the account
// home alone says who the CLI is: nothing that would hand it another credential or
// send it to another provider is passed on.
func environment(added map[string]string, home, workspace string) []string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		env[name] = value
	}
	maps.Copy(env, added)
	maps.DeleteFunc(env, func(name, _ string) bool { return overridesSubscription(name) })
	env[homeEnv], env["PWD"] = home, workspace
	out := make([]string, 0, len(env))
	for _, name := range slices.Sorted(maps.Keys(env)) {
		out = append(out, name+"="+env[name])
	}
	return out
}

func overridesSubscription(name string) bool {
	return strings.HasPrefix(name, "ANTHROPIC_") || strings.HasPrefix(name, "CLAUDE_CODE_USE_") ||
		name == "CLAUDE_CODE_OAUTH_TOKEN"
}

// safeHandle reports a session handle that can be an argument and a file name as
// it is. Beyond that it is the CLI's business.
func safeHandle(handle string) bool {
	if handle == "" || len(handle) > maxHandleBytes || !utf8.ValidString(handle) ||
		strings.HasPrefix(handle, "-") || handle == "." || handle == ".." {
		return false
	}
	return !strings.ContainsFunc(handle, func(r rune) bool {
		return r <= ' ' || r == 0x7f || r == '/' || r == '\\'
	})
}

// newHandle issues a session handle in the form the CLI accepts, a random UUID.
// It identifies nothing of faro's.
func newHandle() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("session handle: %w", err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
