// Package runnertest is the conformance suite every adapter of the worker's
// Runner port passes (ADR 0030), and a fake runner that passes it. The suite
// runs each turn on the host through worker.HostProcess, the same framing a
// payload without a container uses, so what it checks is the port alone.
package runnertest

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Behaviour is what one turn's CLI process does, in faro's words; each
// runner's CLI hook writes it in its own protocol.
type Behaviour string

const (
	// Succeed names the session it was started with, ends with a successful
	// terminal event whose structured result is a research body with status
	// `done`, and appends to that session's transcript.
	Succeed Behaviour = "succeed"
	// Warn is Succeed after warning that the `seven_day` window runs out.
	Warn Behaviour = "warn"
	// Auth ends with a terminal event refusing the credential (HTTP 401).
	Auth Behaviour = "auth"
	// Limit ends with a terminal event of a rejected `five_hour` window and
	// that window's reset (HTTP 429).
	Limit Behaviour = "limit"
	// Malformed writes a line that is no event among its events and ends without a terminal event: a
	// skipped line never stands in for one.
	Malformed Behaviour = "malformed"
	// Truncate reports usage and exits without a terminal event.
	Truncate Behaviour = "truncate"
	// Hang names its session, then says nothing and never exits by itself.
	Hang Behaviour = "hang"
)

// conformanceSchema is the result schema id every conformance job carries: this suite checks the
// Runner port alone, which reads and reports an output contract id without ever loading a schema
// by it.
const conformanceSchema = contract.OutputContract("faro/result.research.v2")

// CLI is a test's hold on the agent CLI a runner's turns start.
type CLI interface {
	// Script makes the next turn processes behave as given, one each, in order.
	Script(t *testing.T, turns ...Behaviour)
	// Calls is how many turn processes have started.
	Calls(t *testing.T) int
	// TokenFile is a fresh, valid, owner-only token file of the runner's account.
	TokenFile(t *testing.T) string
}

// Unreported is implemented by a CLI whose own protocol never says some of what the suite
// otherwise asks of every runner. The suite then asks nothing of the runner there, and keeps
// every other check: a CLI that implements nothing of it is held to the whole suite.
type Unreported interface {
	Unreported() Gaps
}

// Gaps name what a CLI's protocol or account cannot carry.
type Gaps struct {
	// Windows: the CLI names no usage window and warns of none, so Warn is scripted as a plain
	// success and no limit window is asked for.
	Windows bool
	// Reset: a limit names no machine-readable reset time, so its failure may carry none.
	Reset bool
	// OwnSession: the CLI names a fresh session itself and takes none from its caller, so a fresh
	// turn confirms a session of its own and a resume resumes the one it confirmed.
	OwnSession bool
	// HomeCredential: the account's credential is a home directory the CLI reads and refreshes
	// in place, never a value handed to the process, so a valid token file yields no secret and
	// every turn asks to have that home mounted.
	HomeCredential bool
	// Record: the CLI keeps its sessions where no runner can point at one, so a turn names no
	// transcript, a re-read trusts none, and a resume cannot be checked before it starts.
	Record bool
}

func gaps(cli CLI) Gaps {
	if u, ok := cli.(Unreported); ok {
		return u.Unreported()
	}
	return Gaps{}
}

const (
	stageRunID   = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-00000000c001")
	taskID       = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-00000000c002")
	firstSession = "0193a1b2-c3d4-7e5f-8a9b-00000000c003"
	otherSession = "0193a1b2-c3d4-7e5f-8a9b-00000000c004"
)

// Run checks one adapter; newPair returns a fresh runner and its CLI per case.
// bound is the give-up limit of a turn the suite only needs to end.
func Run(t *testing.T, bound time.Duration, newPair func(t *testing.T) (worker.Runner, CLI)) {
	s := suite{bound: bound, newPair: newPair}
	t.Run("a fresh turn yields its candidate and confirms its session", s.fresh)
	t.Run("a resume of the confirmed session resumes it", s.resume)
	t.Run("a resume of a missing session starts fresh marked session_missing", s.missingSession)
	t.Run("typed failures are classified", s.typedFailures)
	t.Run("a warning is no failure", s.warning)
	t.Run("a broken stream is a protocol error", s.brokenStream)
	t.Run("a silent CLI is stopped as stalled", s.stall)
	t.Run("an invocation the runner cannot serve starts no process", s.refused)
	t.Run("the turn carries no credential and the token file is checked", s.credentials)
	t.Run("the runner declares its capabilities on the port", s.capabilities)
	t.Run("MCP servers are given as declared or refused", s.mcpServers)
}

