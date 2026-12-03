package daemon_test

import (
	"database/sql"
	"testing"

	"github.com/Shiftuia/faro/store"
)

// INV-23. A file with no schema objects is empty only while it carries neither
// a fingerprint nor the epoch mark; any other unmarked or unstamped file is
// refused untouched, both by the daemon and by a direct migration.
func TestEmptySQLiteRequiresValidMigrationState(t *testing.T) {
	for _, state := range []struct {
		name string
		seed func(*testing.T, *sql.DB)
	}{
		{"foreign_fingerprint", func(t *testing.T, db *sql.DB) {
			execSQL(t, db, "PRAGMA user_version=42")
		}},
		{"marked_without_fingerprint", func(t *testing.T, db *sql.DB) {
			execSQL(t, db, "PRAGMA application_id=1178686031")
		}},
		{"foreign_application", func(t *testing.T, db *sql.DB) {
			execSQL(t, db, "PRAGMA application_id=7")
		}},
	} {
		t.Run(state.name, func(t *testing.T) {
			t.Run("daemon_preflight", func(t *testing.T) {
				f := newFixture(t)
				db := f.openDB(t, "rwc")
				state.seed(t, db)
				must(t, db.Close())
				before := snapshot(t, f.data)
				stale := staleSocket(t, f.socket)
				p := start(t, faroBinary, f)
				if awaitStartOutcome(t, p, f.socket) {
					p.terminate(t)
					t.Error("daemon started with an invalid empty SQLite migration state")
				} else {
					t.Log(p.refuse(t, exitDeadline))
				}
				assertUnchanged(t, before, snapshot(t, f.data))
				sameSocket(t, f.socket, stale)
			})
			t.Run("direct_migration", func(t *testing.T) {
				f := fixture{data: t.TempDir()}
				db := f.openDB(t, "rwc")
				state.seed(t, db)
				before := snapshot(t, f.data)
				if err := store.MigrateUp(t.Context(), db); err == nil {
					t.Error("MigrateUp accepted an invalid empty SQLite migration state")
				}
				must(t, db.Close())
				assertUnchanged(t, before, snapshot(t, f.data))
			})
		})
	}
}
