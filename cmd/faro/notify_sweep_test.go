package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

// With the agent sink gone from config and no adapter built for it or chat,
// notifyServing still ends a row left pending for it failed(rejected): no
// sink will ever claim it again, so it must never wait for one.
func TestNotifyServingSweepsAnUnconfiguredSinkWithNoAdapterAtAll(t *testing.T) {
	ctx := t.Context()
	db, err := store.OpenWriter(ctx, filepath.Join(t.TempDir(), "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.MigrateUp(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"alert.raised", "command.finished"} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO ref_event_kinds(value, origin, added_seq) VALUES (?, 'fixture', 1)`, kind); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"disk_low", "notification_failed"} {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO ref_alert_kinds(value, origin, added_seq) VALUES (?, 'fixture', 1)`, kind); err != nil {
			t.Fatal(err)
		}
	}
	now := func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) }

	queuing := contract.Config{
		Notify: contract.ConfigNotify{Agent: &contract.ConfigNotifyAgent{Target: "agent"}},
		Retry:  contract.ConfigRetry{TransientBackoffS: []int{60}},
	}
	queuingWriter := engine.New(db, queuing, staticRoles(string(zeroRevision)), now, nil)
	if err := queuingWriter.Startup(ctx); err != nil {
		t.Fatal(err)
	}
	if err := queuingWriter.RaiseAlert(ctx, contract.AlertKindDiskLow, "run-root"); err != nil {
		t.Fatal(err)
	}

	// The owner removes notify.agent and restarts with no sink configured at all.
	restarted := contract.Config{Retry: contract.ConfigRetry{TransientBackoffS: []int{60}}}
	writer := engine.New(db, restarted, staticRoles(string(zeroRevision)), now, nil)
	if err := writer.Startup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := notifyServing(db, restarted, dispatch.Sinks{}, now)(ctx, writer); err != nil {
		t.Fatalf("notifyServing: %v", err)
	}

	var state, code string
	row := db.QueryRowContext(ctx, `SELECT o.state, coalesce(json_extract(e.payload_json,'$.error.code'),'') FROM outbox o
		JOIN events e ON e.id = o.result_event_id WHERE o.kind = 'send_notification'`)
	if err := row.Scan(&state, &code); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || code != "rejected" {
		t.Fatalf("send_notification row = %s/%s, want failed/rejected", state, code)
	}
}
