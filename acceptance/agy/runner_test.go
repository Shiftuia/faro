package agy_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/runnertest"
)

// agyHook scripts the fake agy from the captures under testdata/agy for the conformance suite.
// The agy stream names no usage window and no machine-readable reset, the CLI names its own
// conversation and keeps it in its own store, and the account is a HOME directory, which yields
// no secret.
type agyHook struct{ f *fakeAgy }

func (a *agyHook) Unreported() runnertest.Gaps {
	return runnertest.Gaps{Windows: true, Reset: true, OwnSession: true, HomeCredential: true, Record: true}
}

func (a *agyHook) Script(t *testing.T, turns ...runnertest.Behaviour) {
	t.Helper()
	for _, behaviour := range turns {
		a.f.plan(t, agyTurn(t, behaviour))
	}
}

func (a *agyHook) Calls(t *testing.T) int { return a.f.calls(t) }

func (a *agyHook) TokenFile(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return newAccount(t, root).home
}

func agyTurn(t *testing.T, behaviour runnertest.Behaviour) turn {
	t.Helper()
	switch behaviour {
	case runnertest.Succeed, runnertest.Warn:
		return succeed(t, []byte(`{"status":"done"}`))
	case runnertest.Auth:
		return turn{stdout: fixture(t, "auth-required"), code: 1}
	case runnertest.Limit:
		return turn{stdout: fixture(t, "quota-exhausted"), code: 1}
	case runnertest.Malformed:
		return turn{stdout: fixture(t, "malformed-midstream"), code: 1}
	case runnertest.Truncate:
		return turn{stdout: fixture(t, "truncated")}
	case runnertest.Hang:
		first, _, _ := bytes.Cut(fixture(t, "structured-ok"), []byte("\n"))
		return turn{stdout: append(first, '\n'), action: "stall"}
	}
	t.Fatalf("unknown behaviour %q", behaviour)
	return turn{}
}

// The agy runner passes the Runner conformance suite every adapter passes (ADR 0030), on the
// shared CLI process runner.
func TestAgyCLIPassesTheRunnerSuite(t *testing.T) {
	unixOnly(t)
	runnertest.Run(t, livewait.Bound(t), func(t *testing.T) (worker.Runner, runnertest.CLI) {
		return agycli.New(), &agyHook{f: newFakeAgy(t)}
	})
}

// option is the value argv gives a flag, by its long name, its short name or --long=value.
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

// printMode reports argv runs agy in print mode, and the prompt it gives that flag, if any.
func printMode(argv []string) (bool, string) {
	for _, flag := range []string{"-p", "--print", "--prompt"} {
		if slices.Contains(argv, flag) {
			value, _ := option(argv, flag, "")
			return true, value
		}
		if value, ok := option(argv, flag, ""); ok {
			return true, value
		}
	}
	return false, ""
}

