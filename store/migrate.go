package store

import (
	"context"
	"database/sql"
	"fmt"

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

// MigrateUp applies all pending embedded SQLite migrations.
func MigrateUp(ctx context.Context, db *sql.DB) error {
	p, err := newMigrator(db)
	if err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("store: migrate up: %w", err)
	}
	return nil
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
