package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// FileSize is the size of the regular file at path, zero without one.
func FileSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// Printable reports a string of 1 to limit bytes without control characters.
func Printable(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r < ' ' || (r >= 0x7f && r <= 0x9f)
	})
}

// TranscriptRef points at a CLI's own record of a session as it is now, whole, with the bytes
// added since it was before bytes long. It is nil when there is no regular file that can be read
// beneath home, or one that shrank, whose offsets would mean nothing. The file is never copied.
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
