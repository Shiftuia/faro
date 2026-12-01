package daemon_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/store"
	"golang.org/x/sys/unix"
)

// K-78 and INV-23. An empty Faro schema can only start from an absent ledger
// or the single applied version-zero row that Goose leaves after a down migration.
func TestKfix6RejectsInconsistentGooseLedger(t *testing.T) {
	for _, state := range []struct {
		name, change string
	}{
		{"unapplied_version_one", "INSERT INTO goose_db_version (version_id, is_applied) VALUES (1, 0)"},
		{"empty_ledger", "DELETE FROM goose_db_version"},
		{"duplicate_version_zero", "INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)"},
		{"unapplied_version_zero", "UPDATE goose_db_version SET is_applied=0 WHERE version_id=0"},
	} {
		t.Run(state.name, func(t *testing.T) {
			for _, operation := range []struct {
				name string
				run  func(*testing.T, fixture, string) error
			}{
				{"preflight", func(t *testing.T, _ fixture, path string) error {
					db, err := store.OpenWriter(t.Context(), path)
					if db != nil {
						must(t, db.Close())
					}
					return err
				}},
				{"migrate_up", func(t *testing.T, f fixture, _ string) error {
					db := f.openDB(t, "rw")
					err := store.MigrateUp(t.Context(), db)
					var stamp int64
					must(t, db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&stamp))
					if stamp != 0 {
						t.Errorf("MigrateUp stamped an inconsistent ledger with fingerprint %d", stamp)
					}
					must(t, db.Close())
					return err
				}},
			} {
				t.Run(operation.name, func(t *testing.T) {
					f := fixture{data: t.TempDir()}
					db := f.openDB(t, "rwc")
					seedGooseZero(t, db)
					execSQL(t, db, "PRAGMA user_version=0")
					execSQL(t, db, state.change)
					must(t, db.Close())
					path := filepath.Join(f.data, "faro.db")
					before := snapshot(t, f.data)
					if err := operation.run(t, f, path); err == nil {
						t.Errorf("%s accepted an inconsistent Goose ledger", operation.name)
					}
					assertUnchanged(t, before, snapshot(t, f.data))
				})
			}
		})
	}
}

// K-79 and INV-23. Even a transient sidecar write touches the directory of a
// cleanly closed foreign WAL database.
func TestKfix6PreflightPreservesClosedForeignWAL(t *testing.T) {
	f := fixture{data: t.TempDir()}
	db := f.openDB(t, "rwc")
	execSQL(t, db, "PRAGMA journal_mode=WAL")
	execSQL(t, db, "CREATE TABLE sentinel (value TEXT NOT NULL)")
	execSQL(t, db, "INSERT INTO sentinel VALUES ('foreign schema')")
	execSQL(t, db, "PRAGMA user_version=42")
	must(t, db.Close())

	path := filepath.Join(f.data, "faro.db")
	header := readFile(t, path)
	if len(header) < 20 || header[18] != 2 || header[19] != 2 {
		t.Fatal("closed fixture does not have a WAL-mode SQLite header")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		assertMissing(t, path+suffix)
	}
	// A fixed directory mtime catches create-and-remove even on a filesystem
	// with coarse timestamps. This directory is used only for the original DB.
	old := time.Unix(1, 0)
	must(t, os.Chtimes(f.data, old, old))
	before := snapshot(t, f.data)
	writer, err := store.OpenWriter(t.Context(), path)
	if writer != nil {
		must(t, writer.Close())
	}
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "fingerprint") {
		t.Errorf("preflight must refuse the foreign WAL database by fingerprint, got %v", err)
	}
	after := snapshot(t, f.data)
	if !before[f.data].ModTime().Equal(after[f.data].ModTime()) {
		t.Error("preflight changed the original WAL database directory, even if sidecars were removed before it returned")
	}
	delete(before, f.data)
	delete(after, f.data)
	assertUnchanged(t, before, after)
}

// K-80 and INV-23. Hold the private copy at the rollback journal so that a
// change to a regular WAL file is ordered before the copy can finish.
func TestKfix6PreflightRejectsChangingSidecar(t *testing.T) {
	for _, change := range []string{"disappears", "grows"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			path := filepath.Join(f.data, "faro.db")
			wal, journal := path+"-wal", path+"-journal"
			original, updated := stageCopyRaceWAL(t, f)
			put(t, wal, original)
			stale := staleSocket(t, f.socket)
			must(t, unix.Mkfifo(journal, 0600))
			p := start(t, faroBinary, f)
			gate := awaitJournalCopy(t, p, journal)
			if gate == nil {
				sameSocket(t, f.socket, stale)
				return
			}

			switch change {
			case "disappears":
				must(t, os.Remove(wal))
			case "grows":
				put(t, wal, updated)
			}
			// The copy already holds the FIFO open. Remove its pathname so
			// SQLite can open the original file if preflight lets it through.
			must(t, os.Remove(journal))
			before := snapshot(t, f.data)
			must(t, gate.Close())
			if awaitStartOutcome(t, p, f.socket) {
				p.terminate(t)
				t.Fatalf("preflight served a database after its WAL %s during the private copy", change)
			}
			diagnostic := strings.ToLower(p.refuse(t, exitDeadline))
			if !containsAny(diagnostic, "sidecar", "-wal", "inspect", "preflight", "snapshot") {
				t.Errorf("expected a preflight copy refusal, got %s", diagnostic)
			}
			assertUnchanged(t, before, snapshot(t, f.data))
			sameSocket(t, f.socket, stale)
		})
	}
}

func stageCopyRaceWAL(t *testing.T, f *fixture) (original, updated []byte) {
	t.Helper()
	db, _ := f.seedDB(t)
	must(t, db.Close()) // Checkpoint the Faro schema before staging WAL changes.
	source := fixture{data: t.TempDir()}
	copySQLiteFiles(t, f.data, source.data, nil)
	db = source.openDB(t, "rw")
	execSQL(t, db, "PRAGMA wal_autocheckpoint=0")
	seedInterrupted(t, db)
	wal := filepath.Join(source.data, "faro.db-wal")
	original = readFile(t, wal)
	execSQL(t, db, "UPDATE outbox SET attempts=4 WHERE id=?", interruptedCommand)
	updated = readFile(t, wal)
	if len(updated) <= len(original) {
		t.Fatalf("committed WAL did not grow: %d to %d bytes", len(original), len(updated))
	}
	return original, updated
}

func awaitJournalCopy(t *testing.T, p *child, journal string) *os.File {
	t.Helper()
	deadline := time.NewTimer(startDeadline)
	defer deadline.Stop()
	poll := time.NewTicker(15 * time.Millisecond)
	defer poll.Stop()
	for {
		fd, err := unix.Open(journal, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			gate := os.NewFile(uintptr(fd), journal)
			t.Cleanup(func() { _ = gate.Close() })
			return gate
		}
		if !errors.Is(err, unix.ENXIO) {
			t.Fatal(err)
		}
		select {
		case <-p.done:
			// A preflight that refuses the non-regular journal safely exits
			// before the test can use it to hold a copy open.
			diagnostic := strings.ToLower(p.refuse(t, exitDeadline))
			if !containsAny(diagnostic, "journal", "sidecar", "recovery", "non-regular") {
				t.Fatalf("preflight exited before reaching the journal copy: %s", diagnostic)
			}
			return nil
		case <-deadline.C:
			t.Fatal("preflight did not open or refuse the journal")
		case <-poll.C:
		}
	}
}
