// Package transcripts is the transcript store (ADR 0035): every ended run's agent
// transcripts as content-addressed zstd objects, kept for good. An object is named
// by the sha256 of its uncompressed bytes, so a record that keeps that digest finds
// its object whichever process put it there, and a second copy of the same bytes
// is the same object.
package transcripts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Shiftuia/faro/contract"
	"github.com/klauspost/compress/zstd"
)

// ErrDigest marks bytes that do not hash to the digest their record keeps: a file
// rewritten since its run, or a damaged object.
var ErrDigest = errors.New("transcripts: the recorded bytes do not match their digest")

const (
	objectSuffix = ".zst"
	dirMode      = 0o700
	tempPrefix   = ".tmp-"
)

// Store is the directory of objects <dir>/<sha256[:2]>/<sha256>.zst (0600 files in 0700
// directories). It is made on the first write.
type Store struct{ dir string }

// New is the store under dir.
func New(dir string) *Store { return &Store{dir: dir} }

// Path is the object of the uncompressed bytes whose sha256 is sha, whether or not
// it exists.
func (s *Store) Path(sha contract.SHA256) contract.AbsPath {
	return contract.AbsPath(filepath.Join(s.dir, string(sha[:2]), string(sha)+objectSuffix))
}

// Has reports whether the object of sha is there.
func (s *Store) Has(sha contract.SHA256) bool {
	info, err := os.Lstat(string(s.Path(sha)))
	return err == nil && info.Mode().IsRegular()
}

// Move stores the first n bytes of src, which must hash to sha, and removes src. A
// source whose bytes are already stored is removed too, so a move interrupted
// after its object was written ends the same way.
func (s *Store) Move(src string, sha contract.SHA256, n int) (contract.AbsPath, error) {
	path, err := s.store(src, sha, n)
	if err != nil {
		return "", err
	}
	if err := os.Remove(src); err != nil {
		return "", err
	}
	return path, nil
}

// Copy stores the first n bytes of src, which must hash to sha, and leaves src: a
// transcript a CLI keeps in its own home for a later resume (ADR 0033).
func (s *Store) Copy(src string, sha contract.SHA256, n int) (contract.AbsPath, error) {
	return s.store(src, sha, n)
}

// store writes the object of src's first n bytes unless it is there, after checking
// them against sha: bytes that fail leave no object and src untouched.
func (s *Store) store(src string, sha contract.SHA256, n int) (contract.AbsPath, error) {
	if len(sha) != 64 || n < 0 {
		return "", fmt.Errorf("transcripts: %q is no digest of %d bytes", sha, n)
	}
	file, err := openRegular(src)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	path := s.Path(sha)
	if s.Has(sha) {
		return path, checkDigest(file, sha, n)
	}
	return path, s.write(io.LimitReader(file, int64(n)), sha, n)
}

// Put stores data as the object of its own digest unless it is there, and returns the digest and
// the object. It is how a derived document (ADR 0035) becomes an object: the same bytes are the same
// object, so a repeated Put writes nothing.
func (s *Store) Put(data []byte) (contract.SHA256, contract.AbsPath, error) {
	sha := digest(data)
	path := s.Path(sha)
	if s.Has(sha) {
		return sha, path, nil
	}
	return sha, path, s.write(bytes.NewReader(data), sha, len(data))
}

// write compresses the n bytes of in, which must hash to sha, into the object of sha.
func (s *Store) write(in io.Reader, sha contract.SHA256, n int) error {
	if err := os.MkdirAll(s.dir, dirMode); err != nil {
		return err
	}
	// The object appears under its name only whole and checked: a crash leaves a
	// temp file in the store's root, never a partial object.
	temp, err := os.CreateTemp(s.dir, tempPrefix+"*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	encoder, err := zstd.NewWriter(temp, zstd.WithEncoderConcurrency(1))
	if err != nil {
		_ = temp.Close()
		return err
	}
	sum := sha256.New()
	copied, err := io.Copy(io.MultiWriter(sum, encoder), in)
	err = errors.Join(err, encoder.Close(), temp.Sync(), temp.Close())
	if err != nil {
		return err
	}
	if copied != int64(n) || hex.EncodeToString(sum.Sum(nil)) != string(sha) {
		return ErrDigest
	}
	path := s.Path(sha)
	if err := os.Mkdir(filepath.Dir(string(path)), dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return os.Rename(temp.Name(), string(path))
}

// ReadKept reads the file a record names, or when that is gone the object of its digest: a record
// is repointed at its object only after the object is written.
func (s *Store) ReadKept(path string, sha contract.SHA256, n int) ([]byte, error) {
	data, err := Read(path, sha, n)
	if errors.Is(err, fs.ErrNotExist) {
		data, err = Read(string(s.Path(sha)), sha, n)
	}
	return data, err
}

// Read returns the first n bytes of the file at path, an object or a run's raw file,
// only when they hash to sha. A file that does not is ErrDigest; one that is gone is
// fs.ErrNotExist.
func Read(path string, sha contract.SHA256, n int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	var in io.Reader = file
	if strings.HasSuffix(path, objectSuffix) {
		decoder, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		defer decoder.Close()
		in = decoder
	}
	data, err := io.ReadAll(io.LimitReader(in, int64(n)))
	switch {
	case err != nil && strings.HasSuffix(path, objectSuffix):
		return nil, fmt.Errorf("%w: %v", ErrDigest, err)
	case err != nil:
		return nil, err
	case len(data) != n || digest(data) != sha:
		return nil, ErrDigest
	}
	return data, nil
}

func digest(data []byte) contract.SHA256 {
	sum := sha256.Sum256(data)
	return contract.SHA256(hex.EncodeToString(sum[:]))
}

// openRegular opens the regular file at path, never a link or a pipe put in its
// place.
func openRegular(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("transcripts: %s is not a regular file", path)
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("transcripts: %s is not a regular file", path)
	}
	return file, nil
}

// checkDigest reads the first n bytes of file and compares them with sha.
func checkDigest(file *os.File, sha contract.SHA256, n int) error {
	sum := sha256.New()
	if copied, err := io.Copy(sum, io.LimitReader(file, int64(n))); err != nil || copied != int64(n) {
		return errors.Join(ErrDigest, err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != string(sha) {
		return ErrDigest
	}
	return nil
}
