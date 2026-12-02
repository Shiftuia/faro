package claudecli

import (
	"fmt"
	"os"
	"strings"

	"github.com/Shiftuia/faro/worker"
)

// oauthTokenKey is the one line a token file holds, "<oauthTokenKey>=<value>".
const oauthTokenKey = "CLAUDE_CODE_OAUTH_TOKEN"

// SecretNames names every secret Secrets reads from an account's token file.
func SecretNames() []string {
	return []string{oauthTokenKey}
}

// Secrets validates and reads one account's token file (ADR 0029): an existing
// owner-only 0600 regular file, never a symlink, holding exactly one
// CLAUDE_CODE_OAUTH_TOKEN=<value> line with a value that carries no
// surrounding whitespace. Checked again before every container turn, never
// only once at startup, so a file edited or swapped out after the daemon
// started is never trusted stale. The returned error never names the value.
func Secrets(path string) ([]worker.Secret, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("token_file %s does not exist", path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("token_file %s is a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("token_file %s is not a regular file", path)
	}
	if info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("token_file %s must be mode 0600", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("token_file %s cannot be read", path)
	}
	content := strings.TrimSuffix(string(raw), "\n")
	if content == "" || strings.Contains(content, "\n") {
		return nil, fmt.Errorf("token_file %s must hold exactly one line", path)
	}
	key, value, ok := strings.Cut(content, "=")
	if !ok || key != oauthTokenKey || value == "" || strings.TrimSpace(value) != value {
		return nil, fmt.Errorf("token_file %s must hold %s=<value>", path, oauthTokenKey)
	}
	return []worker.Secret{{Name: oauthTokenKey, Value: value}}, nil
}
