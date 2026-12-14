package agy_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Task 23752 (AC-2): agy states a limit's reset only in its result's error text. The model service's exhaustion
// says how long until the quota resets ("Your quota will reset after 3h12m5s."); that span from the turn's end is
// the limit failure's resets_at and its pool's rejected window's. agy's own "You have exhausted your quota on this
// model." and a 429 state none and record none, as before.

// limitOf runs one gemini turn replaying capture and returns it, failing unless it is a limit.
func limitOf(t *testing.T, capture string) worker.InvocationResult {
	t.Helper()
	f := newFakeAgy(t)
	f.plan(t, turn{stdout: fixture(t, capture), code: 1})
	got := runTurn(t, agyJob(t, f.root, newAccount(t, f.root), geminiModel))
	if got.Failure == nil || got.Failure.Class != contract.FailureClassLimit {
		t.Fatalf("failure %+v, want limit", got.Failure)
	}
	if len(got.LimitWindows) != 1 {
		t.Fatalf("limit windows %+v, want the gemini pool's", got.LimitWindows)
	}
	return got
}

// AC-2: the stated span from the turn's end is the reset of the failure and of the pool's rejected window.
func TestAgyLimitRecordsTheResetItsMessageStates(t *testing.T) {
	span := 3*time.Hour + 12*time.Minute + 5*time.Second
	before := time.Now()
	got := limitOf(t, "capacity-exhausted")
	after := time.Now()
	if got.Failure.ResetsAt == nil {
		t.Fatalf("no resets_at from %q", "Your quota will reset after 3h12m5s.")
	}
	at, err := time.Parse(time.RFC3339Nano, string(*got.Failure.ResetsAt))
	if err != nil {
		t.Fatalf("resets_at %q is no timestamp: %v", *got.Failure.ResetsAt, err)
	}
	if earliest, latest := before.Add(span-time.Second), after.Add(span+time.Second); at.Before(earliest) || at.After(latest) {
		t.Errorf("resets_at %s, want %s after the turn's end (between %s and %s)", at, span, earliest, latest)
	}
	w := got.LimitWindows[0]
	if w.ResetsAt == nil || *w.ResetsAt != *got.Failure.ResetsAt {
		t.Errorf("the pool's window resets at %v, want the failure's %s", w.ResetsAt, *got.Failure.ResetsAt)
	}
}

// AC-2: a limit whose text states no reset records none, on the failure or the window, as before.
func TestAgyLimitWithoutAStatedResetRecordsNone(t *testing.T) {
	for _, capture := range []string{"quota-exhausted", "rate-limited-429"} {
		t.Run(capture, func(t *testing.T) {
			got := limitOf(t, capture)
			if got.Failure.ResetsAt != nil || got.LimitWindows[0].ResetsAt != nil {
				t.Errorf("resets_at %v, window %v from a text that states no reset", got.Failure.ResetsAt, got.LimitWindows[0].ResetsAt)
			}
		})
	}
}
