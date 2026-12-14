package epoch2_test

import (
	"database/sql"
	"io/fs"
	"maps"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/store"
)

// INV-23: an empty file gets every migration and the epoch mark; nothing is copied, as there is nothing to keep.
func TestFreshDatabaseIsEpochTwo(t *testing.T) {
	path, backups := dataDir(t)
	must(t, migrate(t, path, db.Migrations(), backups))
	fresh := stateOf(t, path)
	equal(t, fresh.application, int64(faroApplicationID))
	if fresh.version == 0 {
		t.Fatal("a migrated database carries no fingerprint")
	}
	for _, table := range []string{"ref_event_kinds", "ref_alert_kinds", "ref_stage_kinds", "ref_failure_classes",
		"ref_clis", "ref_efforts", "ref_outcome_codes", "result_schemas", "result_routing_keys"} {
		if !strings.Contains(fresh.schema, "table "+table+" ") {
			t.Errorf("no %s table", table)
		}
	}
	if strings.Contains(fresh.schema, "goose") {
		t.Error("a migration ledger beside the fingerprint")
	}
	equal(t, len(backupsIn(t, backups)), 0)

	must(t, migrate(t, path, db.Migrations(), backups))
	equal(t, stateOf(t, path), fresh)
	equal(t, len(backupsIn(t, backups)), 0)

	other, _ := dataDir(t)
	must(t, migrate(t, other, db.Migrations(), backups))
	equal(t, stateOf(t, other), fresh)
}

// INV-23: a pending migration runs once, after a restore-checked copy of the database as it was.
func TestAdditiveMigrationRunsOnceAfterABackup(t *testing.T) {
	path, backups := dataDir(t)
	must(t, migrate(t, path, migrations(t, nil), backups))
	w, err := store.OpenWriter(t.Context(), path)
	must(t, err)
	_, err = w.ExecContext(t.Context(), "INSERT INTO ref_efforts (value, origin, added_seq) VALUES ('kept', 'test', 1)")
	must(t, err)
	must(t, w.Close())
	before := stateOf(t, path)

	set := migrations(t, map[string]string{"0002_notes.sql": notes})
	must(t, migrate(t, path, set, backups))
	after := stateOf(t, path)
	if !strings.Contains(after.schema, "table test_notes ") || after.version == before.version {
		t.Fatalf("0002 not applied and stamped: version %d -> %d", before.version, after.version)
	}
	equal(t, after.application, int64(faroApplicationID))
	copies := backupsIn(t, backups)
	if len(copies) != 1 {
		t.Fatalf("backups = %v, want exactly one copy", copies)
	}
	saved := stateOf(t, copies[0])
	equal(t, saved, before)
	kept := inspect(t, copies[0])
	equal(t, scalar[string](t, kept, "PRAGMA integrity_check"), "ok")
	equal(t, scalar[int](t, kept, "SELECT count(*) FROM ref_efforts WHERE value = 'kept'"), 1)

	// A restart finds nothing pending: no second copy, no change.
	must(t, migrate(t, path, set, backups))
	equal(t, stateOf(t, path), after)
	equal(t, len(backupsIn(t, backups)), 1)
}

// INV-23: a migration commits whole or not at all, so a stop between the copy and the commit leaves the
// previous schema and its fingerprint, and the next start resumes at that migration.
func TestInterruptedMigrationLeavesThePreviousSchema(t *testing.T) {
	path, backups := dataDir(t)
	must(t, migrate(t, path, migrations(t, map[string]string{"0002_notes.sql": notes}), backups))
	w, err := store.OpenWriter(t.Context(), path)
	must(t, err)
	_, err = w.ExecContext(t.Context(), "INSERT INTO test_notes (body) VALUES ('kept')")
	must(t, err)
	must(t, w.Close())
	before := stateOf(t, path)

	broken := migrations(t, map[string]string{"0002_notes.sql": notes, "0003_more.sql": breaksAt2})
	if err := migrate(t, path, broken, backups); err == nil {
		t.Fatal("a migration failing after its first statement was reported applied")
	}
	equal(t, stateOf(t, path), before)
	if len(backupsIn(t, backups)) == 0 {
		t.Error("no copy was taken before the pending migration")
	}

	must(t, migrate(t, path, migrations(t, map[string]string{"0002_notes.sql": notes, "0003_more.sql": more}), backups))
	after := stateOf(t, path)
	if !strings.Contains(after.schema, "table test_more ") || after.version == before.version {
		t.Fatal("the next start did not resume at 0003")
	}
	h := inspect(t, path)
	equal(t, scalar[int](t, h, "SELECT count(*) FROM test_notes WHERE body = 'kept'"), 1)
}

