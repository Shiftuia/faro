package agy_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Task 61024: agy ends a failed turn with a result event whose finished_reason is "error" and
// which carries no error text, exits 3 and states the failure as one `AGY_ERROR: {json}` line on
// stderr. The adapter reads that line from the run's own stderr and types the failure from it.

// agyErrorExit is the exit status agy gives a turn ended by an agent or model API failure.
const agyErrorExit = 3

// thirdPartyReset is the span agy's captured third-party limit states ("Resets in 4h34m55s.").
const thirdPartyReset = 4*time.Hour + 34*time.Minute + 55*time.Second

// stderrCapture is the stderr recorded alongside a capture under testdata/agy.
func stderrCapture(t *testing.T, name string) []byte {
	t.Helper()
	return read(t, filepath.Join("..", "..", "testdata", "agy", name+".stderr"))
}

// errorTurn is a failed agy turn: the capture's stdout, stderr as given, and agy's error exit.
func errorTurn(t *testing.T, name string, stderr []byte) turn {
	t.Helper()
	return turn{stdout: fixture(t, name), stderr: stderr, code: agyErrorExit}
}

// runErrorTurn runs one turn on model replaying p and returns it.
func runErrorTurn(t *testing.T, model string, p turn) worker.InvocationResult {
	t.Helper()
	f := newFakeAgy(t)
	f.plan(t, p)
	return runTurn(t, agyJob(t, f.root, newAccount(t, f.root), model))
}

// bareProtocolSignature is the signature of a protocol error agy explained nowhere: the error
// result with nothing on stderr.
func bareProtocolSignature(t *testing.T) contract.SHA256 {
	t.Helper()
	got := runErrorTurn(t, claudeModel, errorTurn(t, "agy-error-3p-limit", nil))
	if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError {
		t.Fatalf("an error result with no stderr: failure %+v, want protocol_error", got.Failure)
	}
	return got.Failure.Signature
}

// assertThirdPartyLimit checks got is the captured 429 as a limit on pool, reset by the stated
// span from the turn's end, which lies between before and after.
func assertThirdPartyLimit(t *testing.T, got worker.InvocationResult, pool string, before, after time.Time) {
	t.Helper()
	if got.Result != nil || got.Failure == nil || got.Failure.Class != contract.FailureClassLimit {
		t.Fatalf("result %v, failure %+v; want a limit failure and no candidate", got.Result, got.Failure)
	}
	if got.Failure.HTTPStatus == nil || *got.Failure.HTTPStatus != 429 {
		t.Errorf("http_status %v, want 429", got.Failure.HTTPStatus)
	}
	if got.Failure.ExitCode == nil || *got.Failure.ExitCode != agyErrorExit {
		t.Errorf("exit code %v, want %d", got.Failure.ExitCode, agyErrorExit)
	}
	if got.Failure.ResetsAt == nil {
		t.Fatal("no resets_at from \"Resets in 4h34m55s.\"")
	}
	at, err := time.Parse(time.RFC3339Nano, string(*got.Failure.ResetsAt))
	if err != nil {
		t.Fatalf("resets_at %q is no timestamp: %v", *got.Failure.ResetsAt, err)
	}
	if earliest, latest := before.Add(thirdPartyReset-time.Second), after.Add(thirdPartyReset+time.Second); at.Before(earliest) || at.After(latest) {
		t.Errorf("resets_at %s, want %s after the turn's end (between %s and %s)", at, thirdPartyReset, earliest, latest)
	}
	if len(got.LimitWindows) != 1 {
		t.Fatalf("limit windows %+v, want the %s pool's", got.LimitWindows, pool)
	}
	w := got.LimitWindows[0]
	if w.Pool == nil || *w.Pool != pool || w.Window != "limit" || w.Status == nil || *w.Status != contract.LimitWindowStatusRejected {
		t.Errorf("window %+v, want the %s pool's limit window rejected", w, pool)
	}
	if w.ResetsAt == nil || *w.ResetsAt != *got.Failure.ResetsAt {
		t.Errorf("the pool's window resets at %v, want the failure's %s", w.ResetsAt, *got.Failure.ResetsAt)
	}
}

// AC-1 (task 61024): an error result without error text whose stderr carries agy's 429
// AGY_ERROR is a limit on the pool of the run's model (claude and gpt the 3p pool, gemini its
// own), reset when the line says, so routing moves on to the next candidate.
func TestAgyErrorOnStderrTypesAThirdPartyLimit(t *testing.T) {
	for _, tc := range []struct{ model, pool string }{
		{claudeModel, "3p"},
		{"claude-sonnet-5-5", "3p"},
		{"gpt-oss-120b-medium", "3p"},
		{geminiModel, "gemini"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			before := time.Now()
			got := runErrorTurn(t, tc.model, errorTurn(t, "agy-error-3p-limit", stderrCapture(t, "agy-error-3p-limit")))
			after := time.Now()
			assertThirdPartyLimit(t, got, tc.pool, before, after)
			if !bytes.Contains(got.Stderr, []byte("AGY_ERROR: ")) {
				t.Errorf("the run's stderr %q lost agy's error line", got.Stderr)
			}
		})
	}
}

