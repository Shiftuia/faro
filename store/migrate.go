package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/Shiftuia/faro/db"
)

// applicationID marks a database from epoch 2 on: "FARO" as a big-endian uint32.
const applicationID uint32 = 0x4641524F

// shippedMigrations is db.Migrations(), named so Migrate and MigrateUp can
// take a parameter named db without shadowing the db package.
func shippedMigrations() fs.FS { return db.Migrations() }

// migrationFile is one forward migration: its file name and bytes.
type migrationFile struct {
	name string
	data []byte
}

// migrationFiles reads every *.sql file of set, sorted by name: fp(k) and the
// order migrations apply both depend on it.
func migrationFiles(set fs.FS) ([]migrationFile, error) {
	entries, err := fs.ReadDir(set, ".")
	if err != nil {
		return nil, fmt.Errorf("store: list migrations: %w", err)
	}
	var out []migrationFile
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".sql" {
			continue
		}
		data, err := fs.ReadFile(set, e.Name())
		if err != nil {
			return nil, fmt.Errorf("store: read migration %s: %w", e.Name(), err)
		}
		out = append(out, migrationFile{name: e.Name(), data: data})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// fingerprintPrefix is fp(k): 0 for k == 0, since an empty database carries no
// fingerprint and 0 stays reserved for it. Otherwise it is the SHA-256 of
// each file's name, a NUL and the SHA-256 of its bytes, chained through
// files[:k] in order, then hashed again and cut to a positive (always odd)
// uint32.
func fingerprintPrefix(files []migrationFile, k int) uint32 {
	if k == 0 {
		return 0
	}
	var all []byte
	for _, f := range files[:k] {
		sum := sha256.Sum256(f.data)
		all = append(all, f.name...)
		all = append(all, 0)
		all = append(all, sum[:]...)
	}
	sum := sha256.Sum256(all)
	return binary.BigEndian.Uint32(sum[:])>>1 | 1
}

// schemaState reads a database's stamped fingerprint, its application id and
// whether its schema holds any object besides SQLite's own.
func schemaState(ctx context.Context, q DBTX) (version, appID int64, objects int, err error) {
	if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, 0, 0, fmt.Errorf("store: read schema fingerprint: %w", err)
	}
	if err := q.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return 0, 0, 0, fmt.Errorf("store: read application id: %w", err)
	}
	if err := q.QueryRowContext(ctx,
		"SELECT count(CASE WHEN substr(name, 1, 7) <> 'sqlite_' THEN 1 END) FROM sqlite_schema").Scan(&objects); err != nil {
		return 0, 0, 0, fmt.Errorf("store: read schema: %w", err)
	}
	return version, appID, objects, nil
}

// Migrate applies the pending forward migrations of set to db, in name order
// (INV-23). A fresh, empty file gets every migration with no copy: there is
// nothing yet to keep. A file that already holds a schema is copied into
// backupDir first, restore-checked, before any migration commits; backupDir
// is required whenever that file is non-empty and a migration is pending. A
// stamped fingerprint that is not one of this build's own prefixes is
// refused untouched. Each migration runs in its own transaction, stamping
// PRAGMA user_version with its own fingerprint (and, for the very first
// migration of an empty file, PRAGMA application_id too), so a stop between
// migrations resumes exactly where it left off.
func Migrate(ctx context.Context, db *sql.DB, set fs.FS, backupDir string) error {
	files, err := migrationFiles(set)
	if err != nil {
		return err
	}
	version, appID, objects, err := schemaState(ctx, db)
	if err != nil {
		return err
	}
	k := -1
	for i := 0; i <= len(files); i++ {
		// fp(0) is the reserved sentinel 0: it names a database truly empty of
		// Faro's own history, never one merely unstamped under a mark already set.
		if i == 0 && appID != 0 {
			continue
		}
		if int64(fingerprintPrefix(files, i)) == version {
			k = i
			break
		}
	}
	if k < 0 {
		return fmt.Errorf("store: database fingerprint %d is no prefix of this build's %d migrations", version, len(files))
	}
	if k == len(files) {
		return nil
	}
	if objects != 0 {
		if backupDir == "" {
			return errors.New("store: a pending migration on a database that holds a schema needs a backup directory")
		}
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			return fmt.Errorf("store: create backup directory %s: %w", backupDir, err)
		}
		target := filepath.Join(backupDir, "pre-migrate-"+strconv.FormatUint(uint64(fingerprintPrefix(files, k)), 10)+".db")
		if _, err := BackupInto(ctx, db, target); err != nil {
			return err
		}
		if err := os.Chmod(target, 0o600); err != nil {
			return fmt.Errorf("store: chmod pre-migration copy %s: %w", target, err)
		}
	}
	for i := k + 1; i <= len(files); i++ {
		if err := applyMigration(ctx, db, files, i); err != nil {
			return err
		}
	}
	return nil
}

