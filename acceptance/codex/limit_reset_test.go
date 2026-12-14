package codex_test

import (
	"bytes"
	"fmt"
	"testing"
	"time"
	_ "time/tzdata" // the reset zone loads wherever the suite runs

	"github.com/Shiftuia/faro/contract"
)

// Task 23752 (AC-2): Codex states a usage limit's reset only in its message's prose, as a local wall-clock time
// naming no zone: "try again at 3:05 PM." when the reset falls on the CLI's own day, "try again at Dec 15th, 2026
// 3:05 PM." otherwise (Codex 0.172.0's formats "%-I:%M %p" and "%b %-d<st|nd|rd|th>, %Y %-I:%M %p"). The limit
// failure records that instant as resets_at, read in the local zone the CLI shares with the turn; a message that
// states no reset ("try again later.", a 429, an exhausted quota) records none, as before.

// resetZone makes the turn's local zone a half-hour offset one, so a reset read in UTC is caught.
func resetZone(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Kolkata")
	must(t, err)
	t.Setenv("TZ", "Asia/Kolkata")
	previous := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = previous })
	return loc
}

// codexClock is how Codex prints at as a reset seen at now: the time alone on the same local day, else the date.
func codexClock(now, at time.Time) string {
	if now.YearDay() == at.YearDay() && now.Year() == at.Year() {
		return at.Format("3:04 PM")
	}
	suffix := "th"
	switch at.Day() {
	case 1, 21, 31:
		suffix = "st"
	case 2, 22:
		suffix = "nd"
	case 3, 23:
		suffix = "rd"
	}
	return at.Format("Jan 2") + suffix + at.Format(", 2006 3:04 PM")
}

// limitResetOf runs one turn replaying stdout and returns its limit failure's resets_at, nil when it names none.
func limitResetOf(t *testing.T, stdout []byte) *time.Time {
	t.Helper()
	f := newFakeCodex(t)
	f.plan(t, turn{stdout: stdout, code: 1})
	got := runTurn(t, codexJob(t, f.root, newAccount(t, f.root)))
	if got.Failure == nil || got.Failure.Class != contract.FailureClassLimit {
		t.Fatalf("failure %+v, want limit", got.Failure)
	}
	if got.Failure.ResetsAt == nil {
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, string(*got.Failure.ResetsAt))
	if err != nil {
		t.Fatalf("resets_at %q is no timestamp: %v", *got.Failure.ResetsAt, err)
	}
	return &at
}

// AC-2: the recorded message's dated reset is the failure's resets_at, read in the turn's local zone.
func TestCodexLimitRecordsTheDatedResetItsMessageStates(t *testing.T) {
	loc := resetZone(t)
	want := time.Date(2026, time.December, 15, 15, 5, 0, 0, loc)
	got := limitResetOf(t, fixture(t, "usage-limit-dated"))
	if got == nil || !got.Equal(want) {
		t.Fatalf("resets_at %v, want %s", got, want.UTC().Format(time.RFC3339))
	}
}

// AC-2: a reset stated as a time of day, as Codex prints one two hours ahead, is that instant: today's when it falls
// today, never a past one, and the dated form when it falls tomorrow.
func TestCodexLimitRecordsTheResetTimeOfDayItsMessageStates(t *testing.T) {
	loc := resetZone(t)
	now := time.Now().In(loc)
	want := now.Add(2 * time.Hour).Truncate(time.Minute)
	stdout := bytes.ReplaceAll(fixture(t, "usage-limit"), []byte("3:05 PM"), []byte(codexClock(now, want)))
	got := limitResetOf(t, stdout)
	if got == nil || !got.Equal(want) {
		t.Fatalf("message %q: resets_at %v, want %s", codexClock(now, want), got, want.UTC().Format(time.RFC3339))
	}
}

// AC-2: a limit whose message states no reset records none, as before: the router's behaviour for it is unchanged.
func TestCodexLimitWithoutAStatedResetRecordsNone(t *testing.T) {
	resetZone(t)
	for _, capture := range []string{"usage-limit-later", "rate-limit-429", "quota-exceeded"} {
		t.Run(capture, func(t *testing.T) {
			if got := limitResetOf(t, fixture(t, capture)); got != nil {
				t.Errorf("resets_at %s from a message that states no reset", fmt.Sprint(got.UTC()))
			}
		})
	}
}
