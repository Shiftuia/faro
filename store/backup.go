package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
)

// ErrRestoreCheckFailed marks a copy BackupInto made but would not keep: its
// integrity_check or its own event count did not hold.
var ErrRestoreCheckFailed = errors.New("store: backup failed its restore check")

// BackupInto writes a VACUUM INTO copy of db at target and verifies it restores
// before returning: integrity_check reports "ok" and the copy's own event
// count matches db's as of the copy's own maximum seq, so a write racing the
// copy does not go unnoticed. A failed or unverified copy is removed; a
// retry after a crash may overwrite the same target. db must not be inside a
// transaction: VACUUM INTO refuses one.
func BackupInto(ctx context.Context, db *sql.DB, target string) (eventCount int, err error) {
	_ = os.Remove(target)
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", target); err != nil {
		_ = os.Remove(target)
		return 0, fmt.Errorf("store: backup into %s: %w", target, err)
	}
	verdict, copyEvents, maxSeq, err := inspectCopy(ctx, target)
	if err != nil {
		_ = os.Remove(target)
		return 0, fmt.Errorf("store: inspect backup %s: %w", target, err)
	}
	liveEvents, err := New(db).EventCountUpTo(ctx, maxSeq)
	if err != nil {
		_ = os.Remove(target)
		return 0, fmt.Errorf("store: inspect backup %s: %w", target, err)
	}
	if verdict != "ok" || int64(copyEvents) != liveEvents {
		_ = os.Remove(target)
		return 0, fmt.Errorf("%w: %s", ErrRestoreCheckFailed, target)
	}
	return copyEvents, nil
}

// inspectCopy opens path as a database of its own, writing nothing beside it,
// and returns its integrity verdict, its own event count and the maximum seq
// those events reach.
func inspectCopy(ctx context.Context, path string) (verdict string, eventCount int, maxSeq int64, err error) {
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _ = db.Close() }()
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&verdict); err != nil {
		return "", 0, 0, err
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*), coalesce(max(seq),0) FROM events").Scan(&eventCount, &maxSeq); err != nil {
		return "", 0, 0, err
	}
	return verdict, eventCount, maxSeq, nil
}
