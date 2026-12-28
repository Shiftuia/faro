// Package maintenance is the Runner adapter (dispatch.MaintenanceRunner) of
// GC and backups: an operator's timer, outside Faro, is the only trigger;
// this package only executes what it queues.
package maintenance

import (
	"context"
	"database/sql"
	"path/filepath"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/transcripts"
)

// canonicalUTCLayout is the 30-char canonical timestamp form every bound
// column stores.
const canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"

// AdmissionGate is the scheduler's exclusive module-cache-trim window (run-isolation: "GC bounds
// the module caches"): BeginCacheTrim reports whether no stage run is active, checked atomically
// with every stage-run admission, and holds that exclusion until EndCacheTrim. *engine.Engine
// satisfies it; cmd/faro wires the engine's own gate into Maintenance so GC's check and the
// scheduler's admission share one atomic window. WithAdmissionGate falls back to a plain,
// non-atomic database check for a caller that never wires one (tests, and any run without an
// engine in scope).
type AdmissionGate interface {
	BeginCacheTrim(ctx context.Context) (bool, error)
	EndCacheTrim()
}

// TranscriptRecorder is the engine's writes of a run's transcript columns (INV-9: only the engine writes
// the database): a migrated transcript's new path, and a run's normalized transcript. *engine.Engine
// satisfies it.
type TranscriptRecorder interface {
	RepointTranscript(ctx context.Context, run contract.UUID, was, object string) (bool, error)
	RecordNormalizedTranscript(ctx context.Context, run contract.UUID, normalizer string, sha contract.SHA256, n int) (bool, error)
}

// dbAdmissionGate is the AdmissionGate every Maintenance starts with: GC's own count of active
// stage runs, with no atomicity against a concurrent admission.
type dbAdmissionGate struct{ db *sql.DB }

func (g dbAdmissionGate) BeginCacheTrim(ctx context.Context) (bool, error) {
	active, err := store.New(g.db).ActiveStageRunCount(ctx)
	if err != nil {
		return false, unavailable("active_stage_runs")
	}
	return active == 0, nil
}

func (dbAdmissionGate) EndCacheTrim() {}

// Maintenance runs one run_maintenance command directly against the writer's
// own database: VACUUM INTO and the GC queries both need that connection, not
// the read-only one.
type Maintenance struct {
	db            *sql.DB
	cfg           contract.ConfigMaintenance
	runRoot       string
	workspaceRoot string
	tempRoot      string
	// repoClones are every configured repo's clone path, GC's out-ref sweep.
	repoClones []string
	// pruneGuard is the longest wall budget any tier allows plus one day: the age a git gc
	// --prune of a configured clone must respect, so a run still within its own budget never
	// loses an unreachable object its own harvest just wrote.
	pruneGuard time.Duration
	now        func() time.Time
	// gitTimeout is how long a git call GC makes against a clone may make no progress; zero leaves only ctx.
	gitTimeout time.Duration
	// locks serializes GC's own out-ref deletion and prune against the worker's fetches,
	// checkouts and pin removals of the same clone: cmd/faro composes the same registry into
	// both.
	locks *gitx.CloneLocks
	// gate is the toolchain-cache sweep's exclusive window; WithAdmissionGate replaces the
	// default database-only check.
	gate AdmissionGate
	// toolchainCacheMaxMiB bounds each declared toolchain cache; GC empties one over it.
	toolchainCacheMaxMiB int
	// cacheDirs is <cache_root>/<key> of every config [images.<key>] row declaring caches, by
	// key (one directory holds all the row's caches): the only directories GC's cache sweep ever looks at.
	cacheDirs map[string]string
	// transcripts is the store migrate_transcripts fills (ADR 0035).
	transcripts *transcripts.Store
	// recorder writes each migrated transcript's new path and each run's normalized transcript;
	// migrate_transcripts and normalize_transcripts need it wired by WithTranscriptRecorder.
	recorder TranscriptRecorder
	// normalizers is the registry of transcript normalizers by the CLI whose streams they read: a CLI
	// without one is kept native only (WithNormalizers).
	normalizers map[contract.CLI]transcripts.Normalizer
}

