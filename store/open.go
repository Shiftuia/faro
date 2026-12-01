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

// checkExisting lets the caller create or initialize a missing or empty file.
// It classifies every non-empty database on a private copy so SQLite recovery
// and sidecar creation take place away from the original, even for a cleanly
// closed WAL database.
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
	// Even a cleanly closed WAL database is inspected as a copy: opening the
	// original would create and remove sidecars beside it.
	dir, err := os.MkdirTemp("", "faro-preflight-")
	if err != nil {
		return fmt.Errorf("store: inspect %s: %w", path, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	target := filepath.Join(dir, "faro.db")
	if err := copyRecoveryFiles(path, target); err != nil {
		return err
	}
	db, err := openInspect(ctx, target, false)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = classify(ctx, db)
	return err
}

// observed is what identifies a file across the copy: a change in any of it
// means another process wrote while the snapshot was taken.
type observed struct {
	size  int64
	mtime int64
}

func observe(path string) (o observed, present bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return observed{}, false, nil
	}
	if err != nil {
		return observed{}, false, err
	}
	if !info.Mode().IsRegular() {
		return observed{}, true, fmt.Errorf("non-regular sidecar %s", path)
	}
	return observed{info.Size(), info.ModTime().UnixNano()}, true, nil
}

// copyRecoveryFiles copies the database and its journal and WAL into a private
// directory. A sidecar that is not a regular file, or that changes or vanishes
// before the copy completes, makes the snapshot untrustworthy and is refused.
func copyRecoveryFiles(from, to string) error {
	suffixes := []string{"", "-journal", "-wal"}
	before := make(map[string]observed, len(suffixes))
	for _, suffix := range suffixes {
		o, present, err := observe(from + suffix)
		if err != nil {
			return fmt.Errorf("store: inspect %s: sidecar check: %w", from, err)
		}
		if !present {
			if suffix == "" {
				return fmt.Errorf("store: inspect %s: %w", from, fs.ErrNotExist)
			}
			continue
		}
		before[suffix] = o
		raw, err := os.ReadFile(from + suffix)
		if err != nil {
			return fmt.Errorf("store: inspect %s: %w", from, err)
		}
		if int64(len(raw)) != o.size {
			return fmt.Errorf("store: inspect %s: sidecar %s changed during the snapshot", from, suffix)
		}
		if err := os.WriteFile(to+suffix, raw, 0o600); err != nil {
			return fmt.Errorf("store: inspect %s: %w", from, err)
		}
	}
	for _, suffix := range suffixes {
		after, present, err := observe(from + suffix)
		want, had := before[suffix]
		if err != nil || present != had || after != want {
			return fmt.Errorf("store: inspect %s: sidecar %q changed during the snapshot", from, suffix)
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
