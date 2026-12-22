package opencode_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/opencodecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/runnertest"
)

// opencodeHook scripts the fake opencode from the captures under testdata/opencode for the
// conformance suite. OpenCode names its own sessions, keeps them under its HOME directory,
// reports no quota windows, and has no transcript pointer.
type opencodeHook struct{ f *fakeOpencode }

func (o *opencodeHook) Unreported() runnertest.Gaps {
	return runnertest.Gaps{Windows: true, Reset: true, OwnSession: true, HomeCredential: true, Record: true}
}

func (o *opencodeHook) Script(t *testing.T, turns ...runnertest.Behaviour) {
	t.Helper()
	for _, behaviour := range turns {
		o.f.plan(t, opencodeTurn(t, behaviour))
	}
}

func (o *opencodeHook) Calls(t *testing.T) int { return o.f.calls(t) }

func (o *opencodeHook) TokenFile(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return newAccount(t, root).home
}

func opencodeTurn(t *testing.T, behaviour runnertest.Behaviour) turn {
	t.Helper()
	switch behaviour {
	case runnertest.Succeed, runnertest.Warn:
		return succeed(t, []byte(`{"status":"done"}`))
	case runnertest.Auth:
		return turn{stdout: fixture(t, "auth-401"), code: 1}
	case runnertest.Limit:
		return turn{stdout: fixture(t, "limit-no-reset"), code: 1}
	case runnertest.Malformed:
		return turn{stdout: fixture(t, "malformed-midstream"), code: 1}
	case runnertest.Truncate:
		return turn{stdout: fixture(t, "truncated")}
	case runnertest.Hang:
		first, _, _ := bytes.Cut(fixture(t, "free-ok"), []byte("\n"))
		return turn{stdout: append(first, '\n'), action: "stall"}
	}
	t.Fatalf("unknown behaviour %q", behaviour)
	return turn{}
}

// AC-1: the opencode runner passes the Runner conformance suite every adapter passes (ADR 0030).
func TestOpencodeCLIPassesTheRunnerSuite(t *testing.T) {
	unixOnly(t)
	runnertest.Run(t, livewait.Bound(t), func(t *testing.T) (worker.Runner, runnertest.CLI) {
		return opencodecli.New(), &opencodeHook{f: newFakeOpencode(t)}
	})
}

func option(argv []string, long, short string) (string, bool) {
	for i, arg := range argv {
		if (arg == long || (short != "" && arg == short)) && i+1 < len(argv) {
			return argv[i+1], true
		}
		if value, ok := strings.CutPrefix(arg, long+"="); ok {
			return value, true
		}
	}
	return "", false
}

func checkConfigContent(t *testing.T, raw string) {
	t.Helper()
	if raw == "" {
		t.Fatal("OPENCODE_CONFIG_CONTENT is empty")
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("OPENCODE_CONFIG_CONTENT %q is not valid JSON: %v", raw, err)
	}
	_, hasPerm := cfg["permission"]
	_, hasPerms := cfg["permissions"]
	if !hasPerm && !hasPerms {
		t.Errorf("OPENCODE_CONFIG_CONTENT %s sets neither permission nor permissions", raw)
	}
	_, hasAuto := cfg["autoupdate"]
	_, hasUpdate := cfg["update"]
	if !hasAuto && !hasUpdate {
		t.Errorf("OPENCODE_CONFIG_CONTENT %s sets neither autoupdate nor update", raw)
	}
	_, hasShare := cfg["share"]
	_, hasSharing := cfg["sharing"]
	if !hasShare && !hasSharing {
		t.Errorf("OPENCODE_CONFIG_CONTENT %s sets neither share nor sharing", raw)
	}
}

