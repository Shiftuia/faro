package claude

import (
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/claudecli"
)

// Transcript reads the record ref points at as it is now, keeping the offsets of
// what the run appended. The pointer comes from the run's own per-run CLI
// config directory, `<run dir>/cli` (ADR 0029), so only the record of the
// session the stream confirmed, in this job's run and workspace, is ever
// opened. session is empty when none was.
func (r *Runner) Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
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
