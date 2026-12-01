package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/claudecli"
)

const transcriptExt = ".jsonl"

// transcriptPath is where the CLI keeps its own record of a session: in the
// account home, in a directory named after the working directory.
func transcriptPath(home, workspace, session string) string {
	project := strings.NewReplacer("/", "-", ".", "-").Replace(workspace)
	return filepath.Join(home, "projects", project, session+transcriptExt)
}

// Transcript reads the record ref points at as it is now, keeping the offsets of
// what the run appended. The pointer comes from a run directory the CLI's side
// can write, so only the record of the session the stream confirmed, in this
// job's account and workspace, is ever opened. session is empty when none was.
func (r *Runner) Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
	agent := job.Spec.Agent
	if agent == nil || session == "" || !claudecli.SafeHandle(session) {
		return nil
	}
	path := string(ref.Path)
	home := string(agent.AccountHome)
	workspace := filepath.Clean(string(job.Paths.Workspace))
	if path != transcriptPath(home, workspace, session) {
		return nil
	}
	now := transcriptRef(home, path, int64(ref.OffsetEnd))
	if now != nil {
		now.OffsetStart, now.OffsetEnd = ref.OffsetStart, ref.OffsetEnd
	}
	return now
}

// fileSize is the size of the regular file at path, zero without one.
func fileSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// transcriptRef points at the transcript as it is now, whole, with the bytes
// added since it was before bytes long. It is nil when there is no regular file
// that can be read beneath home, or one that shrank, whose offsets would mean
// nothing. The file is never copied.
func transcriptRef(home, path string, before int64) *contract.TranscriptRef {
	if !claudecli.Printable(path, 4096) {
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