// INV-23: a database whose fingerprint is no prefix of the build's set is refused untouched: one an applied
// migration was edited under, and one a newer build migrated further.
func TestUnknownFingerprintIsRefusedUntouched(t *testing.T) {
	two := map[string]string{"0002_notes.sql": notes}
	for name, set := range map[string]map[string]string{
		"edited applied migration": {"0002_notes.sql": "-- edited\n" + notes},
		"newer database":           nil,
	} {
		t.Run(name, func(t *testing.T) {
			path, backups := dataDir(t)
			must(t, migrate(t, path, migrations(t, two), backups))
			before := files(t, path)
			if err := migrate(t, path, migrations(t, set), backups); err == nil {
				t.Fatal("startup accepted a fingerprint outside the build's migrations")
			}
			if !maps.Equal(files(t, path), before) {
				t.Error("the refused database changed")
			}
			equal(t, len(backupsIn(t, backups)), 0)
		})
	}
}

// INV-23: a database that predates epoch 2 or is not Faro's is refused before any write, naming the runbook;
// its file and sidecars stay byte-identical.
func TestPreEpochDatabaseIsRefusedNamingTheRunbook(t *testing.T) {
	foreign := func(t *testing.T, application string) string {
		path, _ := dataDir(t)
		h, err := sql.Open("sqlite", path)
		must(t, err)
		for _, q := range []string{"PRAGMA journal_mode=DELETE", "PRAGMA application_id=" + application,
			"CREATE TABLE sentinel (value TEXT NOT NULL)", "INSERT INTO sentinel VALUES ('keep')"} {
			_, err := h.ExecContext(t.Context(), q)
			must(t, err)
		}
		must(t, h.Close())
		return path
	}
	for name, build := range map[string]func(t *testing.T) string{
		"recorded epoch 1":  func(t *testing.T) string { return epochOne(t) },
		"foreign schema":    func(t *testing.T) string { return foreign(t, "0") },
		"other application": func(t *testing.T) string { return foreign(t, "7") },
	} {
		t.Run(name, func(t *testing.T) {
			path := build(t)
			_, backups := dataDir(t)
			before := files(t, path)
			err := migrate(t, path, db.Migrations(), backups)
			if err == nil {
				t.Fatal("startup accepted a database without the epoch-2 mark")
			}
			if !strings.Contains(strings.ToLower(err.Error()), "runbook") {
				t.Errorf("refusal %q does not name the runbook", err)
			}
			if !maps.Equal(files(t, path), before) {
				t.Error("the refused database or its sidecars changed")
			}
			equal(t, len(backupsIn(t, backups)), 0)
		})
	}
}

// INV-23: with no backup directory, a database that holds a schema is never migrated; an empty one is
// (MigrateUp is Migrate of the shipped set with none).
func TestPendingMigrationNeedsABackupDirectory(t *testing.T) {
	path, backups := dataDir(t)
	must(t, migrate(t, path, migrations(t, nil), ""))
	before := files(t, path)
	if err := migrate(t, path, migrations(t, map[string]string{"0002_notes.sql": notes}), ""); err == nil {
		t.Fatal("a pending migration ran without a copy")
	}
	if !maps.Equal(files(t, path), before) {
		t.Error("the refused database changed")
	}
	must(t, migrate(t, path, migrations(t, map[string]string{"0002_notes.sql": notes}), backups))
	equal(t, len(backupsIn(t, backups)), 1)

	fresh, _ := dataDir(t)
	w, err := store.OpenWriter(t.Context(), fresh)
	must(t, err)
	must(t, store.MigrateUp(t.Context(), w))
	must(t, store.MigrateUp(t.Context(), w))
	must(t, w.Close())
	equal(t, stateOf(t, fresh).application, int64(faroApplicationID))
}

// releasedMigrations are the shipped migration files of release v0.53.0, in order: host databases carry their
// fingerprint, so the build's set must start with exactly these names and bytes.
var releasedMigrations = []string{"0001_init.sql", "0002_stage_output.sql", "0003_notify_on_end.sql",
	"0004_backlog.sql", "0005_halt_and_subject_switches.sql", "0006_failure_detail.sql", "0007_quota.sql",
	"0008_release_failed.sql", "0009_pass_indexes.sql"}

// INV-23: a database a released build migrated is upgraded by this build after one copy, never refused: a
// migration added since sorts after every released one, so the released fingerprint stays a prefix.
func TestDatabaseOfTheReleasedMigrationsUpgradesToTheBuild(t *testing.T) {
	released := fstest.MapFS{}
	for _, name := range releasedMigrations {
		raw, err := fs.ReadFile(db.Migrations(), name)
		if err != nil {
			t.Fatalf("released migration %s is not shipped: %v", name, err)
		}
		released[name] = &fstest.MapFile{Data: raw, Mode: 0o444}
	}
	path, backups := dataDir(t)
	must(t, migrate(t, path, released, backups))
	before := stateOf(t, path)

	if err := migrate(t, path, db.Migrations(), backups); err != nil {
		t.Fatalf("the build refused a database of the released migrations: %v", err)
	}
	after := stateOf(t, path)
	if !strings.Contains(after.schema, "table stranded_since ") || after.version == before.version {
		t.Fatalf("the build's new migrations did not run: version %d -> %d", before.version, after.version)
	}
	fresh, _ := dataDir(t)
	must(t, migrate(t, fresh, db.Migrations(), backups))
	equal(t, stateOf(t, fresh), after)
}
