package step7_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/store"
)

// INV-23: migrating a current database again changes nothing, and startup
// then requeues the interrupted dispatch as usual.
func TestStartupRequeuesOnACurrentSchema(t *testing.T) {
	f := setup(t, time.Now)
	cmd := f.admit(t, "current-schema")
	equal(t, value[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd.ID), "dispatched")
	must(t, store.MigrateUp(t.Context(), f.peer))
	must(t, f.engine.Startup(t.Context()))
	equal(t, value[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd.ID), "pending")
}
