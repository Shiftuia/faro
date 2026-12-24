package mcpsource

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// secretFile reaches a server with the bearer token an owner-only file holds.
type secretFile struct{ registered }

// secretBytes bounds the read: a bearer token is a header value.
const secretBytes = 16 << 10

// Check reads the file once so a bad one refuses the load, not the first turn. No error quotes its content.
func (secretFile) Check(entry contract.McpRegistryEntry) error {
	if err := check(entry, true); err != nil {
		return err
	}
	info, err := os.Lstat(string(*entry.SecretFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("secret_file does not exist")
	case err != nil:
		return errors.New("secret_file cannot be read: " + err.Error())
	case !info.Mode().IsRegular():
		return errors.New("secret_file is not a regular file")
	case info.Mode().Perm() != 0o600:
		return errors.New("secret_file is not mode 0600")
	case info.Size() > secretBytes:
		return errors.New("secret_file is too large for a token")
	}
	raw, err := os.ReadFile(string(*entry.SecretFile))
	if err != nil {
		return errors.New("secret_file cannot be read: " + err.Error())
	}
	if !visibleASCII(strings.TrimSuffix(string(raw), "\n")) {
		return errors.New("secret_file does not hold one token of visible ASCII")
	}
	return nil
}

func (secretFile) Access(entry contract.McpRegistryEntry, _ mcp.Session) contract.AgentSpecMcpServersElem {
	server := access(entry)
	server.TokenFile = entry.SecretFile
	return server
}
