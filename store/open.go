package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"

	// The driver is part of the only package that opens the database.
	_ "modernc.org/sqlite"
)

// busyTimeoutMs bounds how long a connection waits for another process's write.
const busyTimeoutMs = "5000"

// OpenWriter opens the database file at path for the writer, creating it when
// it is missing: write-ahead logging, enforced foreign keys and a bounded
// wait for a competing writer. A file that already exists is first read,
// immutably and without changing the journal mode, for the epoch-2 mark: one
// that is neither truly empty (no schema, application id and fingerprint
// both zero) nor Faro's own (application id FARO, fingerprint stamped) is
// refused before anything about it changes, carrying the epoch-2 runbook.
// Migrating is the caller's next step.
func OpenWriter(ctx context.Context, path string) (*sql.DB, error) {
	if err := checkEpochMark(ctx, path); err != nil {
		return nil, err
	}
	return open(ctx, path, "journal_mode(WAL)", "foreign_keys(1)", "busy_timeout("+busyTimeoutMs+")")
}

// OpenReader opens the database file at path for reads: a connection that
// refuses every write, so a read handler cannot change what the writer owns. The
// file must exist.
func OpenReader(ctx context.Context, path string) (*sql.DB, error) {
	return open(ctx, path, "query_only(1)", "foreign_keys(1)", "busy_timeout("+busyTimeoutMs+")")
}

// checkEpochMark lets the caller create or migrate a missing or genuinely
// empty file; it refuses, before the writer's journal mode or anything else
// about it changes, one that is neither that nor Faro's own: a foreign
// application id, an unmarked file that already carries a fingerprint or a
// schema, or Faro's mark without a fingerprint ever stamped (INV-23).
func checkEpochMark(ctx context.Context, path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: open %s: %w", path, err)
	}
	if info.Size() == 0 {
		return nil
	}
	h, err := openImmutable(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = h.Close() }()
	var appID, version int64
	var objects int
	if err := h.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return fmt.Errorf("store: read %s: %w", path, err)
	}
	if err := h.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("store: read %s: %w", path, err)
	}
	if err := h.QueryRowContext(ctx,
		"SELECT count(CASE WHEN substr(name, 1, 7) <> 'sqlite_' THEN 1 END) FROM sqlite_schema").Scan(&objects); err != nil {
		return fmt.Errorf("store: read %s: %w", path, err)
	}
	empty := appID == 0 && version == 0 && objects == 0
	faro := appID == int64(applicationID) && version != 0
	if !empty && !faro {
		return fmt.Errorf("store: %s predates epoch 2 or is not Faro's; runbook: stop faro, move faro.db* and the run, delivery and workspace roots aside, start this build (history is not migrated)", path)
	}
	return nil
}

func openImmutable(ctx context.Context, path string) (*sql.DB, error) {
	query := url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"busy_timeout(" + busyTimeoutMs + ")"}}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	return openURI(ctx, path, uri.String())
}

func open(ctx context.Context, path string, pragmas ...string) (*sql.DB, error) {
	uri := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{"_pragma": pragmas}.Encode()}
	return openURI(ctx, path, uri.String())
}

func openURI(ctx context.Context, path, uri string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	return db, nil
}