type suite struct {
	bound   time.Duration
	newPair func(t *testing.T) (worker.Runner, CLI)
}

func (s suite) fresh(t *testing.T) {
	r, cli := s.newPair(t)
	job := agentJob(t, cli)
	cli.Script(t, Succeed)
	var stdout bytes.Buffer
	got := s.turn(t, invocation(job, r, &stdout))
	check(t, cli.Calls(t) == 1, "%d processes, want 1", cli.Calls(t))
	succeeded(t, got)
	check(t, got.TerminalEvent && got.Watchdog == "" && got.SessionFallback == nil,
		"terminal %v, watchdog %q, fallback %v", got.TerminalEvent, got.Watchdog, got.SessionFallback)
	session := confirmed(t, cli, got)
	check(t, !got.Usage.Partial && got.Usage.InputTokens+got.Usage.OutputTokens > 0, "usage %+v, want whole and nonzero", got.Usage)
	check(t, stdout.Len() > 0 && len(got.Stdout) == 0, "stdout reached the destination %d bytes, kept %d", stdout.Len(), len(got.Stdout))
	if gaps(cli).Record {
		check(t, got.Transcript == nil, "a CLI that keeps no record named transcript %+v", got.Transcript)
		ref := contract.TranscriptRef{Path: contract.AbsPath(filepath.Join(string(job.Paths.RunDir), "inv-1.stdout"))}
		check(t, r.Transcript(job, ref, session) == nil, "a CLI that keeps no record had a transcript trusted")
		return
	}
	if got.Transcript == nil {
		t.Fatal("a confirmed session left no transcript pointer")
	}
	again := r.Transcript(job, *got.Transcript, session)
	check(t, again != nil && again.Path == got.Transcript.Path, "re-read of the confirmed transcript = %+v", again)
	check(t, r.Transcript(job, *got.Transcript, otherSession) == nil, "another session's read was trusted")
	check(t, r.Transcript(job, *got.Transcript, "") == nil, "a read with no confirmed session was trusted")
}

func (s suite) resume(t *testing.T) {
	r, cli := s.newPair(t)
	job := agentJob(t, cli)
	cli.Script(t, Succeed, Succeed)
	first := s.turn(t, invocation(job, r, nil))
	succeeded(t, first)
	session := confirmed(t, cli, first)
	// A later attempt checks for the kept transcript before it resumes.
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: session}
	got := s.turn(t, invocation(job, r, nil))
	check(t, cli.Calls(t) == 2, "%d processes, want 2", cli.Calls(t))
	succeeded(t, got)
	check(t, got.SessionID != nil && *got.SessionID == session, "resumed session %v, want %s", got.SessionID, session)
	check(t, got.SessionFallback == nil, "a kept session fell back (%v)", got.SessionFallback)
}

func (s suite) missingSession(t *testing.T) {
	r, cli := s.newPair(t)
	if gaps(cli).Record {
		t.Skip("the CLI keeps no record a runner can check before a resume")
	}
	job := agentJob(t, cli)
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: otherSession}
	cli.Script(t, Succeed)
	got := s.turn(t, invocation(job, r, nil))
	succeeded(t, got)
	check(t, got.SessionFallback != nil && *got.SessionFallback == contract.InvocationSessionFallbackSessionMissing,
		"fallback %v, want session_missing", got.SessionFallback)
	check(t, got.SessionID != nil && *got.SessionID != otherSession && *got.SessionID != "",
		"session %v, want a fresh one", got.SessionID)
}

func (s suite) typedFailures(t *testing.T) {
	for _, row := range []struct {
		behaviour Behaviour
		class     contract.FailureClass
		status    int
	}{
		{Auth, contract.FailureClassAuth, 401},
		{Limit, contract.FailureClassLimit, 429},
	} {
		t.Run(string(row.behaviour), func(t *testing.T) {
			r, cli := s.newPair(t)
			cli.Script(t, row.behaviour)
			got := s.turn(t, invocation(agentJob(t, cli), r, nil))
			failed(t, got, row.class)
			check(t, got.TerminalEvent, "a typed failure without its terminal event")
			check(t, got.Failure.HTTPStatus != nil && *got.Failure.HTTPStatus == row.status,
				"HTTP status %v, want %d", got.Failure.HTTPStatus, row.status)
			if row.class == contract.FailureClassLimit && !gaps(cli).Reset {
				check(t, got.Failure.ResetsAt != nil, "a limit without its reset")
			}
			if row.class == contract.FailureClassLimit && !gaps(cli).Windows {
				check(t, hasWindow(got.LimitWindows, "five_hour", contract.LimitWindowStatusRejected),
					"limit windows %+v, want five_hour rejected", got.LimitWindows)
			}
		})
	}
}

