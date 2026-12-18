package decode

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CanonicalDir is nil when path is an existing directory that is absolute, clean and reached through no symlink:
// a path of that form names the same directory whenever it is read, which is what a root or a granted workdir must.
func CanonicalDir(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("not an absolute, clean path")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("not an existing directory: %w", err)
	}
	if real != path {
		return errors.New("a path component is a symlink")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("not a directory")
	}
	return nil
}

// Granted is the one rule for a client's working folder, which intake, config load and Prepare all ask so they
// cannot disagree. It lives here because the engine may import no package that owns files (tools/archcheck) and the
// generated types under contract may do no IO. It returns the root that grants path: path is a CanonicalDir lying strictly under one of roots, never a
// root itself. The error names why not.
func Granted(roots []string, path string) (root string, err error) {
	if err := CanonicalDir(path); err != nil {
		return "", fmt.Errorf("workdir %s: %w", path, err)
	}
	for _, r := range roots {
		rel, err := filepath.Rel(filepath.Clean(r), path)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return r, nil
		}
	}
	return "", fmt.Errorf("workdir %s: not strictly under a root of the client", path)
}
