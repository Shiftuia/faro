package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// transcriptPath is where the CLI keeps its own record of a session: in the
// account home, in a directory named after the working directory.
func transcriptPath(home, workspace, session string) string {
	project := strings.NewReplacer("/", "-", ".", "-").Replace(workspace)
	return filepath.Join(home, "projects", project, session+".jsonl")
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
// that can be read, or one that shrank, whose offsets would mean nothing. The
// file is never copied.
func transcriptRef(path string, before int64) *contract.TranscriptRef {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || !printable(path, 4096) {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	n, err := io.Copy(sum, file)
	if err != nil || n < before {
		return nil
	}
	return &contract.TranscriptRef{
		Path: contract.AbsPath(path), SHA256: contract.SHA256(hex.EncodeToString(sum.Sum(nil))),
		Bytes: int(n), OffsetStart: int(before), OffsetEnd: int(n),
	}
}
