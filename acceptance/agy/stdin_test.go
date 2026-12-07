package agy_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// streamInputError is the error text agy 1.5.25 states, in a result event with status ERROR and
// exit 0, for stream input of a wrong shape (recorded on the host, task 3433).
const streamInputError = `stream input message is missing the "event" field`

// runPrompt runs one turn of job with prompt as the stage's prompt, on the host.
func runPrompt(t *testing.T, job contract.Job, prompt string) worker.InvocationResult {
	t.Helper()
	got, err := worker.HostProcess{}.Run(livewait.Context(t), worker.Invocation{
		Job: job, Runner: agycli.New(), Stdin: []byte(prompt),
		Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
	})
	must(t, err)
	return got
}

// promptOf is the prompt a turn's stdin carries, failing t unless stdin is exactly one JSON line
// (one trailing newline at most): a user event whose message content is the prompt, as a string
// or as one text part.
func promptOf(t *testing.T, stdin []byte) string {
	t.Helper()
	line := bytes.TrimSuffix(stdin, []byte("\n"))
	if len(line) == 0 || bytes.ContainsAny(line, "\r\n") || !json.Valid(line) {
		t.Fatalf("stdin %.200q, want exactly one JSON line", stdin)
	}
	var message struct {
		Event   string `json:"event"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	must(t, json.Unmarshal(line, &message))
	if message.Event != "user" {
		t.Fatalf("stdin event %q, want user", message.Event)
	}
	var text string
	if json.Unmarshal(message.Message.Content, &text) == nil {
		return text
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(message.Message.Content, &parts) != nil || len(parts) != 1 || parts[0].Type != "text" {
		t.Fatalf("message content %.200s, want the prompt as a string or one text part", message.Message.Content)
	}
	return parts[0].Text
}

// checkArgv fails t unless argv runs agy in print mode reading stream-json from stdin and
// writing it to stdout, with no flag right after a bare -p or --print (which agy would take as
// the prompt) and no prompt bytes among the arguments.
func checkArgv(t *testing.T, argv []string, prompt string) {
	t.Helper()
	if printing, _ := printMode(argv); !printing {
		t.Errorf("argv %q, want agy in print mode", argv)
	}
	for i, arg := range argv {
		if arg != "-p" && arg != "--print" {
			continue
		}
		if i+1 == len(argv) || strings.HasPrefix(argv[i+1], "-") {
			t.Errorf("argv %q: the bare %s takes the next argument as its prompt", argv, arg)
		}
	}
	for _, flag := range []string{"--input-format", "--output-format"} {
		if format, ok := option(argv, flag, ""); !ok || format != "stream-json" {
			t.Errorf("argv %q: %s %q (%v), want stream-json", argv, flag, format, ok)
		}
	}
	for _, arg := range argv {
		if strings.Contains(arg, strings.TrimSpace(prompt)) {
			t.Errorf("argument %.80q carries the prompt, which goes on stdin", arg)
		}
	}
}

// A turn's prompt reaches agy as one stream-json user message on stdin, whatever it holds:
// quotes, backslashes, newlines and tabs, non-ASCII text, a line that reads as another event,
// a leading dash, a size no argument could carry. The message carries it verbatim, and the
// argv puts no flag where agy's print flag would take it as the prompt.
func TestAgyPromptIsOneStreamJSONMessageOnStdin(t *testing.T) {
	for _, tc := range []struct{ name, prompt string }{
		{"plain", prompt},
		{"quotes-and-newlines", "Say \"done\" and 'nothing' else.\nLine two\r\nC:\\path\\n is not a newline\ttab\n"},
		{"unicode", "Привет, 世界 🚀   é́ <script>&amp;</script>\n"},
		{"reads-as-events", "{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\"}}\n{\"event\":\"user\"}\n"},
		{"leading-dash", "--output-format stream-json\n-p\n"},
		{"large", strings.Repeat("A long brief line with \"quotes\" and ünïcode.\n", 8192)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAgy(t)
			job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
			f.plan(t, succeed(t, researchBody(t)))
			got := runPrompt(t, job, tc.prompt)
			if got.Failure != nil || got.Result == nil {
				t.Fatalf("turn failure %+v, result %v; stderr %q", got.Failure, got.Result, got.Stderr)
			}
			checkArgv(t, f.argv(t, 1), tc.prompt)
			if carried := promptOf(t, []byte(f.field(t, 1, "stdin"))); carried != tc.prompt {
				t.Errorf("stdin carries %.200q, want the prompt verbatim %.200q", carried, tc.prompt)
			}
		})
	}
}

// A resumed turn feeds its prompt the same way, with --conversation naming the conversation the
// first turn confirmed; the planned command of either turn puts no flag after a bare print flag.
func TestAgyResumedTurnFeedsItsPromptOnStdin(t *testing.T) {
	f := newFakeAgy(t)
	job := agyJob(t, f.root, newAccount(t, f.root), claudeModel)
	f.plan(t, succeed(t, researchBody(t)))
	f.plan(t, succeed(t, researchBody(t)))
	if first := runPrompt(t, job, prompt); first.SessionID == nil || *first.SessionID != conversationOf(1) {
		t.Fatalf("fresh turn: failure %+v, session %v", first.Failure, first.SessionID)
	}
	plan, err := agycli.New().Turn(worker.Invocation{Job: job, Runner: agycli.New(), Stdin: []byte(prompt)})
	must(t, err)
	checkArgv(t, plan.Command()[1:], prompt)

	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: conversationOf(1)}
	next := "Continue: fix \"the\" finding.\n"
	got := runPrompt(t, job, next)
	if got.Failure != nil || got.Result == nil || got.SessionID == nil || *got.SessionID != conversationOf(1) {
		t.Fatalf("resume: failure %+v, result %v, session %v; stderr %q", got.Failure, got.Result, got.SessionID, got.Stderr)
	}
	argv := f.argv(t, 2)
	checkArgv(t, argv, next)
	if conversation, ok := option(argv, "--conversation", ""); !ok || conversation != conversationOf(1) {
		t.Errorf("resume argv %q, want --conversation %s", argv, conversationOf(1))
	}
	if carried := promptOf(t, []byte(f.field(t, 2, "stdin"))); carried != next {
		t.Errorf("resume stdin carries %q, want %q", carried, next)
	}
	plan, err = agycli.New().Turn(worker.Invocation{Job: job, Runner: agycli.New(), Stdin: []byte(next)})
	must(t, err)
	checkArgv(t, plan.Command()[1:], next)
	if !slices.Contains(plan.Command(), "--conversation") {
		t.Errorf("planned resume %q names no --conversation", plan.Command())
	}
}

// agy 1.5.25's stream of a successful print-mode turn is its result event alone: SUCCESS, the
// structured output as the candidate, the conversation it names confirmed, its usage recorded.
func TestAgyRecordedPrintStreamSucceeds(t *testing.T) {
	f := newFakeAgy(t)
	job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
	f.plan(t, turn{stdout: fixture(t, "print-stream-ok"), keep: true})
	got := runPrompt(t, job, prompt)
	if got.Failure != nil || got.Result == nil || !got.TerminalEvent {
		t.Fatalf("failure %+v, result %v, terminal %v; stderr %q", got.Failure, got.Result, got.TerminalEvent, got.Stderr)
	}
	if got.Result.Body["status"] != "done" || got.Result.RoutingKey != contract.StageOutcomeDone {
		t.Errorf("candidate %+v, want the structured output routed done", got.Result)
	}
	if got.SessionID == nil || *got.SessionID != conversationOf(1) {
		t.Errorf("session %v, want the conversation the result names", got.SessionID)
	}
	if u := got.Usage; u.InputTokens != 9120 || u.OutputTokens != 214 || u.Partial {
		t.Errorf("usage %+v, want input 9120, output 214, whole", u)
	}
}

// A result with status ERROR is a failure whatever the exit status (agy exits 0), never a
// candidate, and its error text is the failure's recorded reason: error_code holds it whole
// where it fits, and never anything outside the contract's bound.
func TestAgyErrorResultIsAFailureWithItsReason(t *testing.T) {
	for _, code := range []int{0, 1} {
		f := newFakeAgy(t)
		job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
		f.plan(t, turn{stdout: capture(t, "stream-input-error"), code: code})
		got := runPrompt(t, job, prompt)
		if got.Failure == nil || got.Result != nil || !got.TerminalEvent {
			t.Fatalf("exit %d: failure %+v, result %v, terminal %v; want a terminal failure", code, got.Failure, got.Result, got.TerminalEvent)
		}
		if class := got.Failure.Class; class == contract.FailureClassLimit || class == contract.FailureClassAuth {
			t.Errorf("exit %d: a stream input error classified %s", code, class)
		}
		if got.Failure.ErrorCode == nil || *got.Failure.ErrorCode != streamInputError {
			t.Errorf("exit %d: error_code %v, want the result's error %q", code, got.Failure.ErrorCode, streamInputError)
		}
		if got.Failure.ExitCode == nil || int(*got.Failure.ExitCode) != code {
			t.Errorf("exit code %v, want %d", got.Failure.ExitCode, code)
		}
		if got.SessionID != nil {
			t.Errorf("exit %d: a run without a conversation confirmed %q", code, *got.SessionID)
		}
	}

	for _, tc := range []struct {
		capture string
		class   contract.FailureClass
	}{
		{"quota-exhausted", contract.FailureClassLimit},
		{"keyring-locked", contract.FailureClassAuth},
		{"unknown-model", ""},
	} {
		f := newFakeAgy(t)
		job := agyJob(t, f.root, newAccount(t, f.root), geminiModel)
		f.plan(t, turn{stdout: capture(t, tc.capture)})
		got := runPrompt(t, job, prompt)
		if got.Failure == nil || got.Result != nil {
			t.Fatalf("%s at exit 0: failure %+v, result %v; want a failure", tc.capture, got.Failure, got.Result)
		}
		if tc.class != "" && got.Failure.Class != tc.class {
			t.Errorf("%s at exit 0: class %s, want %s", tc.capture, got.Failure.Class, tc.class)
		}
		if c := got.Failure.ErrorCode; c != nil && !worker.Printable(*c, 64) {
			t.Errorf("%s: error_code %q is outside the contract's printable 64 bytes", tc.capture, *c)
		}
	}
}