// AC-1: a turn runs `opencode run --format json --model <model>` with the prompt and result schema
// on stdin (or native schema flag), sets HOME to the account home and OPENCODE_CONFIG_CONTENT for
// unattended container execution, inherits worker.RuntimeEnv less HOME, and leaks no host keys.
func TestOpencodeTurnCommandPinsRouteAndPermission(t *testing.T) {
	for _, tc := range []struct {
		name        string
		permissions []contract.Permission
		model       string
		effort      contract.Effort
	}{
		{"ro-low", []contract.Permission{contract.PermissionRo}, freeModel, contract.EffortLow},
		{"rw-high", []contract.Permission{contract.PermissionRo, contract.PermissionRw}, freeModel, contract.EffortHigh},
		{"ro-web-xhigh", []contract.Permission{contract.PermissionRo, contract.PermissionWeb}, paidModel, contract.EffortXhigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeOpencode(t)
			a := newAccount(t, f.root)
			job := opencodeJob(t, f.root, a, tc.model)
			job.Spec.Agent.Permissions = tc.permissions
			if slices.Contains(tc.permissions, contract.PermissionRw) {
				job.WorkspaceKind = contract.WorkspaceKindRwMain
			}
			job.Spec.Agent.Route.Effort = tc.effort
			f.plan(t, succeed(t, researchBody(t)))
			got := runTurn(t, job)
			if got.Failure != nil || got.Result == nil {
				t.Fatalf("turn failure %+v, result %v", got.Failure, got.Result)
			}
			checkFreshTurnPins(t, f, job, a, tc.model, tc.effort)
		})
	}
}

func checkFreshTurnPins(t *testing.T, f *fakeOpencode, job contract.Job, a account, wantModel string, wantEffort contract.Effort) {
	t.Helper()
	argv := f.argv(t, 1)
	if len(argv) < 2 || argv[0] != "run" {
		t.Fatalf("argv %q, want subcommand run", argv)
	}
	if format, ok := option(argv, "--format", ""); !ok || format != "json" {
		t.Errorf("format %q (%v), want json", format, ok)
	}
	// The pinned v2 CLI takes the effort as the model's variant, provider/model#variant; it has no --variant.
	if model, ok := option(argv, "--model", "-m"); !ok || model != wantModel+"#"+string(wantEffort) {
		t.Errorf("model %q (%v), want %s#%s", model, ok, wantModel, wantEffort)
	}
	if slices.ContainsFunc(argv, func(arg string) bool { return arg == "--variant" || strings.HasPrefix(arg, "--variant=") }) {
		t.Errorf("argv %q carries --variant, which the pinned CLI refuses", argv)
	}
	// A turn runs its own private server, so the turn's HOME and config govern it and nothing outlives it.
	if !slices.Contains(argv, "--standalone") {
		t.Errorf("argv %q lacks --standalone: the CLI would start or reuse a background server", argv)
	}
	for _, flag := range []string{"--continue", "-c", "--session", "-s"} {
		if _, valued := option(argv, flag, ""); slices.Contains(argv, flag) || valued {
			t.Errorf("fresh turn argv %q carries %s", argv, flag)
		}
	}
	stdin := f.field(t, 1, "stdin")
	if !strings.Contains(stdin, prompt) {
		t.Errorf("stdin %q does not carry prompt %q", stdin, prompt)
	}
	schemaFile, _ := os.ReadFile(filepath.Join(f.root, "calls", "1", "schema"))
	if !strings.Contains(stdin, job.Spec.Agent.Result.Wire) && string(schemaFile) != job.Spec.Agent.Result.Wire {
		t.Error("neither stdin nor a native schema flag carries the job's wire result schema")
	}
	if cwd := f.field(t, 1, "cwd"); cwd != string(job.Paths.Workspace) {
		t.Errorf("cwd %q, want workspace %s", cwd, job.Paths.Workspace)
	}
	if home := f.field(t, 1, "home"); home != a.home {
		t.Errorf("HOME %q, want account home %s", home, a.home)
	}
	checkConfigContent(t, f.field(t, 1, "config-content"))
	if present := strings.Fields(f.field(t, 1, "env-present")); len(present) > 0 {
		t.Errorf("CLI inherited host variables %q", present)
	}
	checkTurnPlan(t, job, a)
}

