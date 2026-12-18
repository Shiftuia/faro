package claudecli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const transcriptExt = ".jsonl"

// TranscriptPath is where the CLI keeps its own record of a session: under
// the run's per-run CLI directory (`<run dir>/cli`), in a directory named
// after the working directory. Both a host process and a container's exec
// read and append to the same path, since `<run dir>/cli` is mounted at the
// same path inside and outside the container (ADR 0026, ADR 0029).
func TranscriptPath(home, workspace, session string) string {
	project := strings.NewReplacer("/", "-", ".", "-").Replace(workspace)
	return filepath.Join(home, "projects", project, session+transcriptExt)
}

// hasTranscript reports a regular file at the session's own transcript path,
// never a directory or anything else left in its place.
func hasTranscript(home, workspace, session string) bool {
	info, err := os.Lstat(TranscriptPath(home, workspace, session))
	return err == nil && info.Mode().IsRegular()
}

// Transcript reads the record ref points at as it is now, keeping the offsets
// of what the run appended. The run's own per-run CLI config directory is the
// same host path inside and outside a container (ADR 0029), so only the
// record of the session the stream confirmed, in this job's run and
// workspace, is ever opened. session is empty when none was.
func (r *Runner) Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
	agent := job.Spec.Agent
	if agent == nil || session == "" || !safeHandle(session) {
		return nil
	}
	path := string(ref.Path)
	home := filepath.Join(string(job.Paths.RunDir), "cli")
	workspace := filepath.Clean(string(job.Paths.TurnDir()))
	if path != TranscriptPath(home, workspace, session) {
		return nil
	}
	now := worker.TranscriptRef(home, path, int64(ref.OffsetEnd))
	if now != nil {
		now.OffsetStart, now.OffsetEnd = ref.OffsetStart, ref.OffsetEnd
	}
	return now
}
