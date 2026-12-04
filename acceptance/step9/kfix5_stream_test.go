package step9_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// skippedLine is the warning the runner logs for each stream line it skips.
const skippedLine = "claude_stream_line_skipped"

// A line no decoder reads, one the strict decoder refuses, one naming no type and another session's event are each
// logged as a warning and skipped: they add no result, usage, confirmation or model, and the valid result of this
// session around them still decides the turn. A final event may end at EOF. Alone, such a line leaves a stream
// without its terminal event, a protocol error that confirms nothing.
// INV-3
func TestClaudeSkipsAnUnreadableStreamLineWithAWarning(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		valid := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		for _, row := range []struct{ name, line string }{
			{"plain-text", "Update available! Run: claude update"},
			{"empty", ""},
			{"whitespace", " \t\r"},
			{"non-json-whitespace", " " + `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"seven_day","resetsAt":1793844000}}`},
			{"lone-surrogate", `{"type":"future_event","ignored":{"text":"\uD800"}}`},
			{"overlong-number", `{"type":"future_event","ignored":123456789012345678901234567890123}`},
			{"duplicate-member", `{"type":"system","nested":{"x":1,"x":2}}`},
			{"no-type", `{"session_id":"` + initialSession + `","note":"typeless"}`},
			{"foreign-session", `{"type":"system","subtype":"init","session_id":"00000000-0000-4000-8000-0000000000a2","model":"foreign-model"}`},
		} {
			t.Run(row.name, func(t *testing.T) {
				raw := append([]byte(row.line+"\n"), valid...)
				f := fakeClaude(t, replay{stdout: raw}, replay{stdout: []byte(row.line + "\n")})
				logs := captureLog(t)
				got, err := bind().run(f.testContext(t), invocation(t, f))
				must(t, err)
				if got.Failure != nil || got.Result == nil {
					t.Fatalf("a skipped line before a valid result: failure %+v, candidate %t; want the result's candidate",
						got.Failure, got.Result != nil)
				}
				assertSession(t, "valid result", got.SessionID, initialSession)
				eq(t, "valid result usage is complete", got.Usage.Partial, false)
				eq(t, "valid result cumulative total", decimalText(got.ReportedTotalCostUSD), "0.08004")
				checkCost(t, got.Usage, 2, 74, "0.08004")
				eq(t, "raw stream is retained", string(got.Stdout), string(raw))
				if len(got.Warnings) != 0 {
					t.Errorf("a skipped line reported usage-window warnings %+v", got.Warnings)
				}
				if got.ModelReported != nil && *got.ModelReported == "foreign-model" {
					t.Error("another session's event reported the model")
				}
				n, text := logs.skipped()
				eq(t, "skipped-line warnings", n, 1)
				if strings.TrimSpace(row.line) != "" && strings.Contains(text, strings.TrimSpace(row.line)) {
					t.Errorf("the warning repeats the skipped line's bytes: %s", text)
				}

				alone, err := bind().run(f.testContext(t), invocation(t, f))
				must(t, err)
				if alone.Result != nil || alone.Failure == nil || alone.Failure.Class != contract.FailureClassProtocolError {
					t.Errorf("a stream of one skipped line: failure %+v, candidate %t; want protocol_error", alone.Failure, alone.Result != nil)
				}
				if alone.SessionID != nil || alone.TerminalEvent {
					t.Errorf("a skipped line supplied evidence: session %t, terminal %t", alone.SessionID != nil, alone.TerminalEvent)
				}
				f.count(t, 2)
			})
		}
		t.Run("event-at-eof", func(t *testing.T) {
			raw := bytes.TrimSuffix(valid, []byte("\n"))
			f := fakeClaude(t, replay{stdout: raw})
			logs := captureLog(t)
			got, err := bind().run(f.testContext(t), invocation(t, f))
			must(t, err)
			if got.Failure != nil || got.Result == nil {
				t.Errorf("a final event at EOF: failure %+v, candidate %t; want the candidate", got.Failure, got.Result != nil)
			}
			n, _ := logs.skipped()
			eq(t, "skipped-line warnings", n, 0)
		})
	})
}

