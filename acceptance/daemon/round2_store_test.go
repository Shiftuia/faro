package daemon_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/store"
	"github.com/pressly/goose/v3"
)

// K-62 and INV-23. A preflight read of a foreign database must preserve the
// main file and its sidecars, even when a writable connection would recover it.
func TestServePreservesForeignSQLiteSidecars(t *testing.T) {
	for _, mode := range []string{"hot_rollback", "uncheckpointed_wal"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			source := fixture{data: t.TempDir()}
			db := source.openDB(t, "rwc")
			var sidecars []string
			switch mode {
			case "hot_rollback":
				stageHotRollback(t, db, filepath.Join(source.data, "faro.db"))
				sidecars = []string{"-journal"}
			case "uncheckpointed_wal":
				execSQL(t, db, "PRAGMA journal_mode=WAL")
				execSQL(t, db, "PRAGMA wal_autocheckpoint=0")
				execSQL(t, db, "CREATE TABLE sentinel (value TEXT NOT NULL)")
				execSQL(t, db, "INSERT INTO sentinel VALUES ('committed in WAL')")
				sidecars = []string{"-wal", "-shm"}
			}
			// Copy the live files while SQL is idle. The copies have the same
			// on-disk state with none of the source's database locks.
			copySQLiteFiles(t, source.data, f.data, sidecars)
			checkForeignRecoveryFixture(t, f.data, mode, sidecars)
			before := snapshot(t, f.data)
			stale := staleSocket(t, f.socket)
			p := start(t, faroBinary, f)
			if awaitStartOutcome(t, p, f.socket) {
				p.terminate(t)
				t.Error("daemon published a listener for a foreign SQLite database")
			} else {
				t.Log(p.refuse(t, exitDeadline))
			}
			assertUnchanged(t, before, snapshot(t, f.data))
			sameSocket(t, f.socket, stale)
		})
	}
}

func stageHotRollback(t *testing.T, db *sql.DB, path string) {
	t.Helper()
	execSQL(t, db, "PRAGMA journal_mode=DELETE")
	execSQL(t, db, "PRAGMA synchronous=FULL")
	execSQL(t, db, "PRAGMA cache_size=5")
	execSQL(t, db, "CREATE TABLE sentinel (value BLOB NOT NULL)")
	execSQL(t, db, `WITH RECURSIVE rows(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM rows WHERE n<64)
		INSERT INTO sentinel SELECT zeroblob(4096) FROM rows`)
	committed := digest(readFile(t, path))
	tx, err := db.BeginTx(t.Context(), nil)
	must(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	_, err = tx.ExecContext(t.Context(), "UPDATE sentinel SET value=CAST(X'01' || zeroblob(4095) AS BLOB)")
	must(t, err)
	if digest(readFile(t, path)) == committed {
		t.Fatal("rollback fixture did not spill any uncommitted pages to the main file")
	}
}

func copySQLiteFiles(t *testing.T, from, to string, sidecars []string) {
	t.Helper()
	for _, suffix := range append([]string{""}, sidecars...) {
		name := "faro.db" + suffix
		put(t, filepath.Join(to, name), readFile(t, filepath.Join(from, name)))
	}
}

func checkForeignRecoveryFixture(t *testing.T, from, mode string, sidecars []string) {
	t.Helper()
	control := fixture{data: t.TempDir()}
	copySQLiteFiles(t, from, control.data, sidecars)
	path := filepath.Join(control.data, "faro.db")
	before := digest(readFile(t, path))
	db := control.openDB(t, "rw")
	query, want := "SELECT value FROM sentinel", "committed in WAL"
	if mode == "hot_rollback" {
		query, want = "SELECT hex(substr(value, 1, 1)) FROM sentinel ORDER BY rowid LIMIT 1", "00"
	}
	var got string
	must(t, db.QueryRowContext(t.Context(), query).Scan(&got))
	must(t, db.Close())
	if got != want || digest(readFile(t, path)) == before {
		t.Fatalf("%s fixture did not recover on a writable open and close, read %q, want %q", mode, got, want)
	}
	for _, suffix := range sidecars {
		assertMissing(t, path+suffix)
	}
}

// K-62 and INV-23. A foreign stamp or a nonzero Goose version must override
// the empty-schema shortcut, both at daemon preflight and at migration.
func TestEmptySQLiteRequiresValidMigrationState(t *testing.T) {
	for _, state := range []struct {
		name, diagnostic string
		seed             func(*testing.T, *sql.DB)
	}{
		{"foreign_fingerprint", "fingerprint", func(t *testing.T, db *sql.DB) {
			execSQL(t, db, "PRAGMA user_version=42")
		}},
		{"foreign_fingerprint_with_goose_zero", "fingerprint", func(t *testing.T, db *sql.DB) {
			seedGooseZero(t, db)
			execSQL(t, db, "PRAGMA user_version=42")
		}},
		{"goose_version_one_without_schema", "", func(t *testing.T, db *sql.DB) {
			seedGooseZero(t, db)
			execSQL(t, db, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (1, 1)")
			execSQL(t, db, "PRAGMA user_version=0")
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
					got := p.refuse(t, exitDeadline)
					if state.diagnostic != "" && !strings.Contains(strings.ToLower(got), state.diagnostic) {
						t.Errorf("wanted %q in the SQLite refusal, got %s", state.diagnostic, got)
					}
				}
				assertUnchanged(t, before, snapshot(t, f.data))
				sameSocket(t, f.socket, stale)
			})
			t.Run("direct_migration", func(t *testing.T) {
				f := fixture{data: t.TempDir()}
				db := f.openDB(t, "rwc")
				state.seed(t, db)
				before := snapshot(t, f.data)
				err := store.MigrateUp(t.Context(), db)
				if err == nil {
					t.Error("MigrateUp accepted an invalid empty SQLite migration state")
				} else if state.diagnostic != "" && !strings.Contains(strings.ToLower(err.Error()), state.diagnostic) {
					t.Errorf("wanted %q in the migration refusal, got %v", state.diagnostic, err)
				}
				must(t, db.Close())
				assertUnchanged(t, before, snapshot(t, f.data))
			})
		})
	}
}

// A legitimate round trip leaves the Goose ledger at migration version zero
// and retains the build's SQLite fingerprint. That file can still be opened.
func TestServeMigratesGooseVersionZero(t *testing.T) {
	for _, state := range []string{"unstamped_retry", "down_migrated"} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t)
			db := f.openDB(t, "rwc")
			seedGooseZero(t, db)
			if state == "unstamped_retry" {
				execSQL(t, db, "PRAGMA user_version=0")
			}
			must(t, db.Close())
			p := start(t, faroBinary, f)
			p.awaitUnix(t, f.socket)
			p.terminate(t)
		})
	}
}

func seedGooseZero(t *testing.T, db *sql.DB) {
	t.Helper()
	must(t, store.MigrateUp(t.Context(), db))
	must(t, store.MigrateDown(t.Context(), db))
	var version int
	must(t, db.QueryRowContext(t.Context(), "SELECT max(version_id) FROM "+goose.DefaultTablename).Scan(&version))
	if version != 0 {
		t.Fatalf("fixture Goose version = %d, want zero", version)
	}
}
