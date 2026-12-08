package step9_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strconv"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// trailingEmpty is the derived capture of live #4174 (task 4331): a success carrying structured output, a second
// success carrying it, then two results of the session with `num_turns: 0`, an empty `result` and no structured
// output; the CLI exited 1.
const trailingEmpty = "result-then-empty-results-exit-1"

// A process whose real results are followed by empty ones succeeds with the output of the last result that carries
// one, whatever its exit status; the empty results decide nothing and each run that ignores them logs a warning more
// than the same stream without them. A null structured_output reads as none.
func TestClaudeEmptyResultsAfterTheRealOneAreIgnored(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		recorded := forSession(fixture(t, trailingEmpty), "a1")
		null := changeEmptyResults(t, recorded, func(event map[string]json.RawMessage) {
			event["structured_output"] = json.RawMessage("null")
		})
		for _, shape := range []struct {
			name string
			raw  []byte
		}{{"recorded", recorded}, {"null-structured-output", null}} {
			for _, code := range []int{1, 0} {
				t.Run(shape.name+"-exit-"+strconv.Itoa(code), func(t *testing.T) {
					baseline := warnings(t, withoutEmptyResults(t, shape.raw), code)
					f := fakeClaude(t, replay{stdout: shape.raw, code: code})
					logs := captureLog(t)
					got, err := bind().run(f.testContext(t), invocation(t, f))
					must(t, err)
					f.count(t, 1)
					if got.Failure != nil || got.Result == nil {
						t.Fatalf("real results then empty ones, exit %d: failure %+v, candidate %t; want the candidate",
							code, got.Failure, got.Result != nil)
					}
					eq(t, "exit code", got.ExitCode, code)
					eq(t, "terminal result event", got.TerminalEvent, true)
					assertSession(t, "last result with output", got.SessionID, initialSession)
					eq(t, "candidate is the last structured output", string(encode(t, got.Result.Body)),
						string(lastOutput(t, shape.raw)))
					eq(t, "exit-status warnings", logs.exitWarnings(code), min(code, 1))
					if n := logs.warnCount(); n <= baseline {
						t.Errorf("ignoring the empty results logged %d warnings, the stream without them %d; want more", n, baseline)
					}
				})
			}
		}
	})
}

// End to end, the live shape: the worker harvests the run as done from the second result's output with no repair
// turn, the invocation keeping exit status 1. The first result's output does not fit the research schema and the
// empty ones carry none, so a run decided by any of them could not end succeeded without a repair.
func TestClaudeTrailingEmptyResultsAreHarvestedDone(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		raw := changeLastOutput(t, forSession(fixture(t, trailingEmpty), "a1"), func(event map[string]json.RawMessage) {
			event["structured_output"] = shipped.ResearchDone[json.RawMessage](t)
		})
		f := fakeClaude(t, replay{stdout: raw, code: 1})
		cmd, job := jobFixture(t, f, 1)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, "")
		f.count(t, 1)
		eq(t, "invocations", len(state.end.Invocations), 1)
		exit := state.end.Invocations[0].ExitCode
		eq(t, "invocation exit code recorded", exit != nil && *exit == 1, true)
	})
}

// With no result carrying output the run is no success: the runner reports no candidate, and a failure it reports
// says why. End to end, a first turn and its repair that both end in empty results only leave the run failed, either
// invalid_output after the repair or protocol_error at once, with the reason in its validator errors.
func TestClaudeOnlyEmptyResultsStayAFailureWithAReason(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		empty := onlyEmptyResults(t, forSession(fixture(t, trailingEmpty), "a1"))
		t.Run("runner", func(t *testing.T) {
			f := fakeClaude(t, replay{stdout: empty, code: 1})
			got, err := bind().run(f.testContext(t), invocation(t, f))
			must(t, err)
			if got.Result != nil {
				t.Fatal("empty results only: a candidate was reported")
			}
			if got.Failure != nil {
				eq(t, "failure class", got.Failure.Class, contract.FailureClassProtocolError)
				checkReason(t, got.Failure.ValidatorErrors, 1)
			}
		})
		t.Run("worker", func(t *testing.T) {
			requireLinuxRunner(t)
			f := fakeClaude(t, replay{stdout: empty, code: 1}, replay{stdout: empty, code: 1})
			cmd, job := jobFixture(t, f, 1)
			_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
			end := state.end
			eq(t, "terminal state", end.State, contract.TerminalStageRunStateFailed)
			eq(t, "terminal result absent", end.Result == nil, true)
			if end.Failure == nil {
				t.Fatal("empty results only: no failure recorded")
			}
			if class := end.Failure.Class; class == contract.FailureClassInvalidOutput {
				eq(t, "a reason survives exhaustion", len(end.Failure.ValidatorErrors) > 0, true)
			} else if class == contract.FailureClassProtocolError {
				checkReason(t, end.Failure.ValidatorErrors, 1)
			} else {
				t.Fatalf("failure class %s; want invalid_output or protocol_error", class)
			}
		})
	})
}