// A turn is one agy print-mode process with the stream-json protocol, the route's model and
// effort, the stage's wire schema as its JSON schema, the prompt as one stream-json user
// message on stdin, in the workspace, every tool approved: the container is the sandbox, and a
// read-only stage is held by its read-only mount. Its environment names the account's home as
// HOME, keeps the pinned binary from updating itself, and carries nothing of the host's that
// could choose another account or bill an API key.
func TestAgyTurnCommandPinsRouteAndPermission(t *testing.T) {
	for _, tc := range []struct {
		name        string
		permissions []contract.Permission
		model       string
		effort      contract.Effort
	}{
		{"ro-gemini-low", []contract.Permission{contract.PermissionRo}, geminiModel, contract.EffortLow},
		{"ro-claude-medium", []contract.Permission{contract.PermissionRo}, claudeModel, contract.EffortMedium},
		{"rw-gemini-high", []contract.Permission{contract.PermissionRw}, geminiModel, contract.EffortHigh},
		{"ro-web-claude-xhigh", []contract.Permission{contract.PermissionRo, contract.PermissionWeb}, claudeModel, contract.EffortXhigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAgy(t)
			a := newAccount(t, f.root)
			job := agyJob(t, f.root, a, tc.model)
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
			argv := f.argv(t, 1)
			if printing, _ := printMode(argv); !printing {
				t.Fatalf("argv %q, want agy in print mode (-p)", argv)
			}
			if format, ok := option(argv, "--output-format", ""); !ok || format != "stream-json" {
				t.Errorf("output format %q (%v), want stream-json", format, ok)
			}
			if !slices.Contains(argv, "--dangerously-skip-permissions") {
				t.Errorf("argv %q lacks --dangerously-skip-permissions: the container is the sandbox", argv)
			}
			for _, flag := range []string{"--sandbox", "--continue", "-c", "--conversation", "--remote-agent", "--remote-control"} {
				if _, valued := option(argv, flag, ""); slices.Contains(argv, flag) || valued {
					t.Errorf("a fresh turn's argv %q carries %s", argv, flag)
				}
			}
			if model, ok := option(argv, "--model", ""); !ok || model != tc.model {
				t.Errorf("model %q (%v), want the route's %s", model, ok, tc.model)
			}
			if effort, ok := option(argv, "--effort", ""); !ok || effort != string(tc.effort) {
				t.Errorf("effort %q (%v), want the route's %s", effort, ok, tc.effort)
			}
			if got := f.field(t, 1, "schema"); got != job.Spec.Agent.Result.Wire {
				t.Errorf("JSON schema the CLI read = %q, want the job's wire copy", got)
			}
			checkArgv(t, argv, prompt)
			if carried := promptOf(t, []byte(f.field(t, 1, "stdin"))); carried != prompt {
				t.Errorf("stdin carries %q, want the prompt %q", carried, prompt)
			}
			if cwd := f.field(t, 1, "cwd"); cwd != string(job.Paths.Workspace) {
				t.Errorf("cwd %q, want the workspace %s", cwd, job.Paths.Workspace)
			}
			if home := f.field(t, 1, "home"); home != a.home {
				t.Errorf("HOME %q, want the account's home %s", home, a.home)
			}
			if off := f.field(t, 1, "auto-update-off"); off != "true" {
				t.Errorf("AGY_CLI_DISABLE_AUTO_UPDATE = %q, want true: the pinned binary never replaces itself", off)
			}
			if present := strings.Fields(f.field(t, 1, "env-present")); len(present) > 0 {
				t.Errorf("the CLI inherited %q from the host", present)
			}
			plan, err := agycli.New().Turn(worker.Invocation{Job: job, Runner: agycli.New(), Stdin: []byte(prompt)})
			must(t, err)
			if command := plan.Command(); len(command) < 2 || command[0] != "agy" {
				t.Errorf("command %q, want agy resolved on the PATH", command)
			}
			if !slices.Contains(plan.Env(), "HOME="+a.home) {
				t.Errorf("turn env %q does not set HOME to the account's home", plan.Env())
			}
			for _, name := range plan.Inherit() {
				if name == "HOME" || !slices.Contains(worker.RuntimeEnv, name) {
					t.Errorf("the turn inherits %s, outside the shared runtime environment less HOME", name)
				}
			}
			for _, field := range slices.Concat(plan.Command(), plan.Env()) {
				if strings.Contains(field, loginCanary) || strings.Contains(field, hostKeyCanary) {
					t.Errorf("the turn carries a credential: %q", field)
				}
			}
		})
	}
}

