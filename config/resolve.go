package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// ResolveRoots makes run_root, workspace_root, temp_root, cache_root and transcripts_dir
// (0700) and returns cfg with each resolved through its links, once, so that
// every later reader of the config, worker and GC alike, sees the same real
// paths (faro serve applies this at load; a loader validating example
// configs never would, since their roots do not exist on the machine).
func ResolveRoots(cfg contract.Config) (contract.Config, error) {
	roots := []struct {
		field string
		path  *contract.AbsPath
	}{
		{"server.run_root", &cfg.Server.RunRoot},
		{"server.workspace_root", &cfg.Server.WorkspaceRoot},
		{"server.temp_root", &cfg.Server.TempRoot},
		{"server.cache_root", &cfg.Server.CacheRoot},
		{"server.transcripts_dir", &cfg.Server.TranscriptsDir},
	}
	for _, root := range roots {
		resolved, err := resolveRoot(string(*root.path))
		if err != nil {
			return contract.Config{}, fmt.Errorf("config: %s: %w", root.field, err)
		}
		*root.path = resolved
	}
	return cfg, nil
}

// resolveRoot makes path and every missing ancestor (0700), then resolves it
// through every link on the way.
func resolveRoot(path string) (contract.AbsPath, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return contract.AbsPath(resolved), nil
}