func checkTurnPlan(t *testing.T, job contract.Job, a account) {
	t.Helper()
	runner := opencodecli.New()
	if !runner.NamesOwnSessions() {
		t.Error("NamesOwnSessions() = false, want true")
	}
	if tr := runner.Transcript(job, contract.TranscriptRef{}, ""); tr != nil {
		t.Errorf("Transcript() = %+v, want nil", tr)
	}
	plan, err := runner.Turn(worker.Invocation{Job: job, Runner: runner, Stdin: []byte(prompt)})
	must(t, err)
	if cmd := plan.Command(); len(cmd) < 2 || cmd[0] != "opencode" {
		t.Errorf("command %q, want opencode on PATH", cmd)
	}
	if !slices.Contains(plan.Env(), "HOME="+a.home) {
		t.Errorf("env %q does not set HOME=%s", plan.Env(), a.home)
	}
	for _, name := range plan.Inherit() {
		if name == "HOME" || !slices.Contains(worker.RuntimeEnv, name) {
			t.Errorf("turn inherits %s, outside worker.RuntimeEnv less HOME", name)
		}
	}
	for _, field := range slices.Concat(plan.Command(), plan.Env()) {
		if strings.Contains(field, loginCanary) || strings.Contains(field, hostKeyCanary) {
			t.Errorf("turn leaks credential %q", field)
		}
	}
}

// AC-1: a resumed turn passes --session with the confirmed session id, never --continue/-c,
// and treats a mismatched sessionID from the stream as a protocol error.
func TestOpencodeResumeNamesTheConfirmedSession(t *testing.T) {
	f := newFakeOpencode(t)
	job := opencodeJob(t, f.root, newAccount(t, f.root), freeModel)
	f.plan(t, succeed(t, researchBody(t)))
	f.plan(t, succeed(t, researchBody(t)))
	first := runTurn(t, job)
	if first.SessionID == nil || *first.SessionID != sessionOf(1) {
		t.Fatalf("fresh turn confirmed %v, want %s", first.SessionID, sessionOf(1))
	}
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: sessionOf(1)}
	resumed := runTurn(t, job)
	if resumed.Failure != nil || resumed.SessionID == nil || *resumed.SessionID != sessionOf(1) || resumed.SessionFallback != nil {
		t.Fatalf("resume: failure %+v, session %v, fallback %v", resumed.Failure, resumed.SessionID, resumed.SessionFallback)
	}
	argv := f.argv(t, 2)
	if sid, ok := option(argv, "--session", "-s"); !ok || sid != sessionOf(1) {
		t.Fatalf("resume argv %q, want --session %s", argv, sessionOf(1))
	}
	for _, flag := range []string{"--continue", "-c"} {
		if slices.Contains(argv, flag) {
			t.Errorf("resume argv %q carries %s", argv, flag)
		}
	}

	// A stream naming a different session on resume is a protocol error, never a success.
	f.plan(t, turn{stdout: withText(t, capture(t, "free-ok"), researchBody(t))})
	crossed := runTurn(t, job)
	if crossed.Result != nil || crossed.Failure == nil || crossed.Failure.Class != contract.FailureClassProtocolError {
		t.Errorf("crossed session: result %v, failure %+v; want protocol_error", crossed.Result, crossed.Failure)
	}
}