// AC-1: a route at effort none (such as claude-sonnet-5-5 on agy) runs without --effort, a route at a supported
// effort (such as gemini-4-neon-high at high) passes --effort, and an empty effort is refused before any process starts.
func TestAgyEffortNoneOmitsFlagAndEmptyEffortIsRefused(t *testing.T) {
	f := newFakeAgy(t)
	a := newAccount(t, f.root)

	sonnet := agyJob(t, f.root, a, "claude-sonnet-5-5")
	sonnet.Spec.Agent.Route.Effort = contract.EffortNone
	f.plan(t, succeed(t, researchBody(t)))
	if got := runTurn(t, sonnet); got.Failure != nil || got.Result == nil {
		t.Fatalf("claude-sonnet-5-5 at effort none: failure %+v, result %v", got.Failure, got.Result)
	}
	argv1 := f.argv(t, 1)
	if model, ok := option(argv1, "--model", ""); !ok || model != "claude-sonnet-5-5" {
		t.Errorf("model %q (%v), want claude-sonnet-5-5", model, ok)
	}
	if eff, ok := option(argv1, "--effort", ""); ok || slices.Contains(argv1, "--effort") {
		t.Errorf("argv %q passed --effort %q for effort none", argv1, eff)
	}

	gemini := agyJob(t, f.root, a, "gemini-4-neon-high")
	gemini.Spec.Agent.Route.Effort = contract.EffortHigh
	f.plan(t, succeed(t, researchBody(t)))
	if got := runTurn(t, gemini); got.Failure != nil || got.Result == nil {
		t.Fatalf("gemini-4-neon-high at effort high: failure %+v, result %v", got.Failure, got.Result)
	}
	if eff, ok := option(f.argv(t, 2), "--effort", ""); !ok || eff != "high" {
		t.Errorf("gemini-4-neon-high effort %q (%v), want high", eff, ok)
	}

	empty := agyJob(t, f.root, a, geminiModel)
	empty.Spec.Agent.Route.Effort = ""
	in := worker.Invocation{Job: empty, Runner: agycli.New(), Stdin: []byte(prompt)}
	if _, err := agycli.New().Turn(in); !errors.Is(err, worker.ErrRefused) {
		t.Errorf("Turn with empty effort = %v, want ErrRefused", err)
	}
	if _, err := (worker.HostProcess{}).Run(livewait.Context(t), in); !errors.Is(err, worker.ErrRefused) {
		t.Errorf("Run with empty effort = %v, want ErrRefused", err)
	}
	if f.calls(t) != 2 {
		t.Errorf("%d agy processes, want only the two valid turns", f.calls(t))
	}
}

// A later attempt resumes the conversation the first one confirmed with --conversation, under
// the same pins; it never continues "the most recent" conversation.
func TestAgyResumeNamesTheConfirmedConversation(t *testing.T) {
	f := newFakeAgy(t)
	job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
	f.plan(t, succeed(t, researchBody(t)))
	f.plan(t, succeed(t, researchBody(t)))
	first := runTurn(t, job)
	if first.SessionID == nil || *first.SessionID != conversationOf(1) {
		t.Fatalf("fresh turn confirmed %v, want the CLI's own conversation %s", first.SessionID, conversationOf(1))
	}
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: conversationOf(1)}
	got := runTurn(t, job)
	if got.Failure != nil || got.SessionID == nil || *got.SessionID != conversationOf(1) || got.SessionFallback != nil {
		t.Fatalf("resume: failure %+v, session %v, fallback %v", got.Failure, got.SessionID, got.SessionFallback)
	}
	argv := f.argv(t, 2)
	if conversation, ok := option(argv, "--conversation", ""); !ok || conversation != conversationOf(1) {
		t.Fatalf("argv %q, want --conversation %s", argv, conversationOf(1))
	}
	for _, flag := range []string{"--continue", "-c"} {
		if slices.Contains(argv, flag) {
			t.Errorf("resume argv %q carries %s", argv, flag)
		}
	}
	if !slices.Contains(argv, "--dangerously-skip-permissions") {
		t.Errorf("resume argv %q lacks --dangerously-skip-permissions", argv)
	}
	if model, _ := option(argv, "--model", ""); model != geminiModel {
		t.Errorf("resume model %q, want %s", model, geminiModel)
	}
}

// Recorded agy failures are typed from the result event: an exhausted quota and a 429 are the
// limit failure routing moves on from, a missing sign-in and a locked keyring the auth failure
// of a signed-out account. agy states a failure as text alone, so one classifier reads the
// result's error; neither is a candidate, and neither names a reset the CLI never stated as data.
func TestAgyRecordedFailuresAreTyped(t *testing.T) {
	limit, auth := contract.FailureClassLimit, contract.FailureClassAuth
	for _, tc := range []struct {
		capture string
		class   contract.FailureClass
		status  int
	}{
		{"quota-exhausted", limit, 429},
		{"rate-limited-429", limit, 429},
		{"auth-required", auth, 401},
		{"keyring-locked", auth, 401},
	} {
		t.Run(tc.capture, func(t *testing.T) {
			f := newFakeAgy(t)
			job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
			f.plan(t, turn{stdout: fixture(t, tc.capture), code: 1})
			got := runTurn(t, job)
			if got.Failure == nil || got.Failure.Class != tc.class {
				t.Fatalf("failure %+v, want %s", got.Failure, tc.class)
			}
			if got.Result != nil || !got.TerminalEvent {
				t.Errorf("result %v, terminal %v: want a typed terminal failure and no candidate", got.Result, got.TerminalEvent)
			}
			if got.Failure.HTTPStatus == nil || *got.Failure.HTTPStatus != tc.status {
				t.Errorf("HTTP status %v, want %d", got.Failure.HTTPStatus, tc.status)
			}
			if got.Failure.ResetsAt != nil {
				if _, err := time.Parse(time.RFC3339Nano, string(*got.Failure.ResetsAt)); err != nil {
					t.Errorf("resets_at %q is no timestamp: %v", *got.Failure.ResetsAt, err)
				}
			}
			if len(got.Warnings) != 0 {
				t.Errorf("warnings %+v from a stream that names none", got.Warnings)
			}
			if got.SessionID == nil || *got.SessionID != conversationOf(1) {
				t.Errorf("session %v, want the conversation the stream named", got.SessionID)
			}
		})
	}
}

