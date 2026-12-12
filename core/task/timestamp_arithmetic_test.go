package task

import (
	"math"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// A computed time stays inside the contract's 0001..9999 range: an addition past its last second, or one that would
// overflow on the way, is an error and never a wrapped or clamped time; the last second itself is reachable.
func TestAddSecondsCheckedFailsClosedPastTheContractRange(t *testing.T) {
	base := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	last := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	room := int(last.Unix() - base.Unix())
	for _, secs := range []int{math.MaxInt64, math.MaxInt64 / 2, room + 1, -1} {
		if got, err := addSecondsChecked(base, secs); err == nil || got != "" {
			t.Errorf("%d s: %q, err %v; want an error and no time", secs, got, err)
		}
	}
	if got, err := addSecondsChecked(base, room); err != nil || got != formatUTC(last) {
		t.Fatalf("%d s (the last valid second): %q, err %v; want %s", room, got, err, formatUTC(last))
	}
}

// A backoff past the contract's range fails the end closed instead of storing a retry_after.
func TestABackoffPastTheContractRangeFailsClosed(t *testing.T) {
	env := testEnv(t, false)
	env.Config.Retry.TransientBackoffS = []int{math.MaxInt64, 300}
	d := newApplyDriver(t, env)
	d.failClosed(d.endedFailed(d.startedExecute(), contract.FailureClassTransient, nil))
}
