package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CheckHomeAccount validates the account of a CLI whose sign-in lives in its own HOME (ADR 0034, ADR 0036):
// token_file is that home, an existing directory at an absolute, clean path and never a symlink. The CLI
// signs in and refreshes in place there, and a refresh invalidates every copy, so no secret is ever handed
// over: the account is its home, which a turn names and a container mounts. Checked again before every
// container turn. The returned error never names what the home holds.
func CheckHomeAccount(path string) error { return checkAccountHome("token_file", path) }

// CheckMCPHome validates an account's mcp_home, where its CLI keeps MCP sign-ins (ADR 0038): a dedicated home by
// CheckHomeAccount's rule, which only its owner may enter.
func CheckMCPHome(path string) error {
	if err := checkAccountHome("mcp_home", path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o700 {
		return fmt.Errorf("mcp_home %s is not mode 0700", path)
	}
	return nil
}

// checkAccountHome is the dedicated-home rule; member names the configuration member in the error.
func checkAccountHome(member, path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return fmt.Errorf("%s %s must be an absolute, clean path to the account's HOME", member, path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%s %s does not exist", member, path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s %s is a symlink", member, path)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s %s is not a directory", member, path)
	}
	if own, err := os.UserHomeDir(); err == nil && holds(path, own) {
		return fmt.Errorf("%s %s is or contains the faro user's own HOME: use a dedicated home per account", member, path)
	}
	return nil
}

// holds reports whether dir is, or is an ancestor of, inner. An account home that holds the faro
// user's own HOME would mount faro's state, every workspace and the other CLIs' logins read-write
// into a container whose agent skips permission prompts.
func holds(dir, inner string) bool {
	rel, err := filepath.Rel(dir, filepath.Clean(inner))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
