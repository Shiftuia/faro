package codexcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/worker"
)

// Secrets validates one account's login file (ADR 0029, amended): `<CODEX_HOME>/auth.json`, an
// existing owner-only 0600 regular file, never a symlink, holding a ChatGPT login (access and
// refresh tokens). Codex reads and refreshes the file in place, and a refresh invalidates every
// copy, so no secret is ever handed over: the account is its home, which a turn names and a
// container mounts. Checked again before every container turn, so a file swapped out after the
// daemon started is never trusted stale. The returned error never names a token.
func (r *Runner) Secrets(path string) ([]worker.Secret, error) {
	if filepath.Base(path) != loginFile {
		return nil, fmt.Errorf("token_file %s must be named %s in the account's CODEX_HOME", path, loginFile)
	}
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
	var login struct {
		Tokens struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(raw, &login) != nil || login.Tokens.Access == "" || login.Tokens.Refresh == "" {
		return nil, fmt.Errorf("token_file %s must hold a ChatGPT login (codex login)", path)
	}
	return nil, nil
}