// An agy account has two limit pools: Gemini models, and Claude and GPT models, chosen by the
// route's model. A limit is a rejected `limit` window of the pool it hit (task 1536: the window's
// pool member), so a reader of the run and the account's quota tell an exhausted Gemini pool from
// an exhausted Claude and GPT pool on the same account; a model of neither family names no pool
// rather than a guessed one. One pool's limit is one
// failure whichever of its models hit it, and another pool's a different one, so the
// same-failure breaker never mistakes one pool for the other.
func TestAgyLimitNamesItsPool(t *testing.T) {
	signatures := map[string][]contract.SHA256{}
	for _, tc := range []struct{ model, pool string }{
		{geminiModel, "gemini"},
		{"gemini-3.8-flash-medium", "gemini"},
		{claudeModel, "3p"},
		{"gpt-oss-120b-medium", "3p"},
		{"custom-local-model", ""},
	} {
		t.Run(tc.model, func(t *testing.T) {
			f := newFakeAgy(t)
			job := agyJob(t, f.root, newAccount(t, f.root), tc.model)
			f.plan(t, turn{stdout: fixture(t, "quota-exhausted"), code: 1})
			got := runTurn(t, job)
			if got.Failure == nil || got.Failure.Class != contract.FailureClassLimit {
				t.Fatalf("failure %+v, want limit", got.Failure)
			}
			if tc.pool == "" {
				if len(got.LimitWindows) != 0 {
					t.Errorf("a model of no known family named windows %+v", got.LimitWindows)
				}
				return
			}
			if len(got.LimitWindows) != 1 {
				t.Fatalf("limit windows %+v, want exactly the %s pool", got.LimitWindows, tc.pool)
			}
			w := got.LimitWindows[0]
			if w.Pool == nil || *w.Pool != tc.pool || w.Window != "limit" || w.Status == nil || *w.Status != contract.LimitWindowStatusRejected {
				t.Errorf("window %+v, want the %s pool's limit window rejected", w, tc.pool)
			}
			if w.UsedPct != nil {
				t.Errorf("used_pct %s, but agy reports no share used", *w.UsedPct)
			}
			if w.ResetsAt != nil {
				if _, err := time.Parse(time.RFC3339Nano, string(*w.ResetsAt)); err != nil {
					t.Errorf("resets_at %q is no timestamp: %v", *w.ResetsAt, err)
				}
			}
			signatures[tc.pool] = append(signatures[tc.pool], got.Failure.Signature)
		})
	}
	gemini, other := signatures["gemini"], signatures["3p"]
	if len(gemini) != 2 || len(other) != 2 {
		t.Fatalf("signatures %v, want two per pool", signatures)
	}
	if gemini[0] != gemini[1] || other[0] != other[1] {
		t.Errorf("one pool's limit signed differently by model: %v", signatures)
	}
	if gemini[0] == other[0] {
		t.Errorf("both pools' limits signed %s", gemini[0])
	}
}