// The terminal event is decoded strictly: a result the strict decoder refuses, or another session's result, forbids
// success even beside this session's valid result, and alone supplies no terminal event, session, tokens or cost. A
// refused heartbeat never counts as progress, so a CLI that sends only those is stopped as stalled.
// INV-3
func TestClaudeStreamTerminalEventIsStrict(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		t.Run("beside-a-valid-result", testRefusedResultBesideAValidOne)
		t.Run("refused-terminal", testRefusedTerminal)
		t.Run("refused-heartbeat", testRefusedHeartbeat)
	})
}

func testRefusedResultBesideAValidOne(t *testing.T) {
	valid := research(t, forSession(fixture(t, "structured-ok"), "a1"))
	for _, row := range []struct{ name, line string }{
		{"lone-surrogate", `{"type":"result","session_id":"` + initialSession + `","is_error":false,"total_cost_usd":0.01,"ignored":"\uD800"}`},
		{"foreign-session", `{"type":"result","session_id":"00000000-0000-4000-8000-0000000000a2","total_cost_usd":99}`},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := fakeClaude(t, replay{stdout: append([]byte(row.line+"\n"), valid...)})
			got, err := bind().run(f.testContext(t), invocation(t, f))
			must(t, err)
			if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError || got.Result != nil {
				t.Errorf("a refused result beside a valid one: failure %+v, candidate %t; want protocol_error and no candidate",
					got.Failure, got.Result != nil)
			}
		})
	}
}

func testRefusedTerminal(t *testing.T) {
	raw := []byte(`{"type":"result","session_id":"` + initialSession +
		`","is_error":true,"terminal_reason":"api_error","api_error_status":401,"total_cost_usd":0.08,` +
		`"usage":{"input_tokens":23,"output_tokens":42},"ignored":"\uD800"}` + "\n")
	f := fakeClaude(t, replay{stdout: raw, code: 1})
	got, err := bind().run(f.testContext(t), invocation(t, f))
	must(t, err)
	if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError || got.Result != nil {
		t.Errorf("a refused terminal claimed a typed outcome: failure = %+v", got.Failure)
	}
	if got.TerminalEvent || got.SessionID != nil {
		t.Error("a refused terminal counted as terminal or confirmed the session")
	}
	if !got.Usage.Partial || got.Usage.InputTokens != 0 || got.Usage.OutputTokens != 0 ||
		got.Usage.CostUSD != nil || got.ReportedTotalCostUSD != nil {
		t.Error("a refused terminal contributed tokens or cost")
	}
	eq(t, "raw refused terminal is retained", string(got.Stdout), string(raw))
}

func testRefusedHeartbeat(t *testing.T) {
	heartbeat := []byte(`{"type":"assistant","session_id":"` + initialSession +
		`","message":{"id":"heartbeat","model":"fake-model","usage":{"input_tokens":23,"output_tokens":42}},` +
		`"ignored":"\uD800"}` + "\n")
	f := fakeClaude(t, replay{heartbeat: heartbeat, action: "wall"})
	in := invocation(t, f)
	in.Job.Timeouts.WallS, in.Job.Timeouts.StallS = 3, 1
	got, err := bind().run(f.testContext(t), in)
	must(t, err)
	if got.Watchdog != "stall" || got.Failure == nil || got.Failure.Class != contract.FailureClassStalled {
		t.Errorf("refused heartbeats kept the runner alive: watchdog = %q, want stall", got.Watchdog)
	}
	if got.SessionID != nil || got.ModelReported != nil || got.Usage.InputTokens != 0 || got.Usage.OutputTokens != 0 {
		t.Error("refused heartbeats contributed a session, model or usage")
	}
}

// logCapture holds every record the default logger receives while a test runs.
type logCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

// captureLog makes a fresh logCapture the default logger's handler until the test ends.
func captureLog(t *testing.T) *logCapture {
	t.Helper()
	h := &logCapture{}
	previous := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return h
}

func (h *logCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *logCapture) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *logCapture) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *logCapture) WithGroup(string) slog.Handler { return h }

// skipped counts the WARN records of a skipped stream line, with their attributes as text.
func (h *logCapture) skipped() (int, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var n int
	var text strings.Builder
	for _, r := range h.records {
		if r.Level != slog.LevelWarn || r.Message != skippedLine {
			continue
		}
		n++
		r.Attrs(func(a slog.Attr) bool {
			text.WriteString(a.String() + " ")
			return true
		})
	}
	return n, text.String()
}
