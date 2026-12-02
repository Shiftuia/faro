package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// The environment variables the daemon reads to isolate every agent run in
// its own container, and passes, with the daemon and deployment IDs, to
// every unit it starts.
const (
	agentImageEnv       = "FARO_AGENT_IMAGE"
	modelProxySocketEnv = "FARO_MODEL_PROXY_SOCKET"
	daemonInstanceEnv   = "FARO_DAEMON_INSTANCE_ID"
	deploymentIDEnv     = "FARO_DEPLOYMENT_ID"
)

// The environment variables every unit carries for a Deliverer adapter's own
// settings (ADR 0031): the unit payload reads no config.
const (
	gitCredentialHelperEnv = "FARO_GIT_CREDENTIAL_HELPER"
	gitSEnv                = "FARO_GIT_S"
	gitFetchSEnv           = "FARO_GIT_FETCH_S"
)

// verifyAgentImage refuses an image that is not pinned by digest, naming the
// environment variable a misconfiguration names.
func verifyAgentImage(image string) error {
	if image == "" {
		return fmt.Errorf("faro: %s is required", agentImageEnv)
	}
	_, digest, ok := strings.Cut(image, "@sha256:")
	if !ok || len(digest) != 64 || !isLowerHex(digest) {
		return fmt.Errorf("faro: %s must be pinned by digest: %s", agentImageEnv, image)
	}
	return nil
}

// verifyModelProxySocket refuses a socket path that cannot be found or is
// not a socket.
func verifyModelProxySocket(path string) error {
	if path == "" {
		return fmt.Errorf("faro: %s is required", modelProxySocketEnv)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("faro: %s: %w", modelProxySocketEnv, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("faro: %s is not a socket: %s", modelProxySocketEnv, path)
	}
	return nil
}

func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isUUID checks the canonical lowercase UUIDv7 format without regex
// (INV-2): every id faro itself generates is a UUIDv7 (AGENTS.md "Ids"), so
// its version and variant nibbles, not only its shape, are what a forged or
// truncated one would get wrong.
func isUUID(s string) bool {
	return len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' &&
		isLowerHex(s[0:8]) && isLowerHex(s[9:13]) && isLowerHex(s[14:18]) && isLowerHex(s[19:23]) && isLowerHex(s[24:36]) &&
		s[14] == '7' && strings.ContainsRune("89ab", rune(s[19]))
}

// uuidv7 is a fresh UUIDv7, generated outside the pure core (INV-6): now's
// milliseconds followed by random bits.
func uuidv7(now time.Time) contract.UUID {
	var u [16]byte
	// crypto/rand.Read always fills the slice; it crashes the process rather
	// than fail.
	_, _ = rand.Read(u[6:])
	ms := now.UnixMilli()
	for i := range 6 {
		u[i] = byte(ms >> (40 - 8*i))
	}
	u[6] = 0x70 | (u[6] & 0x0f)
	u[8] = 0x80 | (u[8] & 0x3f)
	var dst [36]byte
	hex.Encode(dst[0:8], u[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], u[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], u[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], u[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], u[10:16])
	return contract.UUID(dst[:])
}

// deploymentFile is the data directory's own record of its deployment id.
const deploymentFile = "deployment-id"

// readOrCreateDeploymentID is this data directory's stable deployment id,
// persisted across daemon generations: read if
// present, generated fresh and written once otherwise.
func readOrCreateDeploymentID(dataDir string) (contract.UUID, error) {
	path := filepath.Join(dataDir, deploymentFile)
	raw, err := os.ReadFile(path)
	if err == nil {
		id := contract.UUID(strings.TrimSpace(string(raw)))
		if !isUUID(string(id)) {
			return "", fmt.Errorf("faro: %s names a malformed deployment id", path)
		}
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("faro: read %s: %w", path, err)
	}
	id := uuidv7(time.Now())
	// Written to a temporary name first and published by rename, so the final
	// name sees one atomic creation and never a write to its own bytes: a
	// watcher of the data directory observes its publication, never its
	// content changing after.
	tmp := path + ".tmp-" + string(id)
	if err := os.WriteFile(tmp, []byte(string(id)+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("faro: write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("faro: publish %s: %w", path, err)
	}
	return id, nil
}
