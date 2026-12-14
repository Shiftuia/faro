package engine

import (
	"database/sql"
	"strings"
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
	since, ok, err := exhaustedSince(rows, nil, "a", at("2026-12-13T02:00:00Z"))
	if err != nil || !ok || !since.Equal(at(observed)) {
		t.Errorf("before the reset: since %v ok %v err %v, want %s", since, ok, err, observed)
	}
	since, ok, _ = exhaustedSince(rows, nil, "a", at("2026-12-13T03:00:00Z"))
	if !ok || !since.Equal(at("2026-12-13T01:10:00Z")) {
		t.Errorf("only the weekly window left: since %v ok %v", since, ok)
	}
	if _, ok, _ := exhaustedSince(rows, nil, "b", at("2026-12-13T02:00:00Z")); ok {
		t.Errorf("an account with no window is exhausted")
	}
	if _, ok, _ := exhaustedSince(rows[:1], nil, "a", at("2026-12-13T03:00:00Z")); ok {
		t.Errorf("the account is exhausted at its reset")
	}
}

// A rejection observed before the account's last successful turn no longer exhausts it; one observed after does.
func TestExhaustedSinceIgnoresARejectionASuccessSupersedes(t *testing.T) {
	rows := []store.QuotaWindow{rejectedWindow("a", "five_hour", "2026-12-13T01:00:00.000000000Z", "2026-12-13T03:00:00.000000000Z")}
	now := mustTime(t, "2026-12-13T02:00:00Z")
	for _, c := range []struct {
		name, success string
		exhausted     bool
	}{
		{"no success", "", true},
		{"success before the rejection", "2026-12-13T00:30:00.000000000Z", true},
		{"success after the rejection", "2026-12-13T01:30:00.000000000Z", false},
	} {
		_, ok, err := exhaustedSince(rows, map[string]string{"a": c.success}, "a", now)
		if err != nil || ok != c.exhausted {
			t.Errorf("%s: exhausted %v err %v, want %v", c.name, ok, err, c.exhausted)
		}
	}
}

// The last-success lookup is one seek of its partial index, so a notification pass costs the same over any history.
func TestLastSuccessLookupUsesItsIndex(t *testing.T) {
	db := historyDB(t, storedDeclaration(t, func(_, _ map[string]any) {}))
	rows, err := db.QueryContext(t.Context(), `EXPLAIN QUERY PLAN SELECT CAST(COALESCE(max(s.ended_at), '') AS TEXT) FROM stage_runs s WHERE s.state = 'succeeded' AND s.account_id = 'a'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if !strings.Contains(plan, "stage_runs_last_success") || strings.Contains(plan, "SCAN") {
		t.Errorf("plan %q does not seek stage_runs_last_success", plan)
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