// AC-1: invalid invocations are refused with worker.ErrRefused before any process starts, and
// worker.MCPCLIs does not list opencode.
func TestOpencodeTurnRefusesInvalidInvocations(t *testing.T) {
	clis := worker.MCPCLIs(map[contract.CLI]worker.Runner{
		contract.CLISubscription: claudecli.New(),
		contract.CLIOpencode:     opencodecli.New(),
	})
	if slices.Contains(clis, contract.CLIOpencode) {
		t.Errorf("worker.MCPCLIs returned %q, want opencode excluded", clis)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*contract.Job)
	}{
		{"no-agent", func(j *contract.Job) { j.Spec.Agent = nil }},
		{"mcp-servers", func(j *contract.Job) {
			j.Spec.Agent.McpServers = []contract.AgentSpecMcpServersElem{{Name: "srv", URL: "https://example.invalid/mcp", TokenFile: "/tmp/tok"}}
		}},
		{"non-native-output", func(j *contract.Job) { j.Spec.Agent.OutputMode = "text" }},
		{"empty-model", func(j *contract.Job) { j.Spec.Agent.Route.Model = "" }},
		{"empty-effort", func(j *contract.Job) { j.Spec.Agent.Route.Effort = "" }},
		{"bad-session-control", func(j *contract.Job) {
			j.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: "ses_bad\nid"}
		}},
		{"bad-session-long", func(j *contract.Job) {
			j.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: strings.Repeat("a", 129)}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeOpencode(t)
			job := opencodeJob(t, f.root, newAccount(t, f.root), freeModel)
			tc.mutate(&job)
			in := worker.Invocation{Job: job, Runner: opencodecli.New(), Stdin: []byte(prompt)}
			if _, err := opencodecli.New().Turn(in); !errors.Is(err, worker.ErrRefused) {
				t.Errorf("Turn = %v, want ErrRefused", err)
			}
			if _, err := (worker.HostProcess{}).Run(livewait.Context(t), in); !errors.Is(err, worker.ErrRefused) {
				t.Errorf("Run = %v, want ErrRefused", err)
			}
			if f.calls(t) != 0 {
				t.Errorf("%d opencode processes started, want 0", f.calls(t))
			}
		})
	}
}

// AC-1, AC-4: usage tokens and cost are summed across step_finish events (free models record 0,
// multi-step turns sum exact decimals and only non-tool-call step_finish is terminal); a plain
// non-JSON final message is neither a candidate nor a failure.
func TestOpencodeUsageAndCostRecorded(t *testing.T) {
	t.Run("free-zero-cost", func(t *testing.T) {
		f := newFakeOpencode(t)
		job := opencodeJob(t, f.root, newAccount(t, f.root), freeModel)
		f.plan(t, succeed(t, researchBody(t)))
		got := runTurn(t, job)
		if got.Failure != nil || got.Result == nil || !got.TerminalEvent {
			t.Fatalf("failure %+v, result %v, terminal %v", got.Failure, got.Result, got.TerminalEvent)
		}
		u := got.Usage
		if u.InputTokens != 10200 || u.OutputTokens != 450 || u.CacheReadTokens != 1500 || u.CacheWriteTokens != 0 || u.Partial {
			t.Errorf("usage %+v, want input 10200, output 450, cache read 1500, cache write 0, whole", u)
		}
		if u.ReasoningTokens == nil || *u.ReasoningTokens != 300 {
			t.Errorf("reasoning tokens %v, want 300", u.ReasoningTokens)
		}
		decimalEqual(t, u.CostUSD, "0")
	})

	t.Run("paid-multistep-sum", func(t *testing.T) {
		f := newFakeOpencode(t)
		job := opencodeJob(t, f.root, newAccount(t, f.root), paidModel)
		f.plan(t, turn{stdout: withText(t, fixture(t, "paid-multistep-ok"), researchBody(t)), keep: true})
		got := runTurn(t, job)
		if got.Failure != nil || got.Result == nil || !got.TerminalEvent {
			t.Fatalf("failure %+v, result %v, terminal %v", got.Failure, got.Result, got.TerminalEvent)
		}
		u := got.Usage
		if u.InputTokens != 6500 || u.OutputTokens != 400 || u.CacheReadTokens != 4000 || u.CacheWriteTokens != 300 || u.Partial {
			t.Errorf("usage %+v, want summed input 6500, output 400, cache read 4000, cache write 300", u)
		}
		if u.ReasoningTokens == nil || *u.ReasoningTokens != 200 {
			t.Errorf("reasoning tokens %v, want 200", u.ReasoningTokens)
		}
		decimalEqual(t, u.CostUSD, "0.005")
	})

	t.Run("plain-text-no-candidate", func(t *testing.T) {
		f := newFakeOpencode(t)
		job := opencodeJob(t, f.root, newAccount(t, f.root), freeModel)
		f.plan(t, turn{stdout: fixture(t, "plain-ok")})
		got := runTurn(t, job)
		if got.Result != nil || got.Failure != nil || !got.TerminalEvent {
			t.Errorf("plain response: result %v, failure %+v, terminal %v; want neither after terminal event",
				got.Result, got.Failure, got.TerminalEvent)
		}
	})
}

