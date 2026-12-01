package podman

import (
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/claudecli"
	"github.com/Shiftuia/faro/worker"
)

var _ worker.TranscriptKeeper = (*Runtime)(nil)

// Transcript reads the record ref points at as it is now, keeping the offsets
// of what the run appended (K-86). The run's own per-run CLI config directory
// is the same host path inside and outside the container (ADR 0029), so
// collection reads it exactly as adapters/claude does for a host run: only
// the record of the session the stream confirmed, in this job's run and
// workspace, is ever opened.
func (r *Runtime) Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
	agent := job.Spec.Agent
	if agent == nil || session == "" || !claudecli.SafeHandle(session) {
		return nil
	}
	path := string(ref.Path)
	home := filepath.Join(string(job.Paths.RunDir), "cli")
	workspace := filepath.Clean(string(job.Paths.Workspace))
	if path != claudecli.TranscriptPath(home, workspace, session) {
		return nil
	}
	now := claudecli.TranscriptRef(home, path, int64(ref.OffsetEnd))
	if now != nil {
		now.OffsetStart, now.OffsetEnd = ref.OffsetStart, ref.OffsetEnd
	}
	return now
}
