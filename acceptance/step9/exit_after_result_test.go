package step9_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// afterBackground is the derived capture of a process whose turn ended in a successful result with an accepted
// StructuredOutput, then went on with a second turn of the same session that ended in another successful result
// carrying StructuredOutput, the shape live tasks #2433 and #3157 left before the CLI exited 1 with an empty stderr.
const afterBackground = "result-after-background-exit-1"

// A process whose last result of this session is a success carrying structured output succeeds with that output,
// whatever status the process exits with and whatever earlier results of the session said; a nonzero status is
// logged as a warning naming it, and a clean exit logs none.
func TestClaudeLastSuccessfulResultDecidesWhateverTheExitStatus(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		raw := forSession(fixture(t, afterBackground), "a1")
		for _, code := range []int{1, 0} {
			t.Run("exit-"+strconv.Itoa(code), func(t *testing.T) {
				f := fakeClaude(t, replay{stdout: raw, code: code})
				logs := captureLog(t)
				got, err := bind().run(f.testContext(t), invocation(t, f))
				must(t, err)
				f.count(t, 1)
				if got.Failure != nil || got.Result == nil {
					t.Fatalf("a last successful result with structured output, exit %d: failure %+v, candidate %t; want the candidate",
						code, got.Failure, got.Result != nil)
				}
				eq(t, "exit code", got.ExitCode, code)
				eq(t, "terminal result event", got.TerminalEvent, true)
				assertSession(t, "last successful result", got.SessionID, initialSession)
				eq(t, "candidate is the last result's structured output",
					string(encode(t, got.Result.Body)), string(lastStructuredOutput(t, raw)))
				eq(t, "exit-status warnings", logs.exitWarnings(code), min(code, 1))
			})
		}
	})
}

// End to end: the worker harvests the live shape as done from the last result's output, with no repair turn, and the
// invocation keeps the CLI's exit status 1. The earlier result's output does not fit the research schema, so a run
// decided by it could not end succeeded.
func TestClaudeExitOneAfterASuccessfulResultIsHarvestedDone(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		raw := changeLastResult(t, forSession(fixture(t, afterBackground), "a1"), func(event map[string]json.RawMessage) {
			event["structured_output"] = shipped.ResearchDone[json.RawMessage](t)
		})
		f := fakeClaude(t, replay{stdout: raw, code: 1})
		cmd, job := jobFixture(t, f, 1)
		logs := captureLog(t)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, "")
		f.count(t, 1)
		eq(t, "invocations", len(state.end.Invocations), 1)
		exit := state.end.Invocations[0].ExitCode
		eq(t, "invocation exit code recorded", exit != nil && *exit == 1, true)
		eq(t, "exit status logged as a warning", logs.exitWarnings(1) > 0, true)
	})
}

// Every protocol_error of the Claude runner states on the run which check of the stream failed, with the exit
// status, as a reason in its validator errors: a reader of the stage run learns why without the raw stream. Different
// checks read differently.
func TestClaudeProtocolErrorRecordsWhichCheckFailed(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		valid := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		continued := forSession(fixture(t, afterBackground), "a1")
		rows := []struct {
			name     string
			stdout   []byte
			code     int
			distinct bool
		}{
			{"no-terminal-event", fixture(t, "truncated"), 3, true},
			{"refused-result", append([]byte(`{"type":"result","session_id":"`+initialSession+
				`","is_error":false,"total_cost_usd":0.01,"ignored":"\uD800"}`+"\n"), valid...), 4, true},
			{"foreign-result", append([]byte(`{"type":"result","session_id":"00000000-0000-4000-8000-0000000000a2",`+
				`"total_cost_usd":99}`+"\n"), valid...), 5, true},
			// An earlier success does not stand when the last result of the session is an error.
			{"last-result-is-an-error", changeLastResult(t, continued, func(event map[string]json.RawMessage) {
				event["is_error"] = json.RawMessage("true")
			}), 1, true},
			{"unknown-api-error", changeResult(t, valid, func(event map[string]json.RawMessage) {
				event["is_error"] = json.RawMessage("true")
				event["api_error_status"] = json.RawMessage("418")
				event["terminal_reason"] = json.RawMessage(`"api_error"`)
			}), 7, false},
		}
		reasons := map[string]string{}
		for _, row := range rows {
			t.Run(row.name, func(t *testing.T) {
				f := fakeClaude(t, replay{stdout: row.stdout, code: row.code})
				got, err := bind().run(f.testContext(t), invocation(t, f))
				must(t, err)
				if got.Result != nil || got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError {
					t.Fatalf("failure %+v, candidate %t; want protocol_error and no candidate", got.Failure, got.Result != nil)
				}
				exit := got.Failure.ExitCode
				eq(t, "failure exit code", exit != nil && int(*exit) == row.code, true)
				reason := checkReason(t, got.Failure.ValidatorErrors, row.code)
				if row.distinct {
					for other, seen := range reasons {
						if seen == reason {
							t.Errorf("%s and %s record the same reason %q", row.name, other, reason)
						}
					}
					reasons[row.name] = reason
				}
			})
		}
	})
}

