package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ReadTx runs read inside a single deferred read-only SQLite transaction so every
// query inside read observes one consistent WAL snapshot (D-113, D-114).
func ReadTx(ctx context.Context, db *sql.DB, read func(*sql.Tx) error) error {
	if db == nil {
		return errors.New("store: nil database")
	}
	if read == nil {
		return errors.New("store: nil read callback")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("store: begin read tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if err := read(tx); err != nil {
		return err
	}
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return fmt.Errorf("store: end read tx: %w", err)
	}
	return nil
}
