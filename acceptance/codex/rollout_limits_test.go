package codex_test

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// rollout is a rollout capture under testdata/codex: the lines the CLI appends to a thread's
// rollout during a turn, its token_count snapshots among them.
func rollout(t *testing.T, name string) string {
	t.Helper()
	return string(read(t, filepath.Join("..", "..", "testdata", "codex", name+".rollout.jsonl")))
}

// wantWindow is one usage window a turn must report: its name, status, share used and reset.
type wantWindow struct {
	name   string
	status contract.LimitWindowStatus
	pct    float64
	resets string
}

// expectWindows checks that got holds exactly the windows in want, whatever their order.
func expectWindows(t *testing.T, got []contract.LimitWindow, want ...wantWindow) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("windows %+v, want %d: %+v", got, len(want), want)
	}
	for _, w := range want {
		found := false
		for _, g := range got {
			if string(g.Window) != w.name {
				continue
			}
			found = true
			if g.Status == nil || *g.Status != w.status {
				t.Errorf("window %s status %v, want %s", w.name, g.Status, w.status)
			}
			if g.UsedPct == nil {
				t.Errorf("window %s has no used_pct, want %v", w.name, w.pct)
			} else if pct, err := strconv.ParseFloat(string(*g.UsedPct), 64); err != nil || pct != w.pct {
				t.Errorf("window %s used_pct %q, want %v", w.name, *g.UsedPct, w.pct)
			}
			if g.ResetsAt == nil {
				t.Errorf("window %s names no reset, want %s", w.name, w.resets)
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, string(*g.ResetsAt))
			if err != nil || !at.Equal(mustTime(t, w.resets)) {
				t.Errorf("window %s resets_at %q, want %s", w.name, *g.ResetsAt, w.resets)
			}
		}
		if !found {
			t.Errorf("no window %s in %+v", w.name, got)
		}
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	must(t, err)
	return at
}

// Task 15832: the Codex CLI's rate limits reach faro from the token_count snapshots the turn
// records in its thread's rollout (`codex exec --json` carries none on stdout): the primary
// (300 minute) window becomes five_hour and the secondary (10080 minute) window seven_day, as
// the Claude CLI names them, each with the share used and its reset from the turn's last
// snapshot, allowed below 100 %.
func TestCodexRolloutRateLimitsBecomeWindows(t *testing.T) {
	f := newFakeCodex(t)
	job := codexJob(t, f.root, newAccount(t, f.root))
	ok := succeed(t, researchBody(t))
	ok.transcript = rollout(t, "rate-limits")
	f.plan(t, ok)
	got := runTurn(t, job)
	if got.Failure != nil || got.Result == nil {
		t.Fatalf("turn failure %+v, result %v", got.Failure, got.Result)
	}
	expectWindows(t, got.LimitWindows,
		wantWindow{"five_hour", contract.LimitWindowStatusAllowed, 12.5, "2026-12-06T22:30:00Z"},
		wantWindow{"seven_day", contract.LimitWindowStatusAllowed, 41, "2026-12-10T06:00:00Z"},
	)
	if len(got.Warnings) != 0 {
		t.Errorf("warnings %+v: the Codex CLI warns of no window", got.Warnings)
	}
}

// Task 15832: a turn the usage limit stopped is still the limit failure, and the window it used
// up, at 100 %, reads rejected with its reset; the other keeps its share.
func TestCodexRolloutWindowAtItsLimitIsRejected(t *testing.T) {
	f := newFakeCodex(t)
	job := codexJob(t, f.root, newAccount(t, f.root))
	f.plan(t, turn{stdout: fixture(t, "usage-limit"), code: 1, transcript: rollout(t, "limit-reached")})
	got := runTurn(t, job)
	if got.Failure == nil || got.Failure.Class != contract.FailureClassLimit {
		t.Fatalf("failure %+v, want limit", got.Failure)
	}
	expectWindows(t, got.LimitWindows,
		wantWindow{"five_hour", contract.LimitWindowStatusRejected, 100, "2026-12-06T20:15:00Z"},
		wantWindow{"seven_day", contract.LimitWindowStatusAllowed, 57, "2026-12-12T00:00:00Z"},
	)
}

// Task 15832: only what this turn appended to the rollout is its observation. A resumed thread
// whose earlier turn recorded a snapshot, while this one recorded none, reports no window: an
// old snapshot is never passed off as a fresh one.
func TestCodexResumeReportsOnlyItsOwnSnapshots(t *testing.T) {
	f := newFakeCodex(t)
	job := codexJob(t, f.root, newAccount(t, f.root))
	first := succeed(t, researchBody(t))
	first.transcript = rollout(t, "rate-limits")
	f.plan(t, first)
	f.plan(t, succeed(t, researchBody(t)))
	if got := runTurn(t, job); len(got.LimitWindows) != 2 {
		t.Fatalf("first turn windows %+v, want five_hour and seven_day", got.LimitWindows)
	}
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: threadOf(1)}
	got := runTurn(t, job)
	if got.Failure != nil || got.SessionID == nil || *got.SessionID != threadOf(1) {
		t.Fatalf("resume: failure %+v, session %v", got.Failure, got.SessionID)
	}
	if len(got.LimitWindows) != 0 {
		t.Errorf("resumed turn reported %+v from the earlier turn's snapshot", got.LimitWindows)
	}
}
