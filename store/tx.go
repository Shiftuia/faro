package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
)

// WriteTx runs write inside one BEGIN IMMEDIATE transaction on one connection, so
// nothing can commit between what write reads and what it applies (NFR-9, D-113,
// D-114). It commits when write returns nil and rolls back otherwise.
func WriteTx(ctx context.Context, db *sql.DB, write func(DBTX) error) error {
	if db == nil {
		return errors.New("store: nil database")
	}
	if write == nil {
		return errors.New("store: nil write callback")
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// Transaction control ignores cancellation: an interrupted BEGIN or COMMIT would
	// leave the outcome unknown. The busy timeout still bounds the wait.
	control := context.WithoutCancel(ctx)
	if _, err := conn.ExecContext(control, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("store: begin write tx: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if _, err := conn.ExecContext(control, "ROLLBACK"); err != nil {
			// A connection that may still hold a transaction must not return to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if err := write(conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(control, "COMMIT"); err != nil {
		return fmt.Errorf("store: commit write tx: %w", err)
	}
	committed = true
	return nil
}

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