// Empty results after a typed failure, or after a last real result that is an error, change nothing: the limit keeps
// its reset, the auth failure its status, and the error stays a protocol_error naming its check and exit status.
func TestClaudeEmptyResultsAfterAFailureChangeNothing(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		rows := []fixtureCase{
			{name: "v1-five-hour-429", sid: "b2", code: 1, terminal: true, class: contract.FailureClassLimit, status: 429, reset: 1794188400},
			{name: "auth-401", sid: "a9", code: 1, terminal: true, class: contract.FailureClassAuth, status: 401},
		}
		for _, row := range rows {
			t.Run(row.name, func(t *testing.T) {
				raw := appendEmptyResults(t, fixture(t, row.name), "00000000-0000-4000-8000-0000000000"+row.sid)
				checkFixture(t, row, replay{stdout: raw, code: row.code})
			})
		}
		t.Run("last-real-result-is-an-error", func(t *testing.T) {
			raw := changeLastOutput(t, forSession(fixture(t, trailingEmpty), "a1"), func(event map[string]json.RawMessage) {
				event["is_error"] = json.RawMessage("true")
			})
			f := fakeClaude(t, replay{stdout: raw, code: 1})
			got, err := bind().run(f.testContext(t), invocation(t, f))
			must(t, err)
			if got.Result != nil || got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError {
				t.Fatalf("failure %+v, candidate %t; want protocol_error and no candidate", got.Failure, got.Result != nil)
			}
			checkReason(t, got.Failure.ValidatorErrors, 1)
		})
	})
}

// isEmptyResult reports a result event of the live shape: no turns, an empty result text and no structured output.
func isEmptyResult(event map[string]json.RawMessage) bool {
	out := event["structured_output"]
	return string(event["type"]) == `"result"` && string(event["num_turns"]) == "0" && string(event["result"]) == `""` &&
		(len(out) == 0 || string(out) == "null")
}

// eachLine rewrites the stream line by line: edit may change a decoded event and says whether it stays and whether
// it changed. Lines that are no JSON object stay as they are.
func eachLine(t *testing.T, raw []byte, edit func(map[string]json.RawMessage) (keep, changed bool)) []byte {
	t.Helper()
	var out [][]byte
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var event map[string]json.RawMessage
		if json.Unmarshal(line, &event) != nil {
			out = append(out, line)
			continue
		}
		keep, changed := edit(event)
		if !keep {
			continue
		}
		if changed {
			line = encode(t, event)
		}
		out = append(out, line)
	}
	return bytes.Join(out, []byte("\n"))
}

// withoutEmptyResults is the stream with its empty results taken out.
func withoutEmptyResults(t *testing.T, raw []byte) []byte {
	return eachLine(t, raw, func(event map[string]json.RawMessage) (bool, bool) { return !isEmptyResult(event), false })
}

// onlyEmptyResults keeps the init event and the empty results: no event carries output or calls StructuredOutput.
func onlyEmptyResults(t *testing.T, raw []byte) []byte {
	return eachLine(t, raw, func(event map[string]json.RawMessage) (bool, bool) {
		return isEmptyResult(event) || (string(event["type"]) == `"system"` && string(event["subtype"]) == `"init"`), false
	})
}

// changeEmptyResults rewrites every empty result of the stream.
func changeEmptyResults(t *testing.T, raw []byte, change func(map[string]json.RawMessage)) []byte {
	return eachLine(t, raw, func(event map[string]json.RawMessage) (bool, bool) {
		if !isEmptyResult(event) {
			return true, false
		}
		change(event)
		return true, true
	})
}

// appendEmptyResults puts the capture's two empty results, naming session, after the stream.
func appendEmptyResults(t *testing.T, raw []byte, session string) []byte {
	t.Helper()
	var tail [][]byte
	for _, line := range bytes.Split(fixture(t, trailingEmpty), []byte("\n")) {
		var event map[string]json.RawMessage
		if json.Unmarshal(line, &event) == nil && isEmptyResult(event) {
			tail = append(tail, withSession(line, "a1", session))
		}
	}
	if len(tail) != 2 {
		t.Fatalf("capture %s has %d empty results, want 2", trailingEmpty, len(tail))
	}
	return append(bytes.TrimRight(raw, "\n"), append([]byte("\n"), append(bytes.Join(tail, []byte("\n")), '\n')...)...)
}

// changeLastOutput rewrites the last result event that carries structured output.
func changeLastOutput(t *testing.T, raw []byte, change func(map[string]json.RawMessage)) []byte {
	t.Helper()
	lines := bytes.Split(raw, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var event map[string]json.RawMessage
		if json.Unmarshal(lines[i], &event) != nil || string(event["type"]) != `"result"` || isEmptyResult(event) {
			continue
		}
		change(event)
		lines[i] = encode(t, event)
		return bytes.Join(lines, []byte("\n"))
	}
	t.Fatal("stream has no result carrying output")
	return nil
}

// lastOutput is the structured output of the last result carrying one, re-encoded as the runner's candidate body is.
func lastOutput(t *testing.T, raw []byte) []byte {
	t.Helper()
	var body []byte
	changeLastOutput(t, raw, func(event map[string]json.RawMessage) {
		var value map[string]any
		must(t, json.Unmarshal(event["structured_output"], &value))
		body = encode(t, value)
	})
	return body
}

// warnings is how many WARN records a run of the stream logs with the given exit status.
func warnings(t *testing.T, raw []byte, code int) int {
	t.Helper()
	f := fakeClaude(t, replay{stdout: raw, code: code})
	logs := captureLog(t)
	got, err := bind().run(f.testContext(t), invocation(t, f))
	must(t, err)
	if got.Result == nil {
		t.Fatalf("the stream without its empty results, exit %d: no candidate", code)
	}
	return logs.warnCount()
}

// warnCount counts the WARN records.
func (h *logCapture) warnCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	var n int
	for _, r := range h.records {
		if r.Level == slog.LevelWarn {
			n++
		}
	}
	return n
}
