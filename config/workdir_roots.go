package config

import (
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// validateWorkdirRoots checks each workdir_roots row: its client is a configured one and its root is an existing
// canonical directory (the same rule a task's workdir meets) that neither equals, lies inside nor contains a
// directory Faro owns, so a client's folder never overlaps what Faro removes or reads as its own.
func validateWorkdirRoots(cfg contract.Config) error {
	owned := []contract.AbsPath{
		cfg.Server.StateDir, cfg.Server.RunRoot, cfg.Server.WorkspaceRoot, cfg.Server.TempRoot,
		cfg.Server.CacheRoot, cfg.Server.TranscriptsDir,
	}
	for i, row := range cfg.WorkdirRoots {
		if !slices.ContainsFunc(cfg.Clients, func(c contract.ConfigClientsElem) bool { return c.Name == row.Client }) {
			return fmt.Errorf("config: workdir_roots[%d] names unknown client %q", i, row.Client)
		}
		if err := decode.CanonicalDir(string(row.Root)); err != nil {
			return fmt.Errorf("config: workdir_roots[%d].root %q: %w", i, row.Root, err)
		}
		for _, o := range owned {
			if within(string(row.Root), string(o)) || within(string(o), string(row.Root)) {
				return fmt.Errorf("config: workdir_roots[%d].root %q overlaps %q, which Faro owns", i, row.Root, o)
			}
		}
	}
	return nil
}

// within reports path equal to or lying under dir; both are clean absolute paths.
func within(path, dir string) bool {
	return path == dir || (len(path) > len(dir) && path[:len(dir)] == dir && (dir == "/" || path[len(dir)] == '/'))
}