func (s suite) warning(t *testing.T) {
	r, cli := s.newPair(t)
	if gaps(cli).Windows {
		cli.Script(t, Succeed)
		got := s.turn(t, invocation(agentJob(t, cli), r, nil))
		succeeded(t, got)
		check(t, len(got.Warnings) == 0 && len(got.LimitWindows) == 0,
			"a CLI that names no window yielded warnings %+v and windows %+v", got.Warnings, got.LimitWindows)
		return
	}
	cli.Script(t, Warn)
	got := s.turn(t, invocation(agentJob(t, cli), r, nil))
	succeeded(t, got)
	check(t, slices.ContainsFunc(got.Warnings, func(w worker.Warning) bool { return w.Window == "seven_day" }),
		"warnings %+v, want seven_day", got.Warnings)
	check(t, hasWindow(got.LimitWindows, "seven_day", contract.LimitWindowStatusAllowedWarning),
		"limit windows %+v, want seven_day allowed_warning", got.LimitWindows)
}

func (s suite) brokenStream(t *testing.T) {
	for _, behaviour := range []Behaviour{Malformed, Truncate} {
		t.Run(string(behaviour), func(t *testing.T) {
			r, cli := s.newPair(t)
			cli.Script(t, behaviour)
			got := s.turn(t, invocation(agentJob(t, cli), r, nil))
			failed(t, got, contract.FailureClassProtocolError)
			if behaviour == Truncate {
				check(t, !got.TerminalEvent && got.Usage.Partial, "terminal %v, partial %v, want a partial sum",
					got.TerminalEvent, got.Usage.Partial)
			}
		})
	}
}

func (s suite) stall(t *testing.T) {
	r, cli := s.newPair(t)
	job := agentJob(t, cli)
	job.Timeouts.StallS = 1
	cli.Script(t, Hang)
	got := s.turn(t, invocation(job, r, nil))
	check(t, got.Watchdog == worker.WatchdogStall, "watchdog %q, want stall", got.Watchdog)
	failed(t, got, contract.FailureClassStalled)
}

func (s suite) refused(t *testing.T) {
	r, cli := s.newPair(t)
	job := agentJob(t, cli)
	job.Spec.Agent.OutputMode = contract.OutputModeFile
	cli.Script(t, Succeed)
	in := invocation(job, r, nil)
	_, err := r.Turn(in)
	check(t, errors.Is(err, worker.ErrRefused), "Turn = %v, want ErrRefused", err)
	ctx, cancel := context.WithTimeout(t.Context(), s.bound)
	defer cancel()
	_, err = worker.HostProcess{}.Run(ctx, in)
	check(t, errors.Is(err, worker.ErrRefused), "Run = %v, want ErrRefused", err)
	check(t, cli.Calls(t) == 0, "a refused invocation started %d processes", cli.Calls(t))
}

func (s suite) credentials(t *testing.T) {
	r, cli := s.newPair(t)
	job := agentJob(t, cli)
	secrets, err := r.Secrets(string(job.Spec.Agent.TokenFile))
	if err != nil || (len(secrets) == 0) != gaps(cli).HomeCredential {
		t.Fatalf("Secrets of a valid token file = %d secrets, %v (home credential %v)", len(secrets), err, gaps(cli).HomeCredential)
	}
	turn, err := r.Turn(invocation(job, r, nil))
	if err != nil {
		t.Fatal(err)
	}
	check(t, len(turn.Command()) > 0, "a turn with no command")
	check(t, turn.Workspace() == filepath.Clean(string(job.Paths.TurnDir())), "workspace %q", turn.Workspace())
	for _, secret := range secrets {
		check(t, secret.Name != "" && secret.Value != "", "an empty secret")
		check(t, !slices.Contains(turn.Inherit(), secret.Name), "the turn inherits %s", secret.Name)
		for _, field := range slices.Concat(turn.Command(), turn.Env()) {
			name, _, _ := strings.Cut(field, "=")
			check(t, name != secret.Name && !strings.Contains(field, secret.Value), "the turn carries %s", secret.Name)
		}
	}
	// A home the CLI keeps its own login in is checked by its runner; only a token file read by
	// value must be owner-only.
	readable := cli.TokenFile(t)
	if info, err := os.Lstat(readable); err == nil && info.Mode().IsRegular() {
		if err := os.Chmod(readable, 0o640); err != nil {
			t.Fatal(err)
		}
		_, err = r.Secrets(readable)
		check(t, err != nil, "a group-readable token file was accepted")
	}
	_, err = r.Secrets(filepath.Join(t.TempDir(), "absent"))
	check(t, err != nil, "a missing token file was accepted")
}

