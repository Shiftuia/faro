package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Shiftuia/faro/contract"
)

// capture is the run file one stream of a CLI process goes to as it arrives, so
// that the bytes written so far outlive a payload that is killed. One goroutine
// at a time writes it.
type capture struct {
	file *os.File
	ref  contract.RelPath
	sum  hash.Hash
	n    int
	// failed keeps the first write that did not reach the file: the process may
	// hide it behind its own exit status.
	failed error
}

// openCapture creates the run file of a stream, which no earlier process left.
func openCapture(runDir, name string) (*capture, error) {
	file, err := os.OpenFile(filepath.Join(runDir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("worker: stream: %w", err)
	}
	return &capture{
		file: file, ref: contract.RelPath("runs/" + filepath.Base(runDir) + "/" + name), sum: sha256.New(),
	}, nil
}

func (c *capture) Write(p []byte) (int, error) {
	n, err := c.file.Write(p)
	// The digest and size are of what the file holds. A hash never fails a write.
	_, _ = c.sum.Write(p[:n])
	c.n += n
	if err != nil && c.failed == nil {
		c.failed = fmt.Errorf("worker: stream: %w", err)
	}
	return n, err
}

// close makes the file durable and reports whether it holds all it was given.
func (c *capture) close() error {
	return errors.Join(c.failed, c.file.Sync(), c.file.Close())
}

func (c *capture) fileRef() contract.FileRef {
	return contract.FileRef{Path: c.ref, SHA256: contract.SHA256(hex.EncodeToString(c.sum.Sum(nil))), Bytes: c.n}
}

// streams are the run files of one CLI process.
type streams struct{ stdout, stderr *capture }

// openStreams creates the stream files of the n-th CLI process of a run.
func openStreams(runDir string, n int) (streams, error) {
	var out streams
	var err error
	prefix := "inv-" + strconv.Itoa(n)
	if out.stdout, err = openCapture(runDir, prefix+".stdout"); err != nil {
		return out, err
	}
	if out.stderr, err = openCapture(runDir, prefix+".stderr"); err != nil {
		return out, errors.Join(err, out.stdout.close())
	}
	if err := syncDir(runDir); err != nil {
		return out, errors.Join(err, out.close())
	}
	return out, nil
}

func (s streams) close() error {
	return errors.Join(s.stdout.close(), s.stderr.close())
}

// finish adds what the runner returned instead of writing, closes the files and
// describes them.
func (s streams) finish(stdout, stderr []byte) (out, errOut contract.FileRef, err error) {
	// A write that fails is kept by its capture and reported by close.
	_, _ = s.stdout.Write(stdout)
	_, _ = s.stderr.Write(stderr)
	if err := s.close(); err != nil {
		return out, errOut, err
	}
	return s.stdout.fileRef(), s.stderr.fileRef(), nil
}