// AC-3, AC-4: OpenCode error events are classified from their message text into limit (429, with
// parsed resets_at when stated, else nil) and auth (401); an error before a session confirms none;
// a stream without a terminal event marks usage partial.
func TestOpencodeLimitAndAuthFailuresAreTyped(t *testing.T) {
	for _, tc := range []struct {
		capture   string
		class     contract.FailureClass
		status    int
		wantReset string
	}{
		{"limit-with-reset", contract.FailureClassLimit, 429, "2026-12-18T00:00:00Z"},
		{"limit-no-reset", contract.FailureClassLimit, 429, ""},
		{"limit-exceeded", contract.FailureClassLimit, 429, ""},
		{"auth-401", contract.FailureClassAuth, 401, ""},
	} {
		t.Run(tc.capture, func(t *testing.T) {
			f := newFakeOpencode(t)
			job := opencodeJob(t, f.root, newAccount(t, f.root), freeModel)
			f.plan(t, turn{stdout: fixture(t, tc.capture), code: 1})
			got := runTurn(t, job)
			if got.Failure == nil || got.Failure.Class != tc.class {
				t.Fatalf("failure %+v, want %s", got.Failure, tc.class)
			}
			if tc.capture == "limit-no-reset" && (got.Failure.Detail == nil || !strings.Contains(*got.Failure.Detail, "Free usage limit reached.")) {
				t.Error("failure detail lost the terminal error message")
			}
			if got.Result != nil || !got.TerminalEvent {
				t.Errorf("result %v, terminal %v; want typed terminal failure and no candidate", got.Result, got.TerminalEvent)
			}
			if got.Failure.HTTPStatus == nil || *got.Failure.HTTPStatus != tc.status {
				t.Errorf("HTTPStatus %v, want %d", got.Failure.HTTPStatus, tc.status)
			}
			if tc.wantReset == "" {
				if got.Failure.ResetsAt != nil {
					t.Errorf("resets_at %q, want nil", *got.Failure.ResetsAt)
				}
			} else if got.Failure.ResetsAt == nil || string(*got.Failure.ResetsAt) != tc.wantReset {
				t.Errorf("resets_at %v, want %s", got.Failure.ResetsAt, tc.wantReset)
			}
		})
	}

	t.Run("unknown-model", func(t *testing.T) {
		f := newFakeOpencode(t)
		job := opencodeJob(t, f.root, newAccount(t, f.root), "opencode/does-not-exist")
		f.plan(t, turn{stdout: capture(t, "unknown-model"), code: 1})
		got := runTurn(t, job)
		if got.Failure == nil || got.Result != nil {
			t.Fatalf("failure %+v, result %v; want failure and no candidate", got.Failure, got.Result)
		}
		if got.Failure.Class == contract.FailureClassLimit || got.Failure.Class == contract.FailureClassAuth {
			t.Errorf("unknown model classified as %s", got.Failure.Class)
		}
		if got.SessionID != nil {
			t.Errorf("run without session confirmed %q", *got.SessionID)
		}
	})

	t.Run("truncated-stream-is-partial", func(t *testing.T) {
		f := newFakeOpencode(t)
		job := opencodeJob(t, f.root, newAccount(t, f.root), freeModel)
		f.plan(t, turn{stdout: fixture(t, "truncated")})
		got := runTurn(t, job)
		if got.TerminalEvent || !got.Usage.Partial {
			t.Errorf("truncated stream: terminal %v, partial %v; want non-terminal and partial usage",
				got.TerminalEvent, got.Usage.Partial)
		}
	})
}
