package step7_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/store"
	"github.com/pressly/goose/v3"
)

// INV-23
func TestStartupChecksSchemaAtGooseVersionOne(t *testing.T) {
	t.Run("current schema", func(t *testing.T) {
		f := setup(t, time.Now)
		cmd := f.admit(t, "current-schema")
		equal(t, value[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd.ID), "dispatched")
		must(t, store.MigrateUp(t.Context(), f.peer))
		must(t, f.engine.Startup(t.Context()))
		equal(t, value[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", cmd.ID), "pending")
	})

	t.Run("pre-7e schema", func(t *testing.T) {
		// This is the actual version 1 that could not store hostres_history_reset.
		// Apply it with Goose to give the old database the same version ledger.
		f := setupWithMigration(t, time.Now, func(ctx context.Context, db *sql.DB) error {
			legacy, err := goose.NewProvider(goose.DialectSQLite3, db, os.DirFS("testdata/pre-7e"))
			if err != nil {
				return err
			}
			if _, err := legacy.Up(ctx); err != nil {
				return err
			}
			version, err := legacy.GetDBVersion(ctx)
			must(t, err)
			equal(t, version, int64(1))
			return nil
		})
		commandID := id(2)
		exec(t, f.db, `INSERT INTO outbox(id, kind, caused_by_event, payload_json, state, attempts, created_at, dispatched_at)
VALUES(?, 'send_notification', ?, '{}', 'dispatched', 1, ?, ?)`, commandID, id(1), stamp, stamp)
		const schemaQuery = `SELECT group_concat(sql, char(10)) FROM (SELECT sql FROM sqlite_schema ORDER BY name)`
		before := value[string](t, f.peer, schemaQuery)
		equal(t, strings.Contains(before, "'hostres_history_reset'"), false)
		equal(t, value[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", commandID), "dispatched")

		err := store.MigrateUp(t.Context(), f.db)
		if err == nil {
			err = f.engine.Startup(t.Context())
		}
		if err == nil {
			t.Error("startup accepted a pre-7e database already marked as version 1")
		}
		equal(t, value[string](t, f.peer, "SELECT state FROM outbox WHERE id=?", commandID), "dispatched")
		if after := value[string](t, f.peer, schemaQuery); after != before {
			t.Error("startup changed the old schema")
		}
	})
}
