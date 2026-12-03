package claudecli

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/contract"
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

// FileSize is the size of the regular file at path, zero without one.
func FileSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// hasTranscript reports a regular file at the session's own transcript path,
// never a directory or anything else left in its place.
func hasTranscript(home, workspace, session string) bool {
	info, err := os.Lstat(TranscriptPath(home, workspace, session))
	return err == nil && info.Mode().IsRegular()
}

// TranscriptRef points at the transcript as it is now, whole, with the bytes
// added since it was before bytes long. It is nil when there is no regular
// file that can be read beneath home, or one that shrank, whose offsets
// would mean nothing. The file is never copied.
func TranscriptRef(home, path string, before int64) *contract.TranscriptRef {
	if !Printable(path, 4096) {
		return nil
	}
	rel, err := filepath.Rel(home, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	// No component of the way is a link: the root keeps a link inside the home,
	// and this keeps it from redirecting a directory at all.
	for at := rel; at != "."; at = filepath.Dir(at) {
		if info, err := root.Lstat(at); err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
	}
	// A pipe put in the file's place is not waited on.
	file, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < before {
		return nil
	}
	sum := sha256.New()
	// No further than the size just seen, however the file grows meanwhile.
	n, err := io.CopyN(sum, file, info.Size())
	if err != nil {
		return nil
	}
	return &contract.TranscriptRef{
		Path: contract.AbsPath(path), SHA256: contract.SHA256(hex.EncodeToString(sum.Sum(nil))),
		Bytes: int(n), OffsetStart: int(before), OffsetEnd: int(n),
	}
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
	workspace := filepath.Clean(string(job.Paths.Workspace))
	if path != TranscriptPath(home, workspace, session) {
		return nil
	}
	now := TranscriptRef(home, path, int64(ref.OffsetEnd))
	if now != nil {
		now.OffsetStart, now.OffsetEnd = ref.OffsetStart, ref.OffsetEnd
	}
	return now
}
