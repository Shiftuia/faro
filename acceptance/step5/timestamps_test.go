package step5_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/store"
)

// INV-7
func TestCanonicalTS(t *testing.T) {
	for _, v := range []struct{ wire, stored string }{
		{"0001-01-01T00:00:00Z", "0001-01-01T00:00:00.000000000Z"},
		{"2026-11-26T00:00:00Z", at}, {wireHalf, half}, {"2026-11-26T00:00:00.50Z", half},
		{after, after}, {"9999-12-31T23:59:59.999999999Z", "9999-12-31T23:59:59.999999999Z"},
	} {
		got, err := store.CanonicalTS(v.wire)
		check(t, err)
		equal(t, got, v.stored)
	}
	const digits = "123456789"
	for n := 1; n <= len(digits); n++ {
		fraction := digits[:n]
		got, err := store.CanonicalTS("2026-11-26T00:00:00." + fraction + "Z")
		check(t, err)
		equal(t, got, "2026-11-26T00:00:00."+fraction+strings.Repeat("0", 9-n)+"Z")
	}
	for _, s := range []string{"", "0000-01-01T00:00:00Z", "2026-02-30T00:00:00Z",
		"2026-11-26T00:00:00.1234567890Z", "2026-11-26T00:00:00+00:00",
		"2026-11-26t00:00:00Z", "2026-11-26T00:00:00z", "2026-11-26T00:00:00.Z",
		"2026-11-26T23:59:60Z", "2026-11-26T02:00:00+02:00", " " + at, at + " ",
		"2026-11-26T00:00:00,5Z", at + "\x00", "2026-11-26T00:00:00.abc000000Z"} {
		if _, err := store.CanonicalTS(s); err == nil {
			t.Errorf("accepted invalid timestamp %q", s)
		}
	}
}

func TestBoundQueueTimestamps(t *testing.T) {
	reader, writer := database(t)
	seedWorkType(t, writer)
	for i, ts := range []string{half, after} {
		ev := i + 20
		event(t, writer, ev, "switch.set", at, "{}")
		exec(t, writer, `INSERT INTO switches(id,kind,value_int,cause,actor_kind,actor_id,reason,
			created_at,superseded_at,set_event_id) VALUES(?,'pause',1,'operator','human','maintainer','hold',?,?,?)`,
			id(i+30), at, ts, id(ev))
		command(t, writer, i+40, ts)
	}
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		q := store.New(tx)
		rows, err := q.SwitchRows(t.Context(), wireHalf)
		check(t, err)
		if len(rows) != 1 || rows[0].ID != id(31) {
			t.Errorf("SwitchRows = %+v, want only %s", rows, id(31))
		}
		next, err := q.NextDeadline(t.Context(), wireHalf)
		check(t, err)
		equal(t, next, sql.NullString{String: after, Valid: true})
		cmds, err := q.DispatchableCommands(t.Context(), wireHalf, 10)
		check(t, err)
		if len(cmds) != 1 || cmds[0].ID != id(40) {
			t.Errorf("DispatchableCommands = %+v, want only %s", cmds, id(40))
		}
		return nil
	}))
}

func TestBoundHealthAndMaintenanceTimestamps(t *testing.T) {
	reader, writer := database(t)
	seedWorkType(t, writer)
	// Different thresholds catch an accidental swap of now and day_ago.
	const dayWire = "2026-11-25T00:00:00Z"
	for i, ts := range []string{"2026-11-25T00:00:00.000000000Z", "2026-11-25T00:00:00.000000001Z"} {
		event(t, writer, 20+i, "broker.event_imported", ts, "{}")
	}
	command(t, writer, 30, half)
	command(t, writer, 31, after)
	// LastMaintenance has no timestamp argument. Persist values through the production codec.
	for i, wire := range []string{"2026-11-26T00:00:00.500000001Z", wireHalf, "2026-11-26T00:00:00Z"} {
		ts, err := store.CanonicalTS(wire)
		check(t, err)
		event(t, writer, 40+i, "command.finished", ts, `{"kind":"run_maintenance","ok":true,"result":{"kind":"gc"}}`)
	}
	event(t, writer, 45, "command.finished", "2026-11-27T00:00:00.000000000Z", `{"kind":"run_maintenance","ok":false,"result":{"kind":"gc"}}`)
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		q := store.New(tx)
		counts, err := q.HealthCounts(t.Context(), wireHalf, dayWire)
		check(t, err)
		equal(t, int64(counts.OutboxDue), int64(1))
		equal(t, int64(counts.BrokerWarnings24h), int64(1))
		latest, err := q.LastMaintenance(t.Context())
		check(t, err)
		if len(latest) != 1 || latest[0].Kind != "gc" || latest[0].At != after {
			t.Errorf("LastMaintenance = %+v, want gc at %s", latest, after)
		}
		return nil
	}))
}

