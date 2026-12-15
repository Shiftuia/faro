package worker

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// keepTranscript copies the CLI's native transcript into the transcript store before the run's end is
// reported (ADR 0035) and points exit's transcript at the object, so a report that is refused and read
// again finds the native file as it was. It remembers where the native file is, for dropRaw. A store
// that cannot take the file leaves the pointer at the native one: migrate_transcripts keeps it later.
func (h *handling) keepTranscript(ctx context.Context, exit *exitRecord) {
	h.native = ""
	store := h.w.deps.Transcripts
	if store == nil || exit == nil || exit.Transcript == nil {
		return
	}
	ref := *exit.Transcript
	object, err := store.Copy(string(ref.Path), ref.SHA256, ref.Bytes)
	if err != nil {
		h.warn(ctx, "worker_transcript_store_failed", err)
		return
	}
	h.native = string(ref.Path)
	ref.Path = object
	exit.Transcript = &ref
}

// dropRaw moves the raw transcript files end reported into the store once the end is committed: each
// invocation's stdout, and the native transcript when it is in the run dir (a CLI's shared home is only
// ever copied, ADR 0033) and end points at its object. A file it cannot move stays in
// the run dir and is kept by migrate_transcripts later; it never fails the run.
func (h *handling) dropRaw(ctx context.Context, job contract.Job, end contract.EventPayloadStageRunEnded) {
	store := h.w.deps.Transcripts
	if store == nil {
		return
	}
	runDir := string(job.Paths.RunDir)
	move := func(path string, sha contract.SHA256, n int) {
		if _, err := store.Move(path, sha, n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			h.warn(ctx, "worker_transcript_move_failed", err)
		}
	}
	if t := end.Transcript; t != nil && h.native != "" && t.Path == store.Path(t.SHA256) {
		if rel, err := filepath.Rel(runDir, h.native); err == nil && filepath.IsLocal(rel) {
			move(h.native, t.SHA256, t.Bytes)
		}
	}
	for _, inv := range end.Invocations {
		move(filepath.Join(runDir, filepath.Base(string(inv.Stdout.Path))), inv.Stdout.SHA256, inv.Stdout.Bytes)
	}
}
