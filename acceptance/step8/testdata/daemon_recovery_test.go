package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
)

// K-63. A failure in the worker's startup read must occur before the bind
// callback. Retain the writer's startup schema and requeue path.
func TestWorkerRecoveryPrecedesBind(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, err := store.OpenWriter(ctx, filepath.Join(t.TempDir(), "faro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.MigrateUp(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "ALTER TABLE outbox RENAME COLUMN stage_run_id TO inaccessible_run_id"); err != nil {
		t.Fatal(err)
	}

	attemptedBind := false
	bind := func(context.Context, *engine.Engine) (loop, error) {
		attemptedBind = true
		return func(ctx context.Context) error { return ctx.Err() }, nil
	}
	cfg := contract.Config{Broker: contract.ConfigBrokerFake}
	deps := worker.Dependencies{Now: time.Now}
	err = runDaemon(ctx, db, cfg, "", nil, deps, bind)
	if err == nil || !strings.Contains(err.Error(), "ended runs") || !strings.Contains(err.Error(), "stage_run_id") {
		t.Fatalf("want the worker recovery query error, got %v", err)
	}
	if attemptedBind {
		t.Error("daemon began binding before worker recovery failed")
	}
}
