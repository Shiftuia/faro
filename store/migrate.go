package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	"github.com/Shiftuia/faro/db"
	"github.com/pressly/goose/v3"
)

func newMigrator(dbHandle *sql.DB) (*goose.Provider, error) {
	p, err := goose.NewProvider(goose.DialectSQLite3, dbHandle, db.Migrations())
	if err != nil {
		return nil, fmt.Errorf("store: init goose provider: %w", err)
	}
	return p, nil
}

// MigrateUp creates the embedded schema in an empty database and stamps it with
// the schema's fingerprint. A database created before is only checked: until the
// first deployment there is no upgrade path, so one with another schema is
// refused with its schema untouched.
func MigrateUp(ctx context.Context, db *sql.DB) error {
	empty, err := classify(ctx, db)
	if err != nil {
		return err
	}
	if !empty {
		return nil
	}
	p, err := newMigrator(db)
	if err != nil {
		return err
	}
	want, err := schemaFingerprint()
	if err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("store: migrate up: %w", err)
	}
	// A stop before this write leaves an unstamped database, which is refused.
	if _, err := db.ExecContext(ctx, "PRAGMA user_version = "+strconv.FormatUint(uint64(want), 10)); err != nil {
		return fmt.Errorf("store: stamp schema fingerprint: %w", err)
	}
	return nil
}

// schemaFingerprint identifies the embedded schema: a hash of every migration's
// name and bytes, cut to a positive value of SQLite's user_version, which is 0 in
// a database nothing stamped.
func schemaFingerprint() (uint32, error) {
	files := db.Migrations()
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return 0, fmt.Errorf("store: list migrations: %w", err)
	}
	var all []byte
	for _, entry := range entries {
		raw, err := fs.ReadFile(files, entry.Name())
		if err != nil {
			return 0, fmt.Errorf("store: read migration %s: %w", entry.Name(), err)
		}
		sum := sha256.Sum256(raw)
		all = append(all, entry.Name()...)
		all = append(all, 0)
		all = append(all, sum[:]...)
	}
	sum := sha256.Sum256(all)
	return binary.BigEndian.Uint32(sum[:])>>1 | 1, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// classify is the one judgement of a database's migration state, shared by the
// startup preflight and MigrateUp. It reports whether the schema is empty and so
// may be migrated; a database with objects must carry this build's fingerprint.
// An empty one needs user_version zero or this build's fingerprint, and a Goose
// ledger that is absent or at version zero, whatever else it holds is foreign.
func classify(ctx context.Context, q queryer) (empty bool, err error) {
	want, err := schemaFingerprint()
	if err != nil {
		return false, err
	}
	var got int64
	if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&got); err != nil {
		return false, fmt.Errorf("store: read schema fingerprint: %w", err)
	}
	if got != 0 && got != int64(want) {
		return false, fmt.Errorf("store: database schema fingerprint %d differs from this build's %d; "+
			"only a database created by this build's migrations is supported", got, want)
	}
	// Goose creates its table on first contact, so it is not an object of the schema.
	var objects, ledger int
	if err := q.QueryRowContext(ctx,
		"SELECT count(CASE WHEN name <> 'goose_db_version' AND substr(name, 1, 7) <> 'sqlite_' THEN 1 END), "+
			"count(CASE WHEN name = 'goose_db_version' THEN 1 END) FROM sqlite_schema").Scan(&objects, &ledger); err != nil {
		return false, fmt.Errorf("store: read schema: %w", err)
	}
	if objects != 0 {
		if got != int64(want) {
			return false, fmt.Errorf("store: database schema fingerprint %d differs from this build's %d; "+
				"only a database created by this build's migrations is supported", got, want)
		}
		return false, nil
	}
	if ledger != 0 {
		var rows, zero int
		if err := q.QueryRowContext(ctx,
			"SELECT count(*), count(CASE WHEN version_id = 0 AND is_applied = 1 THEN 1 END) FROM goose_db_version").Scan(&rows, &zero); err != nil {
			return false, fmt.Errorf("store: read migration ledger: %w", err)
		}
		if rows != 1 || zero != 1 {
			return false, errors.New("store: migration ledger is not a single applied version zero; " +
				"the database is inconsistent and is refused")
		}
	}
	return true, nil
}

// MigrateDown reverts all embedded SQLite migrations down to version 0.
func MigrateDown(ctx context.Context, db *sql.DB) error {
	p, err := newMigrator(db)
	if err != nil {
		return err
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		return fmt.Errorf("store: migrate down: %w", err)
	}
	return nil
}

// checkSchema refuses a database whose stored fingerprint is not the embedded one.
func checkSchema(ctx context.Context, q queryer) error {
	want, err := schemaFingerprint()
	if err != nil {
		return err
	}
	var got int64
	if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&got); err != nil {
		return fmt.Errorf("store: read schema fingerprint: %w", err)
	}
	if got != int64(want) {
		return fmt.Errorf("store: database schema fingerprint %d differs from this build's %d; "+
			"only a database created by this build's migrations is supported", got, want)
	}
	return nil
}
