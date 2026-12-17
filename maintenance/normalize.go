package maintenance

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/transcripts"
)

// normalizeTranscripts makes the normalized transcript (faro.transcript.v1) of every ended agent run
// whose CLI has a normalizer and whose record does not carry that normalizer's current version (ADR 0035):
// the one place a normalized object is made, so a normalizer that misreads a stream never touches a run's
// end. A run is read from its recorded stdouts, the file where it is still or its object, and the
// document is put into the store before the engine records it. It is idempotent and per run, so a
// stopped command resumes where it was and the first one is the backfill. A CLI with no normalizer is
// counted native only; a stdout that is gone or fails its digest leaves the run unnormalized, counted
// missing, which nothing here can mend; a store or record error is counted failed and logged, and the
// command then fails unavailable with the result it built.
func (m *Maintenance) normalizeTranscripts(ctx context.Context) (*contract.MaintenanceResultNormalizeTranscripts, error) {
	if m.recorder == nil {
		return nil, unavailable("transcript_recorder")
	}
	q := store.New(m.db)
	runs, err := q.TranscriptNormalizeCandidates(ctx)
	if err != nil {
		return nil, unavailable("transcript_runs")
	}
	var result contract.MaintenanceResultNormalizeTranscripts
	for _, run := range runs {
		if err := ctx.Err(); err != nil {
			return &result, err
		}
		normalizer, ok := m.normalizers[contract.CLI(run.ResolvedCli.String)]
		switch {
		case !ok:
			result.NativeOnly++
			continue
		case run.TranscriptNormalizer.Valid && run.TranscriptNormalizer.String == normalizer.Version():
			result.Current++
			continue
		}
		outcome, err := m.normalizeRun(ctx, q, run, normalizer)
		if err != nil {
			return &result, unavailable("transcript_runs")
		}
		switch outcome {
		case normalized:
			result.Normalized++
		case unreadable:
			result.Missing++
		case notRecorded:
			result.Failed++
		}
	}
	if result.Failed > 0 {
		return &result, unavailable("transcript_failed")
	}
	return &result, nil
}

type normalizeOutcome int

const (
	normalized normalizeOutcome = iota
	// unreadable: a recorded stdout is gone or fails its digest.
	unreadable
	// notRecorded: the document could not be stored or recorded.
	notRecorded
)

// normalizeRun normalizes the run's invocations in n order. A database error is the caller's to end the
// command with; every other failure is the run's outcome.
func (m *Maintenance) normalizeRun(ctx context.Context, q *store.Queries, run store.TranscriptNormalizeCandidatesRow, normalizer transcripts.Normalizer) (normalizeOutcome, error) {
	stdouts, err := q.StageRunStdouts(ctx, run.ID)
	if err != nil {
		return 0, err
	}
	dir := filepath.Join(m.runRoot, run.RunDir.String)
	invocations := make([]contract.TranscriptInvocation, 0, len(stdouts))
	for _, out := range stdouts {
		sha := contract.SHA256(out.StdoutSha256)
		data, err := m.transcripts.ReadKept(filepath.Join(dir, "inv-"+strconv.FormatInt(out.N, 10)+".stdout"), sha, int(out.StdoutBytes))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, transcripts.ErrDigest) {
			return unreadable, nil
		}
		if err != nil {
			return m.notRecorded(ctx, run.ID, err), nil
		}
		invocations = append(invocations, contract.TranscriptInvocation{
			N: int(out.N), Kind: contract.InvocationKind(out.Kind),
			Stdout: contract.TranscriptStdout{SHA256: sha, Bytes: int(out.StdoutBytes)}, Stream: normalizer.Normalize(data),
		})
	}
	doc, err := transcripts.Document(contract.UUID(run.ID), contract.CLI(run.ResolvedCli.String), normalizer.Version(), invocations)
	if err != nil {
		return m.notRecorded(ctx, run.ID, err), nil
	}
	sha, _, err := m.transcripts.Put(doc)
	if err != nil {
		return m.notRecorded(ctx, run.ID, err), nil
	}
	// The engine owns every database write (INV-9). A run it refuses to record is counted failed.
	recorded, err := m.recorder.RecordNormalizedTranscript(ctx, contract.UUID(run.ID), normalizer.Version(), sha, len(doc))
	if err != nil || !recorded {
		return m.notRecorded(ctx, run.ID, err), nil
	}
	return normalized, nil
}

// notRecorded logs why a run's normalized transcript was not made, never the bytes it read.
func (m *Maintenance) notRecorded(ctx context.Context, run string, err error) normalizeOutcome {
	reason := "refused"
	if err != nil {
		reason = err.Error()
	}
	slog.WarnContext(ctx, "maintenance_normalize_transcripts_failed", "run", run, "error", reason)
	return notRecorded
}