// applyMigration runs files[i-1] in one transaction, stamping its fingerprint
// (and, only for i == 1, the application id). Foreign keys are off while it
// runs, on one connection, since a table another one references cannot be
// rebuilt under them (SQLite's own procedure, whose pragma has no effect
// inside a transaction); the transaction checks every foreign key again
// before it commits, and the connection is given back with them on.
func applyMigration(ctx context.Context, db *sql.DB, files []migrationFile, i int) (err error) {
	name := files[i-1].name
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: connect for migration %s: %w", name, err)
	}
	defer func() { _ = conn.Close() }()
	var enforced bool
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enforced); err != nil {
		return fmt.Errorf("store: read foreign key mode: %w", err)
	}
	if enforced {
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
			return fmt.Errorf("store: lift foreign keys for %s: %w", name, err)
		}
		defer func() {
			if _, restoreErr := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON"); restoreErr != nil {
				// A connection that cannot enforce them must never serve the pool again.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				err = errors.Join(err, fmt.Errorf("store: restore foreign keys after %s: %w", name, restoreErr))
			}
		}()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin migration %s: %w", name, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, string(files[i-1].data)); err != nil {
		return fmt.Errorf("store: apply migration %s: %w", name, err)
	}
	if enforced {
		if err := checkForeignKeys(ctx, tx, name); err != nil {
			return err
		}
	}
	if i == 1 {
		if _, err := tx.ExecContext(ctx, "PRAGMA application_id = "+strconv.FormatUint(uint64(applicationID), 10)); err != nil {
			return fmt.Errorf("store: stamp application id: %w", err)
		}
	}
	fp := fingerprintPrefix(files, i)
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.FormatUint(uint64(fp), 10)); err != nil {
		return fmt.Errorf("store: stamp schema fingerprint of %s: %w", name, err)
	}
	var violations int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return fmt.Errorf("store: check foreign keys of %s: %w", name, err)
	}
	if violations != 0 {
		return fmt.Errorf("store: migration %s leaves %d foreign key violations", name, violations)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit migration %s: %w", name, err)
	}
	committed = true
	return nil
}

// checkForeignKeys refuses a migration that left a row pointing at nothing.
func checkForeignKeys(ctx context.Context, tx *sql.Tx, name string) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("store: check foreign keys after %s: %w", name, err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return fmt.Errorf("store: migration %s left a foreign key violation", name)
	}
	return rows.Err()
}

// MigrateUp applies every migration this build ships to an empty database,
// and otherwise only checks that db already carries this build's own
// fingerprint: with no backup directory, a pending migration on a database
// that already holds a schema is refused (Migrate needs one to copy first).
func MigrateUp(ctx context.Context, db *sql.DB) error {
	return Migrate(ctx, db, shippedMigrations(), "")
}

// checkSchema refuses a database whose stamped fingerprint is not this
// build's full one, fp(n).
func checkSchema(ctx context.Context, q DBTX) error {
	files, err := migrationFiles(shippedMigrations())
	if err != nil {
		return err
	}
	version, _, _, err := schemaState(ctx, q)
	if err != nil {
		return err
	}
	want := fingerprintPrefix(files, len(files))
	if version != int64(want) {
		return fmt.Errorf("store: database schema fingerprint %d differs from this build's %d; "+
			"only a database created by this build's migrations is supported", version, want)
	}
	return nil
}
