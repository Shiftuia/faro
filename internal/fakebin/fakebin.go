// Package fakebin writes the executable fakes that tests put on PATH or hand to an adapter.
package fakebin

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Write puts content at path with exactly the permission bits perm, replacing any file there.
func Write(path string, content []byte, perm fs.FileMode) error {
	return WriteFrom(path, bytes.NewReader(content), perm)
}

// WriteFrom is Write for content read from src, such as a copy of the test binary.
//
// A child forked while the write descriptor is open inherits it until the child execs, so
// an exec of the finished file fails with "text file busy" (golang/go#22315); renaming a
// temp file does not help because the inode is the same. Holding the fork lock for reading
// from open to close keeps every fork of this process out of that window. The rename then
// replaces a fake that may be running, which an in-place open for writing could not.
func WriteFrom(path string, src io.Reader, perm fs.FileMode) error {
	tmp, err := writeTemp(filepath.Dir(path), src, perm)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

func writeTemp(dir string, src io.Reader, perm fs.FileMode) (name string, err error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	f, err := os.CreateTemp(dir, ".fakebin-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	_, err = io.Copy(f, src)
	// Chmod, not the create mode, so the umask never narrows the bits asked for.
	err = errors.Join(err, f.Chmod(perm), f.Close())
	return f.Name(), err
}
