package step9_test

import (
	"bytes"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// AC-1, AC-5. Every physical line must decode. EOF after a newline does not
// create another line, and a final event can end at EOF.
// INV-3
func TestClaudeStreamDecodesBlankLines(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		valid := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		valid = bytes.TrimSuffix(valid, []byte("\n"))
		for _, row := range []struct {
			name, prefix, suffix string
			malformed            bool
		}{
			{name: "final-newline", suffix: "\n"},
			{name: "event-at-eof"},
			{name: "empty-line", prefix: "\n", suffix: "\n", malformed: true},
			{name: "trailing-empty-line", suffix: "\n\n", malformed: true},
			{name: "whitespace-line", prefix: " \t\r\n", suffix: "\n", malformed: true},
			{name: "whitespace-at-eof", suffix: "\n \t\r", malformed: true},
		} {
			t.Run(row.name, func(t *testing.T) {
				raw := row.prefix + string(valid) + row.suffix
				f := fakeClaude(t, replay{stdout: []byte(raw)})
				got, err := bind().run(f.testContext(t), invocation(t, f), "claude", "subscription")
				must(t, err)
				if row.malformed {
					if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError || got.Result != nil {
						t.Errorf("blank stream line must cause protocol_error with no candidate, got failure %v and candidate present %t", got.Failure, got.Result != nil)
					}
				} else if got.Failure != nil || got.Result == nil {
					t.Errorf("valid stream must yield a candidate, got failure %v and candidate present %t", got.Failure, got.Result != nil)
				}
				assertSession(t, "valid result", got.SessionID, initialSession)
				eq(t, "valid result usage is complete", got.Usage.Partial, false)
				eq(t, "valid result cumulative total", decimalText(got.ReportedTotalCostUSD), "0.08004")
				checkCost(t, got.Usage, 2, 74, "0.08004")
				eq(t, "raw stream is retained", string(got.Stdout), raw)
			})
		}
	})
}

// AC-1, AC-5, AC-9. A line must pass strict lexical decoding before it can
// classify the turn or supply any evidence. A separate valid result can still
// account for the expected session.
// INV-3
func TestClaudeStreamStrictLexical(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		t.Run("valid-result-accounting", testMalformedLineWithValidResult)
		t.Run("malformed-terminal", testMalformedTerminal)
		t.Run("malformed-heartbeat", testMalformedHeartbeat)
	})
}

func testMalformedLineWithValidResult(t *testing.T) {
	valid := research(t, forSession(fixture(t, "structured-ok"), "a1"))
	for _, row := range []struct {
		name string
		line string
	}{
		{"non-json-whitespace", "\u00a0" + `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"seven_day","resetsAt":1793844000}}`},
		{"lone-surrogate", `{"type":"future_event","ignored":{"text":"\uD800"}}`},
		{"overlong-number", `{"type":"future_event","ignored":123456789012345678901234567890123}`},
		{"foreign-result", `{"type":"result","session_id":"00000000-0000-4000-8000-0000000000a2","total_cost_usd":99}`},
	} {
		t.Run(row.name, func(t *testing.T) {
			raw := append([]byte(row.line+"\n"), valid...)
			f := fakeClaude(t, replay{stdout: raw})
			got, err := bind().run(f.testContext(t), invocation(t, f), "claude", "subscription")
			must(t, err)
			if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError || got.Result != nil {
				t.Error("stream with a refused line and a valid current-session result must end with protocol_error and no candidate")
			}
			if len(got.Warnings) != 0 {
				t.Error("malformed line contributed a warning")
			}
			assertSession(t, "valid result", got.SessionID, initialSession)
			eq(t, "valid result usage is complete", got.Usage.Partial, false)
			eq(t, "valid result cumulative total", decimalText(got.ReportedTotalCostUSD), "0.08004")
			checkCost(t, got.Usage, 2, 74, "0.08004")
			eq(t, "raw stream is retained", string(got.Stdout), string(raw))
		})
	}
}

func testMalformedTerminal(t *testing.T) {
	raw := []byte(`{"type":"result","session_id":"` + initialSession +
		`","is_error":true,"terminal_reason":"api_error","api_error_status":401,"total_cost_usd":0.08,` +
		`"usage":{"input_tokens":23,"output_tokens":42},"ignored":"\uD800"}` + "\n")
	f := fakeClaude(t, replay{stdout: raw, code: 1})
	got, err := bind().run(f.testContext(t), invocation(t, f), "claude", "subscription")
	must(t, err)
	if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError || got.Result != nil {
		t.Errorf("malformed terminal claimed a typed outcome: failure = %+v", got.Failure)
	}
	if got.TerminalEvent || got.SessionID != nil {
		t.Error("malformed terminal counted as terminal or confirmed the session")
	}
	if !got.Usage.Partial || got.Usage.InputTokens != 0 || got.Usage.OutputTokens != 0 ||
		got.Usage.CostUSD != nil || got.ReportedTotalCostUSD != nil {
		t.Error("malformed terminal contributed tokens or cost")
	}
	eq(t, "raw malformed terminal is retained", string(got.Stdout), string(raw))
}

func testMalformedHeartbeat(t *testing.T) {
	heartbeat := []byte(`{"type":"assistant","session_id":"` + initialSession +
		`","message":{"id":"heartbeat","model":"fake-model","usage":{"input_tokens":23,"output_tokens":42}},` +
		`"ignored":"\uD800"}` + "\n")
	f := fakeClaude(t, replay{heartbeat: heartbeat, action: "wall"})
	in := invocation(t, f)
	in.Job.Timeouts.WallS, in.Job.Timeouts.StallS = 3, 1
	got, err := bind().run(f.testContext(t), in, "claude", "subscription")
	must(t, err)
	if got.Watchdog != "stall" || got.Failure == nil || got.Failure.Class != contract.FailureClassStalled {
		t.Errorf("malformed heartbeats kept the runner alive: watchdog = %q, want stall", got.Watchdog)
	}
	if got.SessionID != nil || got.ModelReported != nil || got.Usage.InputTokens != 0 || got.Usage.OutputTokens != 0 {
		t.Error("malformed heartbeats contributed a session, model or usage")
	}
}
