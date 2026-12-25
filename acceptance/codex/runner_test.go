package codex_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/codexcli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/runnertest"
)

// codexHook scripts the fake codex from the captures under testdata/codex for the conformance
// suite. The Codex event stream names no usage window and warns of none (its rate limits are
// rollout snapshots, rollout_limits_test.go), a limit names no machine-readable reset, the CLI
// names its own thread, and the account's credential is its CODEX_HOME, which yields no secret.
type codexHook struct{ f *fakeCodex }

func (c *codexHook) Unreported() runnertest.Gaps {
	return runnertest.Gaps{Windows: true, Reset: true, OwnSession: true, HomeCredential: true}
}

func (c *codexHook) Script(t *testing.T, turns ...runnertest.Behaviour) {
	t.Helper()
	for _, behaviour := range turns {
		c.f.plan(t, codexTurn(t, behaviour))
	}
}

func (c *codexHook) Calls(t *testing.T) int { return c.f.calls(t) }

func (c *codexHook) TokenFile(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return newAccount(t, root).auth
}

func codexTurn(t *testing.T, behaviour runnertest.Behaviour) turn {
	t.Helper()
	switch behaviour {
	case runnertest.Succeed, runnertest.Warn:
		return succeed(t, []byte(`{"status":"done"}`))
	case runnertest.Auth:
		return turn{stdout: fixture(t, "auth-401"), code: 1}
	case runnertest.Limit:
		return turn{stdout: fixture(t, "usage-limit"), code: 1}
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

// AC-1: the Codex runner passes the Runner conformance suite every adapter passes (ADR 0030).
func TestCodexCLIPassesTheRunnerSuite(t *testing.T) {
	unixOnly(t)
	runnertest.Run(t, livewait.Bound(t), func(t *testing.T) (worker.Runner, runnertest.CLI) {
		return codexcli.New(), &codexHook{f: newFakeCodex(t)}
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

// configs are the values of every -c/--config override in argv.
func configs(argv []string) []string {
	var out []string
	for i, arg := range argv {
		if (arg == "-c" || arg == "--config") && i+1 < len(argv) {
			out = append(out, argv[i+1])
		}
		if value, ok := strings.CutPrefix(arg, "--config="); ok {
			out = append(out, value)
		}
	}
	return out
}

// AC-1: a turn is one non-interactive `codex exec` with JSON events, the route's model and
// reasoning effort, the stage's wire schema as its output schema, the prompt on stdin or as its
// argument, in the workspace, and without Codex's own sandbox or approvals for every permission:
// the container is the sandbox, and a read-only stage is held by its read-only mount. Its
// environment points CODEX_HOME at the account's home and carries nothing of the host's that
// could choose another account.
func TestCodexTurnCommandPinsRouteAndPermission(t *testing.T) {
	for _, tc := range []struct {
		name        string
		permissions []contract.Permission
		effort      contract.Effort
	}{
		{"ro-low", []contract.Permission{contract.PermissionRo}, contract.EffortLow},
		{"ro-medium", []contract.Permission{contract.PermissionRo}, contract.EffortMedium},
		{"rw-high", []contract.Permission{contract.PermissionRw}, contract.EffortHigh},
		{"ro-web-xhigh", []contract.Permission{contract.PermissionRo, contract.PermissionWeb}, contract.EffortXhigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCodex(t)
			a := newAccount(t, f.root)
			job := codexJob(t, f.root, a)
			job.Spec.Agent.Permissions = tc.permissions
			if slices.Contains(tc.permissions, contract.PermissionRw) {
				job.WorkspaceKind = contract.WorkspaceKindRwMain
			}
			job.Spec.Agent.Route.Effort, job.Spec.Agent.Route.Model = tc.effort, "gpt-5.2-codex"
			f.plan(t, succeed(t, researchBody(t)))
			got := runTurn(t, job)
			if got.Failure != nil || got.Result == nil {
				t.Fatalf("turn failure %+v, result %v", got.Failure, got.Result)
			}
			argv := f.argv(t, 1)
			if len(argv) == 0 || argv[0] != "exec" {
				t.Fatalf("arguments %q, want codex exec", argv)
			}
			if slices.Contains(argv, "resume") {
				t.Errorf("a fresh turn resumes: %q", argv)
			}
			for _, flag := range []string{"--json", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check"} {
				if !slices.Contains(argv, flag) {
					t.Errorf("argv %q lacks %s", argv, flag)
				}
			}
			for _, flag := range []string{"--sandbox", "-s", "--full-auto", "--ask-for-approval", "-a", "--oss"} {
				if slices.Contains(argv, flag) {
					t.Errorf("argv %q carries %s: the container is the sandbox", argv, flag)
				}
			}
			if model, ok := option(argv, "--model", "-m"); !ok || model != "gpt-5.2-codex" {
				t.Errorf("model %q (%v), want the route's", model, ok)
			}
			effort := "model_reasoning_effort=" + string(tc.effort)
			quoted := "model_reasoning_effort=\"" + string(tc.effort) + "\""
			if c := configs(argv); !slices.Contains(c, effort) && !slices.Contains(c, quoted) {
				t.Errorf("config overrides %q, want %s", c, effort)
			}
			schema, ok := option(argv, "--output-schema", "")
			if !ok || schema == "" {
				t.Fatalf("argv %q names no --output-schema", argv)
			}
			if got := f.field(t, 1, "schema"); got != job.Spec.Agent.Result.Wire {
				t.Errorf("output schema the CLI read = %q, want the job's wire copy", got)
			}
			if stdin := f.field(t, 1, "stdin"); stdin != prompt && argv[len(argv)-1] != prompt {
				t.Errorf("prompt reached neither stdin (%q) nor the last argument (%q)", stdin, argv[len(argv)-1])
			}
			if cwd := f.field(t, 1, "cwd"); cwd != string(job.Paths.Workspace) {
				t.Errorf("cwd %q, want the workspace %s", cwd, job.Paths.Workspace)
			}
			if home := f.field(t, 1, "codex-home"); home != a.home {
				t.Errorf("CODEX_HOME %q, want the account's home %s", home, a.home)
			}
			if present := strings.Fields(f.field(t, 1, "env-present")); len(present) > 0 {
				t.Errorf("the CLI inherited %q from the host", present)
			}
			plan, err := codexcli.New().Turn(worker.Invocation{Job: job, Runner: codexcli.New(), Stdin: []byte(prompt)})
			must(t, err)
			if command := plan.Command(); len(command) < 2 || command[0] != "codex" || command[1] != "exec" {
				t.Errorf("command %q, want codex exec resolved on the PATH", command)
			}
			if !slices.Contains(plan.Env(), "CODEX_HOME="+a.home) {
				t.Errorf("turn env %q does not set CODEX_HOME to the account's home", plan.Env())
			}
			for _, name := range []string{"CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_BASE_URL"} {
				if slices.Contains(plan.Inherit(), name) {
					t.Errorf("the turn inherits %s from the host", name)
				}
			}
			for _, field := range slices.Concat(plan.Command(), plan.Env()) {
				if strings.Contains(field, accessCanary) || strings.Contains(field, refreshCanary) {
					t.Errorf("the turn carries a login token: %q", field)
				}
			}
		})
	}
}

// AC-1: a later attempt resumes the thread the first one confirmed, with the same pins.
func TestCodexResumeNamesTheConfirmedThread(t *testing.T) {
	f := newFakeCodex(t)
	job := codexJob(t, f.root, newAccount(t, f.root))
	f.plan(t, succeed(t, researchBody(t)))
	f.plan(t, succeed(t, researchBody(t)))
	first := runTurn(t, job)
	if first.SessionID == nil || *first.SessionID != threadOf(1) {
		t.Fatalf("fresh turn confirmed %v, want the CLI's own thread %s", first.SessionID, threadOf(1))
	}
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: threadOf(1)}
	got := runTurn(t, job)
	if got.Failure != nil || got.SessionID == nil || *got.SessionID != threadOf(1) || got.SessionFallback != nil {
		t.Fatalf("resume: failure %+v, session %v, fallback %v", got.Failure, got.SessionID, got.SessionFallback)
	}
	argv := f.argv(t, 2)
	at := slices.Index(argv, "resume")
	if at < 1 || argv[0] != "exec" || at+1 >= len(argv) || argv[at+1] != threadOf(1) {
		t.Fatalf("argv %q, want exec ... resume %s", argv, threadOf(1))
	}
	for _, flag := range []string{"--json", "--dangerously-bypass-approvals-and-sandbox"} {
		if !slices.Contains(argv, flag) {
			t.Errorf("resume argv %q lacks %s", argv, flag)
		}
	}
}

// AC-2: recorded Codex failures are typed. A usage limit, a 429 and an exhausted quota are the
// limit failure routing moves on from, an expired or refused login the auth failure; neither is
// a candidate, and neither names a usage window the CLI never reported.
func TestCodexRecordedFailuresAreTyped(t *testing.T) {
	limit, auth := contract.FailureClassLimit, contract.FailureClassAuth
	for _, tc := range []struct {
		capture string
		class   contract.FailureClass
		status  int // 0: not pinned
	}{
		{"usage-limit", limit, 429},
		{"rate-limit-429", limit, 429},
		{"quota-exceeded", limit, 0},
		{"auth-401", auth, 401},
		{"auth-refresh-expired", auth, 0},
	} {
		t.Run(tc.capture, func(t *testing.T) {
			f := newFakeCodex(t)
			job := codexJob(t, f.root, newAccount(t, f.root))
			f.plan(t, turn{stdout: fixture(t, tc.capture), code: 1})
			got := runTurn(t, job)
			if got.Failure == nil || got.Failure.Class != tc.class {
				t.Fatalf("failure %+v, want %s", got.Failure, tc.class)
			}
			if tc.capture == "usage-limit" && (got.Failure.Detail == nil || !strings.Contains(*got.Failure.Detail, "You've hit your usage limit.")) {
				t.Error("failure detail lost the terminal error message")
			}
			if got.Result != nil || !got.TerminalEvent {
				t.Errorf("result %v, terminal %v: want a typed terminal failure and no candidate", got.Result, got.TerminalEvent)
			}
			if tc.status != 0 && (got.Failure.HTTPStatus == nil || *got.Failure.HTTPStatus != tc.status) {
				t.Errorf("HTTP status %v, want %d", got.Failure.HTTPStatus, tc.status)
			}
			if got.Failure.ResetsAt != nil {
				if _, err := time.Parse(time.RFC3339Nano, string(*got.Failure.ResetsAt)); err != nil {
					t.Errorf("resets_at %q is no timestamp: %v", *got.Failure.ResetsAt, err)
				}
			}
			if len(got.LimitWindows) != 0 || len(got.Warnings) != 0 {
				t.Errorf("windows %+v, warnings %+v from a stream that names none", got.LimitWindows, got.Warnings)
			}
			if got.SessionID == nil || *got.SessionID != threadOf(1) {
				t.Errorf("session %v, want the thread the stream named", got.SessionID)
			}
		})
	}
}

// AC-3: a turn's tokens are recorded from its turn.completed usage, cached input apart from the
// rest; a subscription turn's cost is unknown, so it is null, never 0.
func TestCodexUsageIsRecordedAndCostIsUnknown(t *testing.T) {
	f := newFakeCodex(t)
	job := codexJob(t, f.root, newAccount(t, f.root))
	f.plan(t, succeed(t, researchBody(t)))
	got := runTurn(t, job)
	if got.Failure != nil || got.Result == nil {
		t.Fatalf("failure %+v, result %v", got.Failure, got.Result)
	}
	u := got.Usage
	// structured-ok: input_tokens 24763 of which cached_input_tokens 24448, output_tokens 122.
	if u.InputTokens != 24763-24448 || u.CacheReadTokens != 24448 || u.OutputTokens != 122 || u.CacheWriteTokens != 0 || u.Partial {
		t.Errorf("usage %+v, want input 315, cache read 24448, output 122, cache write 0, whole", u)
	}
	if u.CostUSD != nil || got.ReportedTotalCostUSD != nil {
		t.Errorf("cost %v, reported total %v: an unknown subscription cost must be null", u.CostUSD, got.ReportedTotalCostUSD)
	}
}

// AC-1: the final agent message is the stage's result: the research body routed by its status.
// A final message that is no JSON object is no candidate and no failure: the worker's own check
// and repair decide, as for any turn that ended without a structured result.
func TestCodexFinalMessageIsTheCandidate(t *testing.T) {
	f := newFakeCodex(t)
	job := codexJob(t, f.root, newAccount(t, f.root))
	f.plan(t, succeed(t, researchBody(t)))
	f.plan(t, turn{stdout: fixture(t, "plain-message-ok"), lastMessage: []byte("I reviewed the change and found nothing to report.")})
	got := runTurn(t, job)
	if got.Result == nil || got.Result.Schema != job.Spec.Agent.Result.ID || got.Result.RoutingKey != contract.StageOutcomeDone {
		t.Fatalf("candidate %+v, want the research result routed done", got.Result)
	}
	if got.Result.Body["status"] != "done" || !got.TerminalEvent || got.Failure != nil {
		t.Errorf("body %v, terminal %v, failure %+v", got.Result.Body, got.TerminalEvent, got.Failure)
	}
	plain := runTurn(t, job)
	if plain.Result != nil || plain.Failure != nil || !plain.TerminalEvent {
		t.Errorf("plain message: result %v, failure %+v, terminal %v; want neither, after a terminal event",
			plain.Result, plain.Failure, plain.TerminalEvent)
	}
}

// AC-3: the transcript is the thread's own rollout under the account's CODEX_HOME, never a copy:
// its path, digest, size and the bytes this turn appended; a re-read trusts only that thread's
// rollout, as a regular file.
func TestCodexTranscriptIsTheThreadsRollout(t *testing.T) {
	f := newFakeCodex(t)
	a := newAccount(t, f.root)
	job := codexJob(t, f.root, a)
	f.plan(t, succeed(t, researchBody(t)))
	got := runTurn(t, job)
	ref := got.Transcript
	if ref == nil {
		t.Fatal("a confirmed thread left no transcript")
	}
	path := string(ref.Path)
	if !strings.HasPrefix(path, filepath.Join(a.home, "sessions")+string(filepath.Separator)) ||
		!strings.HasSuffix(filepath.Base(path), "-"+threadOf(1)+".jsonl") {
		t.Fatalf("transcript %s, want the thread's rollout under %s/sessions", path, a.home)
	}
	raw := read(t, path)
	sum := sha256.Sum256(raw)
	if string(ref.SHA256) != hex.EncodeToString(sum[:]) || ref.Bytes != len(raw) || ref.OffsetStart != 0 || ref.OffsetEnd != len(raw) {
		t.Errorf("ref %+v, want the whole fresh rollout of %d bytes", ref, len(raw))
	}
	runner := codexcli.New()
	if again := runner.Transcript(job, *ref, threadOf(1)); again == nil || *again != *ref {
		t.Errorf("re-read = %+v, want %+v", again, ref)
	}
	if other := runner.Transcript(job, *ref, threadOf(2)); other != nil {
		t.Errorf("another thread's read was trusted: %+v", other)
	}
	outside := filepath.Join(f.root, "outside.jsonl")
	write(t, outside, raw)
	must(t, os.Remove(path))
	must(t, os.Symlink(outside, path))
	if swapped := runner.Transcript(job, *ref, threadOf(1)); swapped != nil {
		t.Errorf("a rollout swapped for a symlink was trusted: %+v", swapped)
	}
}

// AC-2: the account's credential is its CODEX_HOME's auth.json, named by token_file: checked
// (owner-only, a regular file, a ChatGPT login) and never read into a secret, since Codex reads
// and refreshes it in place. An error never names a token.
func TestCodexAccountLoginIsCheckedNeverHandedOver(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	runner := codexcli.New()
	a := newAccount(t, root)
	secrets, err := runner.Secrets(a.auth)
	if err != nil || len(secrets) != 0 {
		t.Fatalf("Secrets(valid login) = %d secrets, %v; want none and no error", len(secrets), err)
	}
	for _, tc := range []struct {
		name    string
		corrupt func(t *testing.T) string
	}{
		{"group-readable", func(t *testing.T) string {
			b := newAccount(t, filepath.Join(root, "g"))
			must(t, os.Chmod(b.auth, 0o640))
			return b.auth
		}},
		{"symlink", func(t *testing.T) string {
			link := filepath.Join(root, "s", "codex-home", "auth.json")
			must(t, os.MkdirAll(filepath.Dir(link), 0o700))
			must(t, os.Symlink(a.auth, link))
			return link
		}},
		{"not-a-login", func(t *testing.T) string {
			b := newAccount(t, filepath.Join(root, "n"))
			write(t, b.auth, []byte("CODEX_TOKEN="+accessCanary+"\n"))
			return b.auth
		}},
		{"not-auth-json", func(t *testing.T) string {
			b := newAccount(t, filepath.Join(root, "o"))
			other := filepath.Join(b.home, "login.json")
			write(t, other, b.login)
			return other
		}},
		{"missing", func(t *testing.T) string { return filepath.Join(root, "absent", "auth.json") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.Secrets(tc.corrupt(t))
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), accessCanary) || strings.Contains(err.Error(), refreshCanary) {
				t.Errorf("error names a token: %v", err)
			}
		})
	}
}

// AC-1: a codex route at effort none omits -c model_reasoning_effort=..., and an empty effort is refused before any
// process starts.
func TestCodexEffortNoneOmitsReasoningEffort(t *testing.T) {
	f := newFakeCodex(t)
	a := newAccount(t, f.root)
	job := codexJob(t, f.root, a)
	job.Spec.Agent.Route.Model = "gpt-5.2-codex"
	job.Spec.Agent.Route.Effort = contract.EffortNone
	f.plan(t, succeed(t, researchBody(t)))
	if got := runTurn(t, job); got.Failure != nil || got.Result == nil {
		t.Fatalf("effort none: failure %+v, result %v", got.Failure, got.Result)
	}
	for _, kv := range configs(f.argv(t, 1)) {
		if strings.HasPrefix(kv, "model_reasoning_effort=") {
			t.Errorf("argv passed %q for effort none", kv)
		}
	}

	empty := codexJob(t, f.root, a)
	empty.Spec.Agent.Route.Effort = ""
	if _, err := codexcli.New().Turn(worker.Invocation{Job: empty, Runner: codexcli.New(), Stdin: []byte(prompt)}); !errors.Is(err, worker.ErrRefused) {
		t.Errorf("Turn with empty effort = %v, want ErrRefused", err)
	}
}