// AC-1, AC-3 (task 61024): the line is read from the stderr the run keeps, its last AGY_ERROR
// line deciding, however much agy logged before it; the kept stderr is whole.
func TestAgyErrorIsTheLastLineOfTheRunsOwnStderr(t *testing.T) {
	var stderr bytes.Buffer
	stderr.Write(stderrCapture(t, "agy-error-not-found"))
	for stderr.Len() < 1<<20 {
		stderr.WriteString("[agy] fixture log line before the turn's last error, padding the stream past any small bound\n")
	}
	stderr.Write(stderrCapture(t, "agy-error-3p-limit"))
	stderr.WriteString("[agy] fixture log line after the error\n")

	f := newFakeAgy(t)
	f.plan(t, errorTurn(t, "agy-error-3p-limit", stderr.Bytes()))
	job := agyJob(t, f.root, newAccount(t, f.root), claudeModel)
	kept := filepath.Join(string(job.Paths.RunDir), "inv-1.stderr")
	file, err := os.Create(kept)
	must(t, err)
	defer func() { _ = file.Close() }()
	before := time.Now()
	got, err := worker.HostProcess{}.Run(livewait.Context(t), worker.Invocation{
		Job: job, Runner: agycli.New(), Stdin: []byte(prompt), Stderr: file,
		Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
	})
	after := time.Now()
	must(t, err)
	assertThirdPartyLimit(t, got, "3p", before, after)
	if on := read(t, kept); !bytes.Equal(on, stderr.Bytes()) {
		t.Errorf("the run's stderr file holds %d bytes, want agy's %d whole", len(on), stderr.Len())
	}
}

// AC-2 (task 61024): a non-retryable AGY_ERROR (404 NOT_FOUND) is no limit or sign-in failure
// and no unexplained protocol error: its error_code names agy's status, and its signature is
// not the one every unexplained protocol error shares.
func TestAgyNonRetryableErrorNamesItsStatus(t *testing.T) {
	bare := bareProtocolSignature(t)
	got := runErrorTurn(t, geminiModel, errorTurn(t, "agy-error-not-found", stderrCapture(t, "agy-error-not-found")))
	if got.Result != nil || got.Failure == nil {
		t.Fatalf("result %v, failure %+v; want a failure and no candidate", got.Result, got.Failure)
	}
	if got.Failure.Class == contract.FailureClassLimit || got.Failure.Class == contract.FailureClassAuth {
		t.Errorf("404 NOT_FOUND classified %s", got.Failure.Class)
	}
	if len(got.LimitWindows) != 0 {
		t.Errorf("404 NOT_FOUND named limit windows %+v", got.LimitWindows)
	}
	if got.Failure.ErrorCode == nil || !strings.Contains(*got.Failure.ErrorCode, "NOT_FOUND") {
		t.Errorf("error_code %v, want agy's status NOT_FOUND named", got.Failure.ErrorCode)
	}
	if got.Failure.Signature == bare {
		t.Errorf("404 NOT_FOUND signed %s, the signature of every unexplained protocol error", bare)
	}
}

// AC-3 (task 61024): with no AGY_ERROR line agy explained nothing, so the error result stays
// today's protocol error, however stderr reads: a truncated or non-object line, the prefix
// alone, or limit words outside the line.
func TestAgyErrorResultWithoutAReadableLineStaysAProtocolError(t *testing.T) {
	bare := bareProtocolSignature(t)
	line := strings.TrimSuffix(string(stderrCapture(t, "agy-error-3p-limit")), "\n")
	for name, stderr := range map[string]string{
		"truncated":  line[:len(line)/2] + "\n",
		"not-object": "AGY_ERROR: RESOURCE_EXHAUSTED (code 429): quota reached. Resets in 4h34m55s.\n",
		"prefix":     "AGY_ERROR: \n",
		"absent":     "[agy] 429 RESOURCE_EXHAUSTED: rate limit, quota reached. Resets in 4h34m55s.\n",
		"empty":      "",
	} {
		t.Run(name, func(t *testing.T) {
			got := runErrorTurn(t, claudeModel, errorTurn(t, "agy-error-3p-limit", []byte(stderr)))
			if got.Result != nil || got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError {
				t.Fatalf("result %v, failure %+v; want a protocol error", got.Result, got.Failure)
			}
			if len(got.LimitWindows) != 0 || got.Failure.ResetsAt != nil || got.Failure.HTTPStatus != nil {
				t.Errorf("windows %+v, resets_at %v, http_status %v from a stderr agy typed nothing on",
					got.LimitWindows, got.Failure.ResetsAt, got.Failure.HTTPStatus)
			}
			if got.Failure.Signature != bare {
				t.Errorf("signature %s, want the unexplained protocol error's %s", got.Failure.Signature, bare)
			}
		})
	}
}

// AC-1 (task 61024): stderr explains only a turn that failed; a successful result stays the
// candidate whatever agy warned on stderr (a multi-turn stream warns and continues).
func TestAgyErrorLineNeverOverridesASuccess(t *testing.T) {
	p := succeed(t, researchBody(t))
	p.stderr = stderrCapture(t, "agy-error-3p-limit")
	got := runErrorTurn(t, claudeModel, p)
	if got.Failure != nil || got.Result == nil {
		t.Fatalf("failure %+v, result %v; want the success's candidate", got.Failure, got.Result)
	}
	if len(got.LimitWindows) != 0 {
		t.Errorf("a successful turn named limit windows %+v", got.LimitWindows)
	}
}
