// Package maintenance is the Runner adapter (dispatch.MaintenanceRunner) of
// GC and backups: an operator's timer, outside Faro, is the only trigger;
// this package only executes what it queues.
package maintenance

import (
	"context"
	"database/sql"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
)

// canonicalUTCLayout is the 30-char canonical timestamp form every bound
// column stores.
const canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"

// Maintenance runs one run_maintenance command directly against the writer's
// own database: VACUUM INTO and the GC queries both need that connection, not
// the read-only one.
type Maintenance struct {
	db            *sql.DB
	cfg           contract.ConfigMaintenance
	runRoot       string
	workspaceRoot string
	tempRoot      string
	now           func() time.Time
}

// New builds Maintenance over db and the maintenance and server paths of cfg.
func New(db *sql.DB, cfg contract.Config, now func() time.Time) *Maintenance {
	return &Maintenance{
		db: db, cfg: cfg.Maintenance,
		runRoot: string(cfg.Server.RunRoot), workspaceRoot: string(cfg.Server.WorkspaceRoot),
		tempRoot: string(cfg.Server.TempRoot), now: now,
	}
}

// Run executes one run_maintenance command (dispatch.MaintenanceRunner).
func (m *Maintenance) Run(ctx context.Context, payload contract.CommandPayloadRunMaintenance) (contract.MaintenanceResult, error) {
	switch payload.Kind {
	case contract.MaintenanceKindBackup:
		result, err := m.backup(ctx)
		if err != nil {
			return contract.MaintenanceResult{}, err
		}
		return contract.MaintenanceResult{Kind: contract.MaintenanceKindBackup, Backup: &result}, nil
	case contract.MaintenanceKindGC:
		// A failed gc still names what it removed before the path that stopped it:
		// the caller may record this result alongside the error. A nil result means
		// gc failed before it had anything to report.
		result, err := m.gc(ctx)
		if result == nil {
			return contract.MaintenanceResult{}, err
		}
		return contract.MaintenanceResult{Kind: contract.MaintenanceKindGC, GC: result}, err
	default:
		return contract.MaintenanceResult{}, unavailable("unknown_kind")
	}
}

// unavailable is the command.finished error of an unusable backup_dir or
// another write failure: retryable, with a cause named in one label and
// nothing of the underlying error, which may carry a path, kept.
func unavailable(cause string) error {
	return &dispatch.MaintenanceFailure{Code: contract.EventPayloadCommandFinishedErrorCodeUnavailable, Detail: cause}
}

// internalFailure is the command.finished error of a failed restore check.
func internalFailure(cause string) error {
	return &dispatch.MaintenanceFailure{Code: contract.EventPayloadCommandFinishedErrorCodeInternal, Detail: cause}
}