// End to end: the reason reaches the stage run's recorded end, which the event schema accepts.
func TestClaudeProtocolErrorReasonReachesTheStageRun(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		f := fakeClaude(t, replay{stdout: fixture(t, "truncated"), code: 3})
		cmd, job := jobFixture(t, f, 1)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, contract.FailureClassProtocolError)
		exit := state.end.Failure.ExitCode
		eq(t, "failure exit code", exit != nil && *exit == 3, true)
		checkReason(t, state.end.Failure.ValidatorErrors, 3)
	})
}

// checkReason asserts a recorded reason: at least one entry, each keyword printable text, the exit status among its
// words. It returns the reason's text with the exit status taken out.
func checkReason(t *testing.T, errs []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem, code int) string {
	t.Helper()
	if len(errs) == 0 {
		t.Fatal("a protocol_error recorded no reason")
	}
	var words []string
	for _, e := range errs {
		if strings.TrimSpace(e.Keyword) == "" || strings.ContainsFunc(e.Keyword+e.Path, func(r rune) bool { return !unicode.IsPrint(r) }) {
			t.Errorf("reason entry %+v is not printable text", e)
		}
		words = append(words, strings.FieldsFunc(e.Path+" "+e.Keyword, func(r rune) bool { return !unicode.IsDigit(r) && !unicode.IsLetter(r) && r != '_' })...)
	}
	exit := strconv.Itoa(code)
	if !slices.Contains(words, exit) {
		t.Errorf("reason %+v does not name exit status %s", errs, exit)
	}
	return strings.Join(slices.DeleteFunc(words, func(w string) bool { return w == exit }), " ")
}

// exitWarnings counts the WARN records that carry the given exit status under an attribute naming the exit.
func (h *logCapture) exitWarnings(code int) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	var n int
	for _, r := range h.records {
		if r.Level != slog.LevelWarn {
			continue
		}
		r.Attrs(func(a slog.Attr) bool {
			if strings.Contains(strings.ToLower(a.Key), "exit") && a.Value.Resolve().String() == strconv.Itoa(code) {
				n++
				return false
			}
			return true
		})
	}
	return n
}

// changeLastResult rewrites the stream's last result event.
func changeLastResult(t *testing.T, raw []byte, change func(map[string]json.RawMessage)) []byte {
	t.Helper()
	lines := bytes.Split(raw, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var event map[string]json.RawMessage
		if json.Unmarshal(lines[i], &event) != nil || string(event["type"]) != `"result"` {
			continue
		}
		change(event)
		lines[i] = encode(t, event)
		return bytes.Join(lines, []byte("\n"))
	}
	t.Fatal("stream has no result event")
	return nil
}

// lastStructuredOutput is the last result's structured output, re-encoded as the runner's candidate body is.
func lastStructuredOutput(t *testing.T, raw []byte) []byte {
	t.Helper()
	var body []byte
	changeLastResult(t, raw, func(event map[string]json.RawMessage) {
		var value map[string]any
		must(t, json.Unmarshal(event["structured_output"], &value))
		body = encode(t, value)
	})
	return body
}