// A run that fails before any conversation (an unknown model, as the publisher's own example
// records it) is a failure without a session and is neither a limit nor a signed-out account.
// A stream whose result names another conversation than the one it started is never a success.
func TestAgyBrokenRunsAreNoSuccess(t *testing.T) {
	f := newFakeAgy(t)
	job := agyJob(t, f.root, newAccount(t, f.root), "does-not-exist-model")
	f.plan(t, turn{stdout: capture(t, "unknown-model"), code: 1})
	got := runTurn(t, job)
	if got.Failure == nil || got.Result != nil {
		t.Fatalf("unknown model: failure %+v, result %v; want a failure and no candidate", got.Failure, got.Result)
	}
	if got.Failure.Class == contract.FailureClassLimit || got.Failure.Class == contract.FailureClassAuth {
		t.Errorf("unknown model classified %s", got.Failure.Class)
	}
	if got.SessionID != nil {
		t.Errorf("a run without a conversation confirmed %q", *got.SessionID)
	}

	g := newFakeAgy(t)
	job = agyJob(t, g.root, newAccount(t, g.root), geminiModel)
	lines := bytes.Split(withResult(t, capture(t, "structured-ok"), researchBody(t)), []byte("\n"))
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte(`{"event":"result"`)) {
			lines[i] = bytes.ReplaceAll(line, []byte(fixtureConversation), []byte("__FARO_CONVERSATION__"))
		}
	}
	g.plan(t, turn{stdout: bytes.Join(lines, []byte("\n"))})
	crossed := runTurn(t, job)
	if crossed.Result != nil || crossed.Failure == nil || crossed.Failure.Class != contract.FailureClassProtocolError {
		t.Errorf("crossed conversations: result %v, failure %+v; want a protocol error", crossed.Result, crossed.Failure)
	}
}

// A turn's tokens are the result event's usage: input, cache reads apart from it (the
// publisher's captures count total_tokens as input plus output, and a resumed step reads more
// cached tokens than its input), output with its thinking tokens as reasoning; a subscription
// turn's cost is unknown, so it is null, never 0.
func TestAgyUsageIsRecordedAndCostIsUnknown(t *testing.T) {
	f := newFakeAgy(t)
	job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
	f.plan(t, succeed(t, researchBody(t)))
	got := runTurn(t, job)
	if got.Failure != nil || got.Result == nil {
		t.Fatalf("failure %+v, result %v", got.Failure, got.Result)
	}
	u := got.Usage
	// structured-ok's result: input_tokens 10418, cache_read_tokens 8113, output_tokens 589,
	// thinking_tokens 551.
	if u.InputTokens != 10418 || u.CacheReadTokens != 8113 || u.OutputTokens != 589 || u.CacheWriteTokens != 0 || u.Partial {
		t.Errorf("usage %+v, want input 10418, cache read 8113, output 589, cache write 0, whole", u)
	}
	if u.ReasoningTokens == nil || *u.ReasoningTokens != 551 {
		t.Errorf("reasoning tokens %v, want 551", u.ReasoningTokens)
	}
	if u.CostUSD != nil || got.ReportedTotalCostUSD != nil {
		t.Errorf("cost %v, reported total %v: an unknown subscription cost must be null", u.CostUSD, got.ReportedTotalCostUSD)
	}
}

// The result event's structured output is the stage's result, routed by its status. A
// successful run without structured output is no candidate and no failure: the worker's own
// check and repair decide, as for any turn that ended without a structured result.
func TestAgyStructuredOutputIsTheCandidate(t *testing.T) {
	f := newFakeAgy(t)
	job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
	f.plan(t, succeed(t, researchBody(t)))
	f.plan(t, turn{stdout: fixture(t, "plain-ok")})
	got := runTurn(t, job)
	if got.Result == nil || got.Result.Schema != job.Spec.Agent.Result.ID || got.Result.RoutingKey != contract.StageOutcomeDone {
		t.Fatalf("candidate %+v, want the research result routed done", got.Result)
	}
	if got.Result.Body["status"] != "done" || !got.TerminalEvent || got.Failure != nil {
		t.Errorf("body %v, terminal %v, failure %+v", got.Result.Body, got.TerminalEvent, got.Failure)
	}
	plain := runTurn(t, job)
	if plain.Result != nil || plain.Failure != nil || !plain.TerminalEvent {
		t.Errorf("plain response: result %v, failure %+v, terminal %v; want neither, after a terminal event",
			plain.Result, plain.Failure, plain.TerminalEvent)
	}
}
