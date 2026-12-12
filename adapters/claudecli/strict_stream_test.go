package claudecli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const (
	// strictStreamSession is the session each replayed capture is bound to.
	strictStreamSession = "0193a1b2-c3d4-7e5f-8a9b-000000000009"
	strictStreamForeign = "00000000-0000-4000-8000-0000000000a2"
)

// strictStreamCapture is a recorded Claude CLI capture under testdata/claude, bound to
// strictStreamSession.
func strictStreamCapture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "claude", name+".stdout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return bytes.ReplaceAll(raw, []byte("00000000-0000-4000-8000-0000000000a1"), []byte(strictStreamSession))
}

// strictStreamReplay reads raw through the line stream a turn reads its process's stdout with.
func strictStreamReplay(raw []byte) *Reading {
	r := newReading(strictStreamSession)
	s := worker.NewLineStream(io.Discard, r.line)
	s.Start(time.Unix(0, 0))
	_, _ = s.Write(raw)
	s.Finish()
	return r
}

func strictStreamOutcome(r *Reading) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	return r.Outcome("faro/result.research.v2", "0193a1b2-c3d4-7e5f-8a9b-00000000c001", "", 0, false)
}

// strictStreamSkips records the WARN records of skipped stream lines on the default logger.
type strictStreamSkips struct {
	mu    sync.Mutex
	n     int
	attrs strings.Builder
}

func recordStrictStreamSkips(t *testing.T) *strictStreamSkips {
	t.Helper()
	h := &strictStreamSkips{}
	previous := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return h
}

func (h *strictStreamSkips) Enabled(context.Context, slog.Level) bool { return true }
func (h *strictStreamSkips) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *strictStreamSkips) WithGroup(string) slog.Handler            { return h }

func (h *strictStreamSkips) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Level == slog.LevelWarn && r.Message == claudeStreamLineSkipped {
		h.n++
		r.Attrs(func(a slog.Attr) bool {
			h.attrs.WriteString(a.String() + " ")
			return true
		})
	}
	return nil
}

func isProtocolError(f *contract.EventPayloadStageRunEndedFailure) bool {
	return f != nil && f.Class == contract.FailureClassProtocolError
}