// New builds Maintenance over db and the maintenance, repo and server paths of cfg. locks is the
// clone-lock registry GC shares with the worker.
func New(db *sql.DB, cfg contract.Config, now func() time.Time, locks *gitx.CloneLocks) *Maintenance {
	clones := make([]string, 0, len(cfg.Repos))
	for _, repo := range cfg.Repos {
		clones = append(clones, string(repo.Path))
	}
	if locks == nil {
		locks = gitx.NewCloneLocks()
	}
	return &Maintenance{
		db: db, cfg: cfg.Maintenance,
		runRoot: string(cfg.Server.RunRoot), workspaceRoot: string(cfg.Server.WorkspaceRoot),
		tempRoot: string(cfg.Server.TempRoot), repoClones: clones,
		pruneGuard: longestWallBudget(cfg.Limits.WallBudgetS) + 24*time.Hour, now: now,
		gitTimeout: time.Duration(cfg.Timeouts.GitS) * time.Second, locks: locks,
		gate:                 dbAdmissionGate{db: db},
		toolchainCacheMaxMiB: cfg.Maintenance.ToolchainCacheMaxMiB, cacheDirs: toolchainCacheDirs(cfg.Images, cfg.Server.CacheRoot),
		transcripts: transcripts.New(string(cfg.Server.TranscriptsDir)),
	}
}

// WithAdmissionGate replaces Maintenance's default database-only check with gate, so the
// toolchain-cache sweep's active-run check and the scheduler's own admission share one atomic
// window (run-isolation: "GC bounds the module caches"); it returns m for chaining at
// construction.
func (m *Maintenance) WithAdmissionGate(gate AdmissionGate) *Maintenance {
	m.gate = gate
	return m
}

// WithTranscriptRecorder gives the transcript commands the engine's writes of a run's transcript
// columns; it returns m for chaining at construction.
func (m *Maintenance) WithTranscriptRecorder(r TranscriptRecorder) *Maintenance {
	m.recorder = r
	return m
}

// WithNormalizers gives normalize_transcripts the normalizer of each CLI that has one; it returns m
// for chaining at construction.
func (m *Maintenance) WithNormalizers(n map[contract.CLI]transcripts.Normalizer) *Maintenance {
	m.normalizers = n
	return m
}

// toolchainCacheDirs is <cache_root>/<key> of every config [images.<key>] row declaring
// caches, by key (run-isolation: "One module cache per toolchain").
func toolchainCacheDirs(images contract.ConfigImages, cacheRoot contract.AbsPath) map[string]string {
	dirs := make(map[string]string, len(images))
	for key, row := range images {
		if len(row.Caches) > 0 {
			dirs[key] = filepath.Join(string(cacheRoot), key)
		}
	}
	return dirs
}

// longestWallBudget is the longest wall budget any tier config allows.
func longestWallBudget(b contract.ConfigLimitsWallBudgetS) time.Duration {
	longest := max(b.S, b.M, b.L)
	return time.Duration(longest) * time.Second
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
	case contract.MaintenanceKindMigrateTranscripts:
		// As a gc: a failed migration still names what it moved.
		result, err := m.migrateTranscripts(ctx)
		if result == nil {
			return contract.MaintenanceResult{}, err
		}
		return contract.MaintenanceResult{Kind: contract.MaintenanceKindMigrateTranscripts, MigrateTranscripts: result}, err
	case contract.MaintenanceKindNormalizeTranscripts:
		result, err := m.normalizeTranscripts(ctx)
		if result == nil {
			return contract.MaintenanceResult{}, err
		}
		return contract.MaintenanceResult{Kind: contract.MaintenanceKindNormalizeTranscripts, NormalizeTranscripts: result}, err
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