// capabilities: what a container runtime and collection read of a runner is part of the port,
// never found by probing for an optional interface. A runner names its own sessions exactly when
// its CLI does; a turn asks to have mounted exactly the account home its CLI keeps its login in,
// as absolute, clean directories holding the token file, and nothing for a token read by value.
func (s suite) capabilities(t *testing.T) {
	r, cli := s.newPair(t)
	if limited, ok := r.(interface{ ServesFamilies() []contract.Key }); ok {
		families := limited.ServesFamilies()
		check(t, len(families) > 0 && !slices.Contains(families, ""), "invalid served families %q", families)
	}
	job := agentJob(t, cli)
	check(t, r.NamesOwnSessions() == gaps(cli).OwnSession,
		"NamesOwnSessions = %v, want %v", r.NamesOwnSessions(), gaps(cli).OwnSession)
	turn, err := r.Turn(invocation(job, r, nil))
	if err != nil {
		t.Fatal(err)
	}
	mounts := turn.Mounts()
	if !gaps(cli).HomeCredential {
		check(t, len(mounts) == 0, "a token read by value asked for mounts %q", mounts)
		return
	}
	token := string(job.Spec.Agent.TokenFile)
	holds := false
	for _, dir := range mounts {
		check(t, filepath.IsAbs(dir) && filepath.Clean(dir) == dir && dir != "/", "unusable mount %q", dir)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("mount %q is no directory", dir)
		}
		rel, err := filepath.Rel(dir, token)
		holds = holds || (err == nil && filepath.IsLocal(rel)) || dir == token
	}
	check(t, holds, "mounts %q do not hold the account's token file %s", mounts, token)
}

// mcpServers: a runner that gives a turn MCP servers says which credential kinds, and refuses a turn whose account
// is signed out of a server it reaches with a sign-in; one that gives none refuses a job naming a server. Either
// refusal precedes any process.
func (s suite) mcpServers(t *testing.T) {
	r, cli := s.newPair(t)
	job := agentJob(t, cli)
	const server, url = contract.McpServerName("library"), contract.McpServerURL("https://library.example.invalid/mcp")
	job.Spec.Agent.McpServers = []contract.AgentSpecMcpServersElem{{Name: server, URL: url}}
	given, ok := r.(worker.MCPRunner)
	if !ok {
		_, err := r.Turn(invocation(job, r, nil))
		check(t, errors.Is(err, worker.ErrRefused), "a runner giving no MCP server planned a turn naming one: %v", err)
		check(t, cli.Calls(t) == 0, "a refused invocation started %d processes", cli.Calls(t))
		return
	}
	kinds := given.GivesMCP()
	check(t, len(kinds) > 0, "an MCP runner that gives no credential kind")
	if _, err := r.Turn(invocation(job, r, nil)); err != nil {
		t.Fatalf("a turn naming a server without a credential: %v", err)
	}
	if !slices.Contains(kinds, contract.McpSourceKindAccountLogin) {
		return
	}
	home := contract.AbsPath(filepath.Join(filepath.Dir(string(job.Paths.TempRoot)), "mcp-home"))
	if err := os.Mkdir(string(home), 0o700); err != nil {
		t.Fatal(err)
	}
	state := given.MCPSignIn(home, server, url)
	check(t, state == contract.McpSignInSignedOut, "an empty home reads %q, want signed_out", state)
	job.Spec.Agent.McpServers[0].AccountLogin, job.Spec.Agent.McpHome = true, &home
	_, err := r.Turn(invocation(job, r, nil))
	check(t, errors.Is(err, worker.ErrMCPSignedOut), "Turn of a signed-out account = %v, want ErrMCPSignedOut", err)
	check(t, cli.Calls(t) == 0, "a refused invocation started %d processes", cli.Calls(t))
}