func TestBoundInsightTimestamps(t *testing.T) {
	reader, writer := database(t)
	seedWorkType(t, writer)
	task(t, writer, 10, "running", nil)
	for i, ts := range []string{"2026-11-26T00:00:00.499999999Z", half, "2026-11-26T00:00:00.600000000Z", "2026-11-26T00:00:00.600000001Z"} {
		n := i + 20
		run(t, writer, n, 10, "failed", nil, ts)
		exec(t, writer, "UPDATE stage_runs SET running_s=? WHERE id=?", n, id(n))
		event(t, writer, i+30, "task.claimed", ts, `{"stage":"execute","waited_s":1,"wait":{"paused_s":0,"retry_backoff_s":0,"contention_s":1}}`)
		exec(t, writer, "UPDATE events SET task_id=? WHERE id=?", id(10), id(i+30))
	}
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		q := store.New(tx)
		// Distinct endpoints exercise SQL parameter order. Each wire spelling needs
		// normalization at its inclusive boundary.
		const to = "2026-11-26T00:00:00.60Z"
		// Runs without an invocation still give one row each.
		usage, err := q.InsightUsage(t.Context(), wireHalf, to)
		check(t, err)
		if len(usage) != 2 || usage[0].StageRunID != id(21) || usage[1].StageRunID != id(22) {
			t.Errorf("InsightUsage = %+v, want runs %s and %s", usage, id(21), id(22))
		}
		runs, err := q.InsightRunTimes(t.Context(), wireHalf, to)
		check(t, err)
		if len(runs) != 2 || runs[0].RunningS != 21 || runs[1].RunningS != 22 {
			t.Errorf("InsightRunTimes = %+v, want 21 and 22 seconds", runs)
		}
		waits, err := q.InsightWaits(t.Context(), wireHalf, to)
		check(t, err)
		if len(waits) != 1 || waits[0].Decisions != 2 {
			t.Errorf("InsightWaits = %+v, want two decisions", waits)
		}
		failures, err := q.InsightFailureRate(t.Context(), wireHalf, to)
		check(t, err)
		if len(failures) != 1 || failures[0].Runs != 2 {
			t.Errorf("InsightFailureRate = %+v, want two failed runs", failures)
		}
		return nil
	}))
}

func TestTimestampQueriesRejectInvalidParameters(t *testing.T) {
	const bad = "2026-02-30T00:00:00.000000000Z"
	reader, writer := database(t)
	writeTx(t, writer, func(tx *sql.Tx) {
		// With no matching command, no SQLite column constraint can reject the input.
		q := store.New(tx)
		n, err := q.ClaimCommandAttempt(t.Context(), id(99), 0, wireHalf)
		check(t, err)
		equal(t, n, int64(0))
		if _, err := q.ClaimCommandAttempt(t.Context(), id(99), 0, bad); err == nil {
			t.Error("ClaimCommandAttempt accepted invalid date")
		}
	})
	check(t, store.ReadTx(t.Context(), reader, func(tx *sql.Tx) error {
		ctx, q := t.Context(), store.New(tx)
		reject := func(name string, err error) {
			t.Helper()
			if err == nil {
				t.Errorf("%s accepted invalid date", name)
			}
		}
		_, err := q.SwitchRows(ctx, bad)
		reject("SwitchRows", err)
		_, err = q.NextDeadline(ctx, bad)
		reject("NextDeadline", err)
		_, err = q.DispatchableCommands(ctx, bad, 1)
		reject("DispatchableCommands", err)
		for _, args := range [][2]string{{bad, at}, {at, bad}} {
			a, b := args[0], args[1]
			_, err = q.HealthCounts(ctx, a, b)
			reject("HealthCounts", err)
			_, err = q.InsightUsage(ctx, a, b)
			reject("InsightUsage", err)
			_, err = q.InsightRunTimes(ctx, a, b)
			reject("InsightRunTimes", err)
			_, err = q.InsightWaits(ctx, a, b)
			reject("InsightWaits", err)
			_, err = q.InsightFailureRate(ctx, a, b)
			reject("InsightFailureRate", err)
		}
		return nil
	}))
}
