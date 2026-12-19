// Package uishots builds the deterministic state the UI screenshots photograph: a throwaway faro configuration
// and database holding the rows the owner screen, a task page and the work types page need to look as they do on
// a busy host (a running task, a gated one, a queued one, twenty closed ones with long titles and delivery refs,
// two accounts with limit windows). The screenshot script runs a real faro serve over it.
package uishots

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/store"
)

// Fixture names the seeded state: the configuration faro serve starts on and the tasks the pages show.
type Fixture struct {
	Config                 string
	Running, Gated, Queued contract.UUID
	Recent                 []contract.UUID
	// Tokens are the account token files. They hold a placeholder faro serve refuses: the line its runner adapter
	// requires may be named by that adapter alone, so the script passes it in (see WriteTokens).
	Tokens []string
}

// accountIDs are the configured accounts, one per state the accounts panel shows: alpha is working, beta is
// available with a blocked pool, gamma available, delta limited, epsilon's block has ended, zeta is off and eta
// signed out.
var accountIDs = []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta"}

// recentTasks is how many closed tasks the Recent table is stressed with.
const recentTasks = 20

// epoch is the fixed clock of every seeded timestamp: no wall clock and no random id reach the database, so two
// seeds write the same rows.
var epoch = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// stamp is the instant the given minutes after epoch, in the canonical 30-character form.
func stamp(minutes int) string {
	return epoch.Add(time.Duration(minutes) * time.Minute).Format("2006-01-02T15:04:05.000000000Z")
}

// uid is the n-th fixture identity: a UUIDv7-shaped text of fixed digits.
func uid(n int) contract.UUID { return contract.UUID(fmt.Sprintf("0193a1b2-0000-7000-8000-%012x", n)) }

// Seed writes a configuration under dir (which exists, is empty and is short enough for a Unix socket path) and a
// migrated database holding the fixture, and returns what it wrote.
func Seed(ctx context.Context, dir string) (Fixture, error) {
	if !filepath.IsAbs(dir) {
		return Fixture{}, fmt.Errorf("uishots: seed dir %q is not absolute", dir)
	}
	shipped, err := shippedWorkTypes()
	if err != nil {
		return Fixture{}, err
	}
	if err := writeTree(ctx, dir, shipped); err != nil {
		return Fixture{}, err
	}
	path := filepath.Join(dir, "config.toml")
	cfg, types, err := config.LoadWithTypes(path)
	if err != nil {
		return Fixture{}, fmt.Errorf("uishots: %w", err)
	}
	if cfg, err = config.ResolveRoots(cfg); err != nil {
		return Fixture{}, fmt.Errorf("uishots: %w", err)
	}
	conn, err := store.OpenWriter(ctx, filepath.Join(string(cfg.Server.DataDir), "faro.db"))
	if err != nil {
		return Fixture{}, fmt.Errorf("uishots: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if err := store.Migrate(ctx, conn, db.Migrations(), string(cfg.Maintenance.BackupDir)); err != nil {
		return Fixture{}, fmt.Errorf("uishots: %w", err)
	}
	if err := applyConfig(ctx, conn, cfg, types, dir); err != nil {
		return Fixture{}, err
	}
	fx := Fixture{Config: path}
	for _, account := range accountIDs {
		fx.Tokens = append(fx.Tokens, filepath.Join(dir, "state", account+".token"))
	}
	if err := seedRows(ctx, conn, &fx, types[0].Ref); err != nil {
		return Fixture{}, err
	}
	return fx, nil
}

// shippedWorkTypes finds the repository's config/work-types from the working directory upwards: the script runs
// from the module root and the tests from a package below it.
func shippedWorkTypes() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		candidate := filepath.Join(dir, "config", "work-types")
		if _, err := os.Stat(filepath.Join(candidate, "dev.repo.json")); err == nil {
			return candidate, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("uishots: no config/work-types above the working directory")
		}
		dir = parent
	}
}

// zeroRevision stands for the build revision config.applied records.
const zeroRevision contract.GitSHA = "0000000000000000000000000000000000000000"

// applyConfig registers the build's vocabulary and the declarations through the engine's own ApplyConfig, then
// gives its config.applied event the fixed identity the other seeded rows are named by: the engine draws that one
// id at random, and work_types.applied_event_id follows it in the same transaction (the foreign key is deferred).
func applyConfig(ctx context.Context, conn *sql.DB, cfg contract.Config, types []config.WorkType, dir string) error {
	bodies := make([]engine.WorkTypeBody, 0, len(types))
	for _, t := range types {
		bodies = append(bodies, engine.WorkTypeBody{Ref: t.Ref, JSON: t.JSON, Schemas: t.Schemas})
	}
	now := func() time.Time { return epoch }
	if err := engine.New(conn, cfg, roles.NewSource(func() contract.Config { return cfg }, now), now, nil).ApplyConfig(ctx, zeroRevision, bodies); err != nil {
		return fmt.Errorf("uishots: apply config: %w", err)
	}
	return inTx(ctx, conn, func(tx *sql.Tx) error {
		var old string
		if err := tx.QueryRowContext(ctx, "SELECT id FROM events WHERE kind = 'config.applied'").Scan(&old); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE events SET id = ? WHERE id = ?", string(uid(1)), old); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE work_types SET applied_event_id = ? WHERE applied_event_id = ?", string(uid(1)), old)
		return err
	})
}

func inTx(ctx context.Context, conn *sql.DB, run func(*sql.Tx) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("uishots: %w", err)
	}
	if err := run(tx); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("uishots: %w", err)
	}
	return tx.Commit()
}

// WriteTokens replaces the placeholder in every account token file with line.
func WriteTokens(fx Fixture, line string) error {
	for _, path := range fx.Tokens {
		if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
			return fmt.Errorf("uishots: %w", err)
		}
	}
	return nil
}
