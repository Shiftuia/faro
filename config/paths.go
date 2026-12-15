package config

import (
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// The leaves under state_dir that a client names without loading the whole config.
const (
	RunRootLeaf     = "run"
	TranscriptsLeaf = "transcripts"
)

// DefaultStatePath is the path Faro defaults a server, hostres or maintenance path to when a
// config omits it: leaf under state_dir, as config.v1's descriptions say. cmd/faro's
// readServerPaths uses it for lock_file and unix_socket before the rest of the config is read.
func DefaultStatePath(stateDir contract.AbsPath, leaf string) contract.AbsPath {
	return contract.AbsPath(filepath.Join(string(stateDir), leaf))
}

// fillServerPathDefaults sets every server, hostres and maintenance path a config omits (decoded
// to the empty string) to its documented default under server.state_dir, before path validation
// runs.
func fillServerPathDefaults(cfg contract.Config) contract.Config {
	stateDir := cfg.Server.StateDir
	cfg.Server.DataDir = defaultedPath(cfg.Server.DataDir, stateDir, "data")
	cfg.Server.RunRoot = defaultedPath(cfg.Server.RunRoot, stateDir, RunRootLeaf)
	cfg.Server.WorkspaceRoot = defaultedPath(cfg.Server.WorkspaceRoot, stateDir, "workspace")
	cfg.Server.TempRoot = defaultedPath(cfg.Server.TempRoot, stateDir, "tmp")
	cfg.Server.UnixSocket = defaultedPath(cfg.Server.UnixSocket, stateDir, "faro.sock")
	cfg.Server.LockFile = defaultedPath(cfg.Server.LockFile, stateDir, "faro.lock")
	cfg.Server.CacheRoot = defaultedPath(cfg.Server.CacheRoot, stateDir, "cache")
	cfg.Server.TranscriptsDir = defaultedPath(cfg.Server.TranscriptsDir, stateDir, TranscriptsLeaf)
	if cfg.Hostres != nil {
		hostres := *cfg.Hostres
		hostres.SessionsFile = defaultedPath(hostres.SessionsFile, stateDir, "hostres-sessions.json")
		cfg.Hostres = &hostres
	}
	cfg.Maintenance.BackupDir = defaultedPath(cfg.Maintenance.BackupDir, stateDir, "backups")
	return cfg
}

// defaultedPath returns explicit unchanged, else the leaf's default under stateDir: a decoded
// config.v1 leaves an omitted abs_path as the empty string, never a valid absolute path.
func defaultedPath(explicit, stateDir contract.AbsPath, leaf string) contract.AbsPath {
	if explicit != "" {
		return explicit
	}
	return DefaultStatePath(stateDir, leaf)
}
