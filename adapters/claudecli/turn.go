package claudecli

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	// mcp is the --mcp-config file Run writes for the process's life and removes after it; zero for a job with no
	// MCP servers.
	mcp mcpConfig
	// signIns are the servers the turn reaches with the account's own sign-in, by name, with the advice that
	// signs the account in again.
	signIns map[string]string
	mounts  []string
}

var _ worker.Turn = (*turn)(nil)

func (t *turn) Command() []string { return append([]string{binary}, t.args...) }
func (t *turn) Env() []string     { return t.env }
func (t *turn) Inherit() []string { return worker.RuntimeEnv }
func (t *turn) Workspace() string { return t.workspace }

// Mounts is the account's mcp_home for a turn that uses a sign-in held there, else empty: the account's token is
// handed over by value, never kept in a home the CLI refreshes.
func (t *turn) Mounts() []string { return t.mounts }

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
		home:      configHome(in.Job),
		workspace: filepath.Clean(string(in.Job.Paths.TurnDir())),
		stdin:     in.Stdin, stdout: in.Stdout, stderr: in.Stderr,
	}
	own := runHome(in.Job)
	if !filepath.IsAbs(own) || !filepath.IsAbs(t.workspace) {
		return nil, fmt.Errorf("adapters/claudecli: %w: CLI home %q and workspace %q must be absolute", worker.ErrRefused, own, t.workspace)
	}
	if err := r.checkSignIns(agent); err != nil {
		return nil, err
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
		"--model", string(agent.Route.Model),
	}
	if agent.Route.Effort != contract.EffortNone {
		t.args = append(t.args, "--effort", string(agent.Route.Effort))
	}
	// A writable (rw) turn pre-approves edits and shell inside the container, the run's own
	// isolation boundary (ADR 0026): the CLI never bypasses permissions on its own. A stage
	// declaring permission web pre-approves the CLI's own web tools the same way, beside rw's when
	// both apply. A turn given MCP servers pre-approves their tools, one mcp__<name> per server,
	// which the CLI takes as all of that server's tools; a non-interactive turn would otherwise
	// refuse every MCP call. No turn denies a tool.
	var allowed []string
	rw := slices.Contains(agent.Permissions, contract.PermissionRw)
	if rw {
		allowed = append(allowed, writableTools)
	}
	// A turn in a client's folder still reads Faro's own workspace, where the prompt names its inputs.
	if workspace := filepath.Clean(string(in.Job.Paths.Workspace)); workspace != t.workspace {
		t.args = append(t.args, "--add-dir", workspace)
	}
	// Strict, so the CLI reads no MCP server beyond the ones the job names (--mcp-config) or, for an rw turn
	// that names none, no server at all.
	if rw || len(agent.McpServers) > 0 {
		t.args = append(t.args, "--strict-mcp-config")
	}
	t.env = []string{homeEnv + "=" + t.home, "PWD=" + t.workspace}
	// A repo turn is one-shot: nothing wakes it for a command it left in the background, so it waits
	// out its budget. Without background tasks a command ends at its own timeout.
	if in.Job.Dev != nil {
		t.env = append(t.env, "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1")
	}
	tools, err := t.giveMCP(agent, own)
	if err != nil {
		return nil, err
	}
	allowed = append(allowed, tools...)
	if slices.Contains(agent.Permissions, contract.PermissionWeb) {
		allowed = append(allowed, webTools)
	}
	if len(allowed) > 0 {
		t.args = append(t.args, "--allowedTools", strings.Join(allowed, ","))
	}
	t.args = append(t.args, selector, t.session)
	t.limits = worker.InvocationLimits(in)
	t.transcriptPath = TranscriptPath(t.home, t.workspace, t.session)
	t.transcriptBefore = worker.FileSize(t.transcriptPath)
	return t, nil
}

// giveMCP hands t the servers its job names and returns the tools to pre-approve, one mcp__<name> per server. own
// is the run's CLI directory, where the config file lies whatever the config directory is.
func (t *turn) giveMCP(agent *contract.AgentSpec, own string) ([]string, error) {
	if len(agent.McpServers) == 0 {
		return nil, nil
	}
	var err error
	if t.mcp, err = planMCP(own, agent.McpServers); err != nil {
		return nil, err
	}
	t.args = append(t.args, "--mcp-config", t.mcp.path)
	// The CLI waits for its MCP servers before the first turn instead of starting without their tools.
	t.env = append(t.env, "MCP_CONNECTION_NONBLOCKING=0")
	tools := make([]string, len(agent.McpServers))
	for i, s := range agent.McpServers {
		tools[i] = "mcp__" + string(s.Name)
	}
	if t.home == own {
		return tools, nil
	}
	t.mounts, t.signIns = []string{t.home}, map[string]string{}
	for _, s := range agent.McpServers {
		if s.AccountLogin {
			t.signIns[string(s.Name)] = signInAdvice(agent.Route.AccountID, t.home, s.Name, "no longer signed in")
		}
	}
	// The role's skills are installed in the run's own directory, which is not the config directory here; as a
	// plugin directory the CLI reads them from it.
	if info, err := os.Lstat(filepath.Join(own, "skills")); err == nil && info.IsDir() {
		t.args = append(t.args, "--plugin-dir", own)
	}
	return tools, nil
}

// Run supervises cmd under the job's watchdogs through the shared CLI runner and reads the
// stream-json protocol into a typed result. cmd's path, args, env and dir are the host's to set,
// before Run is called.
func (t *turn) Run(ctx context.Context, cmd *exec.Cmd) (worker.InvocationResult, error) {
	if err := t.mcp.write(); err != nil {
		return worker.InvocationResult{}, fmt.Errorf("adapters/claudecli: %w", err)
	}
	defer t.mcp.remove()
	read := newReading(t.session)
	out, err := worker.RunCLI(ctx, cmd, worker.CLIRun{Stdin: t.stdin, Stdout: t.stdout, Stderr: t.stderr, Limits: t.limits},
		func(keep io.Writer) worker.CLIStream { return worker.NewLineStream(keep, read.line) })
	if err != nil {
		return out, fmt.Errorf("adapters/claudecli: %w", err)
	}
	out.TerminalEvent = read.HasTerminalEvent()
	out.ModelReported = read.ModelKey()
	out.Warnings = read.Warnings()
	out.LimitWindows = read.LimitWindows()
	if t.sessionFallback {
		fallback := contract.InvocationSessionFallbackSessionMissing
		out.SessionFallback = &fallback
	}
	out.Result, out.Failure = read.Outcome(t.output, t.stageRunID, out.Watchdog, out.ExitCode, ctx.Err() != nil)
	// A sign-in the server no longer takes shows only here: whatever the model made of the turn without those
	// tools, the run fails by name.
	if failed := read.signedOut(t.signIns, out.ExitCode); failed != nil && ctx.Err() == nil {
		out.Result, out.Failure = nil, failed
	}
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
