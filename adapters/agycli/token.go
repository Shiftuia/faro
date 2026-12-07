package agycli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/worker"
)

// Secrets validates one account (ADR 0034): token_file is the account's HOME, an existing
// directory at an absolute, clean path and never a symlink. The CLI signs in and refreshes in
// place there, and a refresh invalidates every copy, so no secret is ever handed over: the
// account is its home, which a turn names and a container mounts. Checked again before every
// container turn. The returned error never names what the home holds.
func (r *Runner) Secrets(path string) ([]worker.Secret, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, fmt.Errorf("token_file %s must be an absolute, clean path to the account's HOME", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("token_file %s does not exist", path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("token_file %s is a symlink", path)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("token_file %s is not a directory", path)
	}
	if own, err := os.UserHomeDir(); err == nil && holds(path, own) {
		return nil, fmt.Errorf("token_file %s is or contains the faro user's own HOME: use a dedicated home per account", path)
	}
	return nil, nil
}

// holds reports whether dir is, or is an ancestor of, inner. An account home that holds the faro
// user's own HOME would mount faro's state, every workspace and the other CLIs' logins read-write
// into a container whose agent skips permission prompts.
func holds(dir, inner string) bool {
	rel, err := filepath.Rel(dir, filepath.Clean(inner))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
