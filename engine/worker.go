package engine

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// EndedRuns are the runs that are over and had a start_job, oldest first.
func (e *Engine) EndedRuns(ctx context.Context) ([]contract.UUID, error) {
	var out []contract.UUID
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		ids, err := store.New(tx).EndedJobRuns(ctx)
		for _, id := range ids {
			out = append(out, contract.UUID(id))
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("engine: ended runs: %w", err)
	}
	return out, nil
}

// EndedRwMainWorkspaces are the ended runs that held an rw-main workspace, oldest first, each with the paths a
// release removes, read without decoding their jobs or their tasks.
func (e *Engine) EndedRwMainWorkspaces(ctx context.Context) ([]contract.EndedWorkspace, error) {
	var out []contract.EndedWorkspace
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		rows, err := store.New(tx).EndedRwMainWorkspaces(ctx)
		for _, r := range rows {
			ended := contract.EndedWorkspace{
				RunID:     contract.UUID(r.ID),
				Workspace: contract.AbsPath(r.Workspace),
				TempRoot:  contract.AbsPath(r.TempRoot),
			}
			if r.TempDir.Valid {
				dir := contract.AbsPath(r.TempDir.String)
				ended.TempDir = &dir
			}
			out = append(out, ended)
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("engine: ended rw-main workspaces: %w", err)
	}
	return out, nil
}

// FailWorkspaceRelease records that releasing the run's workspace failed for good, so
// EndedRwMainWorkspaces no longer offers it and its directories are left to GC. A failure text over
// the column's bound is cut.
func (e *Engine) FailWorkspaceRelease(ctx context.Context, run contract.UUID, failure string) error {
	const bound = 1000
	if len(failure) > bound {
		failure = strings.ToValidUTF8(failure[:bound], "")
	}
	if failure == "" {
		failure = "release failed"
	}
	return e.writeTx(ctx, func(db store.DBTX) error {
		return store.New(db).SetReleaseFailed(ctx, string(run), failure)
	})
}

// RepointTranscript points the run's recorded transcript at its store object, only while it still
// records the path was, and reports whether it did. It records no event: the object holds the same
// bytes the record's digest names (ADR 0035).
func (e *Engine) RepointTranscript(ctx context.Context, run contract.UUID, was, object string) (bool, error) {
	var repointed bool
	err := e.writeTx(ctx, func(db store.DBTX) error {
		var err error
		repointed, err = store.New(db).SetStageRunTranscriptPath(ctx, store.SetStageRunTranscriptPathParams{
			Path: sql.NullString{String: object, Valid: true}, ID: string(run), Was: sql.NullString{String: was, Valid: true}})
		return err
	})
	return repointed, err
}

// RecordNormalizedTranscript records that the object of sha, n bytes of faro.transcript.v1 made by the
// normalizer version, is the ended run's normalized transcript, and reports whether it did: a run
// that has not ended records nothing. It records no event: the value derives from the run's recorded
// bytes, and a version bump replaces it (ADR 0035).
func (e *Engine) RecordNormalizedTranscript(ctx context.Context, run contract.UUID, normalizer string, sha contract.SHA256, n int) (bool, error) {
	var recorded bool
	err := e.writeTx(ctx, func(db store.DBTX) error {
		var err error
		recorded, err = store.New(db).SetNormalizedTranscript(ctx, store.SetNormalizedTranscriptParams{
			Sha256:     sql.NullString{String: string(sha), Valid: true},
			Bytes:      sql.NullInt64{Int64: int64(n), Valid: true},
			Normalizer: sql.NullString{String: normalizer, Valid: true},
			ID:         string(run),
		})
		return err
	})
	return recorded, err
}

// OpenGateOn reports an open gate on the run: its owner may still inspect the run's workspace.
func (e *Engine) OpenGateOn(ctx context.Context, run contract.UUID) (bool, error) {
	var open bool
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		var err error
		open, err = store.New(tx).HasOpenGateOnRun(ctx, string(run))
		return err
	})
	if err != nil {
		return false, fmt.Errorf("engine: open gate on run: %w", err)
	}
	return open, nil
}
