package step9_test

import (
	"bytes"
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// rateLimitLine is the recorded seven-day warning event of
// v1-seven-day-warning-ok with the window, status and reset replaced, in
// the a1 session of the recorded fixtures; a nil status drops the member.
func rateLimitLine(t *testing.T, window string, status any, resetsAt int64) []byte {
	t.Helper()
	for _, line := range bytes.Split(fixture(t, "v1-seven-day-warning-ok"), []byte("\n")) {
		var event map[string]any
		if json.Unmarshal(line, &event) != nil || event["type"] != "rate_limit_event" {
			continue
		}
		info := event["rate_limit_info"].(map[string]any)
		info["rateLimitType"], info["resetsAt"] = window, resetsAt
		delete(info, "status")
		if status != nil {
			info["status"] = status
		}
		event["session_id"] = "00000000-0000-4000-8000-0000000000a1"
		return encode(t, event)
	}
	t.Fatal("the recorded stream has no rate_limit_event")
	return nil
}

// beforeResult inserts lines just before the stream's result event.
func beforeResult(t *testing.T, raw []byte, extra ...[]byte) []byte {
	t.Helper()
	lines := bytes.Split(raw, []byte("\n"))
	for i, line := range lines {
		var event map[string]json.RawMessage
		if json.Unmarshal(line, &event) == nil && string(event["type"]) == `"result"` {
			out := append(append(append([][]byte{}, lines[:i]...), extra...), lines[i:]...)
			return bytes.Join(out, []byte("\n"))
		}
	}
	t.Fatal("stream has no result event")
	return nil
}

// TestRunEndsWithEveryLimitWindow pins AC-7: every usage window the CLI
// streams of a run report reaches stage_run.ended with its last state, in
// first-seen order across the initial turn and its repair, whatever its
// status; an unknown status is null and a name the runner cannot keep
// verbatim drops the entry.
// INV-3
func TestRunEndsWithEveryLimitWindow(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		const fiveA, fiveB, sevenA, sevenB, opus = 1794170400, 1794188400, 1794448800, 1794452400, 1794500000
		first := forSession(beforeResult(t, fixture(t, "structured-ok"),
			rateLimitLine(t, "five_hour", "allowed", fiveA),
			rateLimitLine(t, "seven_day", "allowed_warning", sevenA),
			rateLimitLine(t, "Five Hour", "allowed", fiveA)), "a1")
		second := research(t, forSession(beforeResult(t, fixture(t, "resume-ok"),
			rateLimitLine(t, "seven_day_opus", "exhausted_soon", opus),
			rateLimitLine(t, "five_hour", "rejected", fiveB),
			rateLimitLine(t, "seven_day", "allowed", sevenB),
			rateLimitLine(t, "seven_day_sonnet", nil, opus)), "a1"))
		f := fakeClaude(t, replay{stdout: first}, replay{stdout: second})
		cmd, job := jobFixture(t, f, 1)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, "")
		f.count(t, 2)

		allowed, rejected := contract.LimitWindowStatusAllowed, contract.LimitWindowStatusRejected
		wanted := []struct {
			window string
			status *contract.LimitWindowStatus
			reset  int64
		}{
			{"five_hour", &rejected, fiveB},
			{"seven_day", &allowed, sevenB},
			{"seven_day_opus", nil, opus},
			{"seven_day_sonnet", nil, opus},
		}
		got := state.end.LimitWindows
		eq(t, "reported windows", len(got), len(wanted))
		for i, w := range wanted {
			eq(t, "window name", got[i].Window, w.window)
			eq(t, w.window+" status known", got[i].Status != nil, w.status != nil)
			if w.status != nil {
				eq(t, w.window+" status", *got[i].Status, *w.status)
			}
			if got[i].ResetsAt == nil {
				t.Fatalf("%s lost its reset", w.window)
			}
			at, err := time.Parse(time.RFC3339Nano, string(*got[i].ResetsAt))
			must(t, err)
			eq(t, w.window+" reset (Unix seconds)", at.Unix(), w.reset)
		}
	})
}

// TestRunWithoutLimitEventsReportsNoWindows pins AC-7's empty case: a stream
// with no usage window reports none.
func TestRunWithoutLimitEventsReportsNoWindows(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		f := fakeClaude(t, replay{stdout: research(t, forSession(fixture(t, "structured-ok"), "a1"))})
		cmd, job := jobFixture(t, f, 1)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, "")
		eq(t, "reported windows", len(state.end.LimitWindows), 0)
	})
}

// usageLine is the recorded seven-day warning event of v1-seven-day-warning-ok as one window's event: its own
// `utilization` set to top (nil drops it) and its unifiedWindows entry's to unified (nil drops the entry), in the a1
// session of the recorded fixtures.
func usageLine(t *testing.T, window string, top, unified any) []byte {
	t.Helper()
	var event map[string]any
	must(t, json.Unmarshal(rateLimitLine(t, window, "allowed", 1794448800), &event))
	info := event["rate_limit_info"].(map[string]any)
	delete(info, "utilization")
	if top != nil {
		info["utilization"] = top
	}
	windows := map[string]any{}
	if unified != nil {
		windows[window] = map[string]any{"utilization": unified, "resetsAt": 1794448800}
	}
	info["unifiedWindows"] = windows
	return encode(t, event)
}

// TestRunReportsTheShareOfEachWindowUsed pins task 1536's passive observation: a window's used_pct is the share the
// CLI reported for it in percent, rounded to one decimal: the event's own utilization, else its unifiedWindows
// entry's; null when it reported neither (unknown, never 0). Each window is the default pool (no pool named).
// INV-3
func TestRunReportsTheShareOfEachWindowUsed(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		stream := research(t, forSession(beforeResult(t, fixture(t, "structured-ok"),
			usageLine(t, "seven_day", 0.84, 0.5),
			usageLine(t, "five_hour", nil, 1.0249),
			usageLine(t, "seven_day_opus", nil, nil)), "a1"))
		f := fakeClaude(t, replay{stdout: stream})
		cmd, job := jobFixture(t, f, 1)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, "")

		got := state.end.LimitWindows
		eq(t, "reported windows", len(got), 3)
		for i, w := range []struct {
			window string
			used   string
		}{{"seven_day", "84"}, {"five_hour", "102.5"}, {"seven_day_opus", ""}} {
			eq(t, "window name", got[i].Window, w.window)
			if got[i].Pool != nil {
				t.Errorf("%s names pool %q; a Claude window is the default pool", w.window, *got[i].Pool)
			}
			if w.used == "" {
				if got[i].UsedPct != nil {
					t.Errorf("%s used_pct = %s, want null", w.window, *got[i].UsedPct)
				}
				continue
			}
			if got[i].UsedPct == nil {
				t.Fatalf("%s used_pct is null, want %s", w.window, w.used)
			}
			g, gok := new(big.Rat).SetString(string(*got[i].UsedPct))
			e, _ := new(big.Rat).SetString(w.used)
			if !gok || g.Cmp(e) != 0 {
				t.Errorf("%s used_pct = %s, want %s", w.window, *got[i].UsedPct, w.used)
			}
		}
	})
}