// A line no decoder reads, one the strict decoder refuses, one naming no type and another
// session's event are each logged as a warning, without their bytes, and skipped: they add no
// result, usage, confirmation or model, and this session's valid result around them still decides
// the turn. Alone, such a line leaves a stream without its terminal event, a protocol error that
// confirms nothing. A final event may end at EOF.
// INV-3
func TestAnUnreadableOrForeignLineIsSkippedWithAWarning(t *testing.T) {
	valid := strictStreamCapture(t, "structured-ok")
	for name, line := range map[string]string{
		"plain text":          "Update available! Run: claude update",
		"empty":               "",
		"whitespace":          " \t\r",
		"non-json whitespace": "\u00a0" + `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"seven_day","resetsAt":1793844000}}`,
		"lone surrogate":      `{"type":"future_event","ignored":{"text":"\uD800"}}`,
		"overlong number":     `{"type":"future_event","ignored":123456789012345678901234567890123}`,
		"duplicate member":    `{"type":"system","nested":{"x":1,"x":2}}`,
		"duplicate type":      `{"type":"result","type":"assistant"}`,
		"no type":             `{"session_id":"` + strictStreamSession + `","note":"typeless"}`,
		"foreign init":        `{"type":"system","subtype":"init","session_id":"` + strictStreamForeign + `","model":"foreign-model"}`,
		"foreign unknown":     `{"type":"future_event","session_id":"` + strictStreamForeign + `"}`,
		"foreign usage":       `{"type":"assistant","session_id":"` + strictStreamForeign + `","message":{"id":"foreign","usage":{"input_tokens":991,"output_tokens":997}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			skips := recordStrictStreamSkips(t)
			r := strictStreamReplay(append([]byte(line+"\n"), valid...))
			if result, failure := strictStreamOutcome(r); result == nil || failure != nil {
				t.Fatalf("a skipped line before a valid result: failure %+v, candidate %t", failure, result != nil)
			}
			usage, total := r.Accounting()
			if !r.Confirmed() || usage.Partial || usage.InputTokens != 2 || usage.OutputTokens != 74 || total != "0.08004" {
				t.Errorf("confirmed %t, usage %+v, total %q; want the valid result's", r.Confirmed(), usage, total)
			}
			if model := r.ModelKey(); model == nil || *model == "foreign-model" || len(r.Warnings()) != 0 {
				t.Errorf("model %v, warnings %+v; want this session's model and no warning", model, r.Warnings())
			}
			if skips.n != 1 {
				t.Errorf("%d skipped-line warnings, want 1", skips.n)
			}
			if trimmed := strings.TrimSpace(line); trimmed != "" && strings.Contains(skips.attrs.String(), trimmed) {
				t.Errorf("the warning repeats the skipped line: %s", skips.attrs.String())
			}

			alone := strictStreamReplay([]byte(line + "\n"))
			if result, failure := strictStreamOutcome(alone); result != nil || !isProtocolError(failure) {
				t.Errorf("a stream of one skipped line: failure %+v, candidate %t; want protocol_error", failure, result != nil)
			}
			if alone.Confirmed() || alone.HasTerminalEvent() {
				t.Error("a skipped line confirmed the session or counted as terminal")
			}
		})
	}
	t.Run("foreign usage before a partial end", func(t *testing.T) {
		foreign := `{"type":"assistant","session_id":"` + strictStreamForeign + `","message":{"id":"foreign","usage":{"input_tokens":991,"output_tokens":997}}}` + "\n"
		r := strictStreamReplay(append(strictStreamCapture(t, "killed"), foreign...))
		if result, failure := strictStreamOutcome(r); result != nil || !isProtocolError(failure) {
			t.Errorf("a partial stream: failure %+v, candidate %t; want protocol_error", failure, result != nil)
		}
		if usage, _ := r.Accounting(); !usage.Partial || usage.InputTokens != 2 || usage.OutputTokens != 8 {
			t.Errorf("partial usage %+v, want this session's 2 in and 8 out", usage)
		}
	})
	t.Run("final event at EOF", func(t *testing.T) {
		skips := recordStrictStreamSkips(t)
		r := strictStreamReplay(bytes.TrimSuffix(valid, []byte("\n")))
		if result, failure := strictStreamOutcome(r); result == nil || failure != nil || skips.n != 0 {
			t.Errorf("a final event at EOF: failure %+v, candidate %t, %d skips", failure, result != nil, skips.n)
		}
	})
}

// A process that exits nonzero before emitting any event leaves a protocol failure, and no session
// handle: the handle resumes a retry only once the stream has shown the CLI runs it.
// INV-3
func TestAProcessThatEmitsNoEventConfirmsNoSession(t *testing.T) {
	r := strictStreamReplay(nil)
	result, failure := r.Outcome("faro/result.research.v2", "0193a1b2-c3d4-7e5f-8a9b-00000000c001", "", 1, false)
	if result != nil || !isProtocolError(failure) {
		t.Errorf("an empty stream with exit 1: failure %+v, candidate %t; want protocol_error", failure, result != nil)
	}
	if r.Confirmed() || r.HasTerminalEvent() {
		t.Error("an empty stream confirmed the session or counted as terminal")
	}
}

// The terminal event is decoded strictly: a result the strict decoder refuses, or another
// session's result, forbids success even beside this session's valid result, and alone supplies
// no terminal event, session, tokens or cost.
// INV-3
func TestARefusedOrForeignResultForbidsSuccess(t *testing.T) {
	valid := strictStreamCapture(t, "structured-ok")
	for name, line := range map[string]string{
		"refused": `{"type":"result","session_id":"` + strictStreamSession + `","is_error":false,"total_cost_usd":0.01,"ignored":"\uD800"}`,
		"foreign": `{"type":"result","session_id":"` + strictStreamForeign + `","total_cost_usd":99}`,
		"unnamed": `{"type":"result","is_error":false,"total_cost_usd":99}`,
	} {
		r := strictStreamReplay(append([]byte(line+"\n"), valid...))
		if result, failure := strictStreamOutcome(r); result != nil || !isProtocolError(failure) {
			t.Errorf("%s result beside a valid one: failure %+v, candidate %t; want protocol_error", name, failure, result != nil)
		}
	}
	refused := `{"type":"result","session_id":"` + strictStreamSession +
		`","is_error":true,"terminal_reason":"api_error","api_error_status":401,"total_cost_usd":0.08,` +
		`"usage":{"input_tokens":23,"output_tokens":42},"ignored":"\uD800"}` + "\n"
	r := strictStreamReplay([]byte(refused))
	if result, failure := r.Outcome("faro/result.research.v2", "0193a1b2-c3d4-7e5f-8a9b-00000000c001", "", 1, false); result != nil || !isProtocolError(failure) {
		t.Errorf("a refused terminal claimed a typed outcome: failure %+v", failure)
	}
	if r.HasTerminalEvent() || r.Confirmed() {
		t.Error("a refused terminal counted as terminal or confirmed the session")
	}
	if usage, total := r.Accounting(); !usage.Partial || usage.InputTokens != 0 || usage.OutputTokens != 0 || total != "" {
		t.Errorf("a refused terminal contributed usage %+v or total %q", usage, total)
	}
}

// Only an event of the protocol shows the process is alive: a refused heartbeat of this session,
// or another session's event, moves no stall deadline and adds no session, model or usage.
// INV-3
func TestRefusedAndForeignLinesNeverMoveTheStallDeadline(t *testing.T) {
	limits := worker.Limits{Wall: time.Hour, Stall: time.Second, ExitGrace: time.Second}
	r := newReading(strictStreamSession)
	s := worker.NewLineStream(io.Discard, r.line)
	s.Start(time.Unix(0, 0))
	before, cause := s.Deadline(limits)
	for _, line := range []string{
		`{"type":"assistant","session_id":"` + strictStreamSession + `","message":{"id":"heartbeat","model":"fake-model","usage":{"input_tokens":23,"output_tokens":42}},"ignored":"\uD800"}`,
		`{"type":"assistant","session_id":"` + strictStreamForeign + `","message":{"id":"foreign","model":"foreign-model","usage":{"input_tokens":991,"output_tokens":997}}}`,
	} {
		_, _ = s.Write([]byte(line + "\n"))
		select {
		case <-s.Activity():
			t.Errorf("a skipped line counted as activity: %s", line)
		default:
		}
		if at, now := s.Deadline(limits); !at.Equal(before) || now != cause {
			t.Errorf("a skipped line moved the %s deadline to the %s one at %v", cause, now, at)
		}
	}
	if usage, _ := r.Accounting(); r.Confirmed() || r.ModelKey() != nil || usage.InputTokens != 0 || usage.OutputTokens != 0 {
		t.Errorf("skipped lines contributed: confirmed %t, model %v, usage %+v", r.Confirmed(), r.ModelKey(), usage)
	}
	init, _, _ := bytes.Cut(strictStreamCapture(t, "structured-ok"), []byte("\n"))
	_, _ = s.Write(append(init, '\n'))
	select {
	case <-s.Activity():
	default:
		t.Error("this session's own event did not count as activity")
	}
}