func (s suite) turn(t *testing.T, in worker.Invocation) worker.InvocationResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), s.bound)
	defer cancel()
	got, err := worker.HostProcess{}.Run(ctx, in)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}
	return got
}

// agentJob is a research execute job whose run directory, CLI directory,
// workspace and temp root exist, on the runner's own token file.
func agentJob(t *testing.T, cli CLI) contract.Job {
	t.Helper()
	// macOS can put the temporary directory under the /var symlink.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hex := strings.ReplaceAll(string(stageRunID), "-", "")
	runDir, workspace, temp := filepath.Join(root, "runs", hex), filepath.Join(root, "work", hex), filepath.Join(root, "tmp")
	for _, dir := range []string{filepath.Join(runDir, "cli"), workspace, temp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return contract.Job{
		Schema: "faro/job.v1", Kind: contract.StageKindExecute, Stage: "execute", Attempt: 1,
		StageRunID: stageRunID, TaskID: taskID, WorkspaceKind: contract.WorkspaceKindDir, Repos: []contract.JobReposElem{},
		Paths:    contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace), TempRoot: contract.AbsPath(temp)},
		Timeouts: contract.JobTimeouts{WallS: 60, StallS: 30, ExitGraceS: 5, StopGraceS: 1, ResumeMinS: 1},
		Spec: contract.JobSpec{Type: contract.JobSpecTypeAgent, Agent: &contract.AgentSpec{
			Role: "research", Permissions: []contract.Permission{contract.PermissionRo},
			OutputMode: contract.OutputModeNative,
			Result: contract.AgentSpecResult{
				ID: conformanceSchema, SHA256: contract.SHA256(strings.Repeat("a", 64)), Schema: "{}", Wire: "{}",
			},
			Route: contract.Route{AccountID: "conformance", CLI: contract.CLISubscription, Model: "conformance-model",
				Effort: contract.EffortHigh, Source: contract.RouteSourceRoutingTable},
			Session:   contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: firstSession},
			TokenFile: contract.AbsPath(cli.TokenFile(t)),
		}},
	}
}

func invocation(job contract.Job, r worker.Runner, stdout *bytes.Buffer) worker.Invocation {
	in := worker.Invocation{
		Job: job, Runner: r, Stdin: []byte("Conformance prompt.\n"),
		Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
	}
	if stdout != nil {
		in.Stdout = stdout
	}
	return in
}

// confirmed is the session a fresh turn confirmed: the job's own, unless the CLI names its own.
func confirmed(t *testing.T, cli CLI, got worker.InvocationResult) string {
	t.Helper()
	if got.SessionID == nil || *got.SessionID == "" {
		t.Fatalf("a fresh turn confirmed no session")
	}
	if !gaps(cli).OwnSession {
		check(t, *got.SessionID == firstSession, "session %s, want the job's %s", *got.SessionID, firstSession)
	}
	return *got.SessionID
}

func succeeded(t *testing.T, got worker.InvocationResult) {
	t.Helper()
	if got.Failure != nil {
		t.Fatalf("failure %s, want a candidate", got.Failure.Class)
	}
	if got.Result == nil {
		t.Fatal("no candidate")
	}
	check(t, got.Result.Schema == conformanceSchema && got.Result.RoutingKey == contract.StageOutcomeDone,
		"candidate %s routed %q, want research routed done", got.Result.Schema, got.Result.RoutingKey)
}

func failed(t *testing.T, got worker.InvocationResult, class contract.FailureClass) {
	t.Helper()
	if got.Failure == nil {
		t.Fatalf("no failure, want %s", class)
	}
	check(t, got.Failure.Class == class, "failure %s, want %s", got.Failure.Class, class)
	check(t, got.Result == nil, "a failed turn kept a candidate")
	check(t, got.Failure.Detail != nil && strings.TrimSpace(*got.Failure.Detail) != "", "%s carries no detail", class)
}

func hasWindow(windows []contract.LimitWindow, name string, status contract.LimitWindowStatus) bool {
	return slices.ContainsFunc(windows, func(w contract.LimitWindow) bool {
		return w.Window == name && w.Status != nil && *w.Status == status
	})
}

func check(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}
