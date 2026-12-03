// Package db embeds Faro's SQLite forward migration files.
package db

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var rawMigrations embed.FS

// Migrations returns an fs.FS rooted at db/migrations containing the SQL migration files.
func Migrations() fs.FS {
	sub, err := fs.Sub(rawMigrations, "migrations")
	if err != nil {
		panic("db: embedded migrations sub: " + err.Error())
	}
	return sub
}
