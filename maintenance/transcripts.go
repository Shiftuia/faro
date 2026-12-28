package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// migrateTranscripts moves the transcripts of the ended runs that still keep them in their run dirs
// into the transcript store (ADR 0035): each run's recorded native transcript, which is then
// repointed at its object, and each recorded invocation's stdout, which needs no repoint because its
// object is named by the digest its record keeps. A file is moved out of its run dir and copied from
// anywhere else (a CLI's shared home, ADR 0033). It is idempotent: what is in the store already is
// counted, never rewritten. A file that fails its digest or cannot be stored stays where it is,
// counted failed and logged by path, and stops nothing else; the command then fails unavailable
// with the result it built.
func (m *Maintenance) migrateTranscripts(ctx context.Context) (*contract.MaintenanceResultMigrateTranscripts, error) {
	if m.recorder == nil {
		return nil, unavailable("transcript_recorder")
	}
	q := store.New(m.db)
	runs, err := q.TranscriptRuns(ctx)
	if err != nil {
		return nil, unavailable("transcript_runs")
	}
	var result contract.MaintenanceResultMigrateTranscripts
	for _, run := range runs {
		if err := ctx.Err(); err != nil {
			return &result, err
		}
		mover := runMigration{m: m, result: &result, dir: filepath.Join(m.runRoot, run.RunDir.String)}
		if err := mover.run(ctx, q, run.ID, run.TranscriptPath, run.TranscriptSha256, run.TranscriptBytes); err != nil {
			return &result, unavailable("transcript_runs")
		}
	}
	result.BytesSaved = result.BytesBefore - result.BytesAfter
	if result.Failed > 0 {
		return &result, unavailable("transcript_failed")
	}
	return &result, nil
}

// runMigration is the migration of one run's files into m's store, adding to result.
type runMigration struct {
	m      *Maintenance
	result *contract.MaintenanceResultMigrateTranscripts
	// dir is the run's directory, the only place a file is moved out of.
	dir string
}

func (r runMigration) run(ctx context.Context, q *store.Queries, id string, path, sha sql.NullString, n sql.NullInt64) error {
	if path.Valid {
		r.transcript(ctx, id, path.String, contract.SHA256(sha.String), int(n.Int64))
	}
	stdouts, err := q.StageRunStdouts(ctx, id)
	if err != nil {
		return err
	}
	for _, out := range stdouts {
		r.keep(ctx, filepath.Join(r.dir, "inv-"+strconv.FormatInt(out.N, 10)+".stdout"), contract.SHA256(out.StdoutSha256), int(out.StdoutBytes))
	}
	return nil
}

// transcript keeps the run's recorded transcript and points its record at the object.
func (r runMigration) transcript(ctx context.Context, id, path string, sha contract.SHA256, n int) {
	object := r.m.transcripts.Path(sha)
	// A record that already names the object has nothing left to move.
	if path == string(object) {
		if r.m.transcriptStored(path, sha) {
			r.result.AlreadyInStore++
		} else {
			r.result.Missing++
		}
		return
	}
	stored, ok := r.store(ctx, path, sha, n)
	if !ok {
		return
	}
	// The engine owns every database write (INV-9). A repoint that fails or finds the record
	// changed leaves the run unmigrated: counted failed, never migrated.
	repointed, err := r.m.recorder.RepointTranscript(ctx, contract.UUID(id), path, string(object))
	if err != nil || !repointed {
		r.result.Failed++
		slog.WarnContext(ctx, "maintenance_migrate_transcripts_repoint_failed", "run", id, "path", path)
		return
	}
	r.migrated(n, stored)
}

// transcriptStored reports that a transcript recorded at path with digest sha is in the store: the record names the
// object of sha, and that object is there. A sha too short to name an object, as of a damaged record, is not.
func (m *Maintenance) transcriptStored(path string, sha contract.SHA256) bool {
	return len(sha) == 64 && path == string(m.transcripts.Path(sha)) && m.transcripts.Has(sha)
}

// keep stores the file at path and counts it migrated; see store.
func (r runMigration) keep(ctx context.Context, path string, sha contract.SHA256, n int) {
	if stored, ok := r.store(ctx, path, sha, n); ok {
		r.migrated(n, stored)
	}
}

func (r runMigration) migrated(n, stored int) {
	r.result.Migrated++
	r.result.BytesBefore += n
	r.result.BytesAfter += stored
}

// store stores the file at path whose first n bytes hash to sha, moved when it is in the run dir
// and copied when it is not, and reports whether the object of sha is in the store as a result: it
// is also when the file is gone and an earlier run of the migration, or the worker, left the
// object. stored is the size of the object this call wrote, zero when it was there already.
func (r runMigration) store(ctx context.Context, path string, sha contract.SHA256, n int) (stored int, ok bool) {
	had := r.m.transcripts.Has(sha)
	var object contract.AbsPath
	var err error
	if rel, relErr := filepath.Rel(r.dir, path); relErr == nil && filepath.IsLocal(rel) {
		object, err = r.m.transcripts.Move(path, sha, n)
	} else {
		object, err = r.m.transcripts.Copy(path, sha, n)
	}
	switch {
	case err == nil:
		if info, statErr := os.Stat(string(object)); statErr == nil && !had {
			stored = int(info.Size())
		}
		return stored, true
	case errors.Is(err, fs.ErrNotExist) && had:
		r.result.AlreadyInStore++
	case errors.Is(err, fs.ErrNotExist):
		r.result.Missing++
	default:
		r.result.Failed++
		slog.WarnContext(ctx, "maintenance_migrate_transcripts_failed", "path", path, "error", err.Error())
	}
	return 0, false
}
