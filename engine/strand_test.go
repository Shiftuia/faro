package engine

import (
	"database/sql"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/store"
)

func rejectedWindow(account, name, observed, resets string) store.QuotaWindow {
	return store.QuotaWindow{
		AccountID: account, Pool: "default", WindowName: name, Status: sql.NullString{String: "rejected", Valid: true},
		ResetsAt: sql.NullString{String: resets, Valid: true}, ObservedAt: observed,
	}
}

// An account inside a rejected window is exhausted from when the window was
// observed until its reset; another account, or the time after the reset, is not.
func TestExhaustedSinceLastsUntilTheReset(t *testing.T) {
	observed := "2026-12-13T01:00:00.000000000Z"
	rows := []store.QuotaWindow{
		rejectedWindow("a", "five_hour", observed, "2026-12-13T03:00:00.000000000Z"),
		rejectedWindow("a", "seven_day", "2026-12-13T01:10:00.000000000Z", "2026-12-14T03:00:00.000000000Z"),
	}
	at := func(s string) time.Time { return mustTime(t, s) }
	since, ok, err := exhaustedSince(rows, "a", at("2026-12-13T02:00:00Z"))
	if err != nil || !ok || !since.Equal(at(observed)) {
		t.Errorf("before the reset: since %v ok %v err %v, want %s", since, ok, err, observed)
	}
	since, ok, _ = exhaustedSince(rows, "a", at("2026-12-13T03:00:00Z"))
	if !ok || !since.Equal(at("2026-12-13T01:10:00Z")) {
		t.Errorf("only the weekly window left: since %v ok %v", since, ok)
	}
	if _, ok, _ := exhaustedSince(rows, "b", at("2026-12-13T02:00:00Z")); ok {
		t.Errorf("an account with no window is exhausted")
	}
	if _, ok, _ := exhaustedSince(rows[:1], "a", at("2026-12-13T03:00:00Z")); ok {
		t.Errorf("the account is exhausted at its reset")
	}
}

// An account is off since the oldest active switch that turns it, or its
// whole CLI, off; a lifted switch counts for nothing.
func TestOffSinceIsTheOldestActiveSwitch(t *testing.T) {
	on, off := 0, 1
	snap := queue.Snapshot{
		Config: contract.Config{Routing: contract.ConfigRouting{Accounts: []contract.Account{{ID: "a", CLI: "claude"}}}},
		Switches: []ops.Switch{
			{Kind: contract.SwitchKindCLIOff, Subject: "claude", Value: &off, CreatedAt: "2026-12-13T02:00:00.000000000Z"},
			{Kind: contract.SwitchKindAccountOff, Subject: "a", Value: &off, CreatedAt: "2026-12-13T03:00:00.000000000Z"},
			{Kind: contract.SwitchKindAccountOff, Subject: "b", Value: &off, CreatedAt: "2026-12-13T01:00:00.000000000Z"},
			{Kind: contract.SwitchKindAccountOff, Subject: "a", Value: &on, CreatedAt: "2026-12-13T00:00:00.000000000Z"},
		},
	}
	if got := offSince(snap, "a"); !got.Equal(mustTime(t, "2026-12-13T02:00:00Z")) {
		t.Errorf("off since %v, want 02:00", got)
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}
