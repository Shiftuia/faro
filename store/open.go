package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"

	// The driver is part of the only package that opens the database.
	_ "modernc.org/sqlite"
)

// busyTimeoutMs bounds how long a connection waits for another process's write.
const busyTimeoutMs = "5000"

// OpenWriter opens the database file at path for the writer, creating it when it
// is missing: write-ahead logging, enforced foreign keys and a bounded wait for
// a competing writer. Migrating it is the caller's next step.
func OpenWriter(ctx context.Context, path string) (*sql.DB, error) {
	return open(ctx, path, "journal_mode(WAL)", "foreign_keys(1)", "busy_timeout("+busyTimeoutMs+")")
}

// OpenReader opens the database file at path for reads: a connection that
// refuses every write, so a read handler cannot change what the writer owns. The
// file must exist.
func OpenReader(ctx context.Context, path string) (*sql.DB, error) {
	return open(ctx, path, "query_only(1)", "foreign_keys(1)", "busy_timeout("+busyTimeoutMs+")")
}

func open(ctx context.Context, path string, pragmas ...string) (*sql.DB, error) {
	uri := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{"_pragma": pragmas}.Encode()}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	return db, nil
}
