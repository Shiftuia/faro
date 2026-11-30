package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	// The driver is part of the only package that opens the database.
	_ "modernc.org/sqlite"
)

// busyTimeoutMs bounds how long a connection waits for another process's write.
const busyTimeoutMs = "5000"

// OpenWriter opens the database file at path for the writer, creating it when it
// is missing: write-ahead logging, enforced foreign keys and a bounded wait for
// a competing writer. A file that already holds data is first checked read-only
// against this build's schema fingerprint, so a foreign database is refused before
// anything, journal mode included, is changed. Migrating is the caller's next step.
func OpenWriter(ctx context.Context, path string) (*sql.DB, error) {
	if err := checkExisting(ctx, path); err != nil {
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

// checkExisting refuses a non-empty file whose migration state is not one this
// build can continue from. A missing or empty file passes: it is the caller's to
// create. The original is never written: with a journal or WAL beside it, any
// writable open would recover or checkpoint and remove them, so a private copy is
// inspected instead, and without them the file opens read-only.
func checkExisting(ctx context.Context, path string) error {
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
	target, readOnly := path, true
	if hasRecoveryFiles(path) {
		dir, err := os.MkdirTemp("", "faro-preflight-")
		if err != nil {
			return fmt.Errorf("store: inspect %s: %w", path, err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		target = filepath.Join(dir, "faro.db")
		if err := copyRecoveryFiles(path, target); err != nil {
			return err
		}
		readOnly = false
	}
	db, err := openInspect(ctx, target, readOnly)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = classify(ctx, db)
	return err
}

func hasRecoveryFiles(path string) bool {
	for _, suffix := range []string{"-journal", "-wal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			return true
		}
	}
	return false
}

func copyRecoveryFiles(from, to string) error {
	for _, suffix := range []string{"", "-journal", "-wal"} {
		raw, err := os.ReadFile(from + suffix)
		if errors.Is(err, fs.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			return fmt.Errorf("store: inspect %s: %w", from, err)
		}
		if err := os.WriteFile(to+suffix, raw, 0o600); err != nil {
			return fmt.Errorf("store: inspect %s: %w", from, err)
		}
	}
	return nil
}

func openInspect(ctx context.Context, path string, readOnly bool) (*sql.DB, error) {
	query := url.Values{"_pragma": {"busy_timeout(" + busyTimeoutMs + ")"}}
	if readOnly {
		query.Set("mode", "ro")
	}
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
