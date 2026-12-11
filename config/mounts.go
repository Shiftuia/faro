package config

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// faroMountedPaths are the paths every dev container gets from Faro itself; a row's mount may
// not land on, in or over one (config.v1 host_mount.target). state_dir joins them at the call.
var faroMountedPaths = []string{"/scratch", "/tmp", "/faro", "/dev", "/proc", "/sys"}

// validateMounts checks an [images.<key>] row's mounts (config.v1 host_mount): each source an
// existing directory (followed through links, so a missing one refuses every load, not only the
// first), each target distinct and clear of Faro's own mounts, no podman --volume separator in
// either path, each env a name used once and set by nothing else on the row.
func validateMounts(key string, row contract.ImageRow, stateDir contract.AbsPath) error {
	reserved := append(slices.Clone(faroMountedPaths), string(stateDir))
	targets, envs := map[contract.AbsPath]bool{}, map[string]bool{}
	for i, m := range row.Mounts {
		at := fmt.Sprintf("config: images.%s.mounts[%d]", key, i)
		switch {
		case !validAbsPath(m.Source), strings.ContainsAny(string(m.Source), ":,"):
			return fmt.Errorf("%s source %q is not a clean absolute path without : or ,", at, m.Source)
		case !validAbsPath(m.Target), m.Target == "/", strings.ContainsAny(string(m.Target), ":,"):
			return fmt.Errorf("%s target %q is not a clean absolute path other than / without : or ,", at, m.Target)
		case targets[m.Target]:
			return fmt.Errorf("%s target %q is used by another mount of the row", at, m.Target)
		case slices.ContainsFunc(reserved, func(p string) bool { return overlaps(string(m.Target), p) }):
			return fmt.Errorf("%s target %q is, is inside or is above a path Faro mounts itself or its state dir", at, m.Target)
		}
		info, err := os.Stat(string(m.Source))
		if err != nil {
			return fmt.Errorf("%s source %q is not a directory on this host: %w", at, m.Source, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s source %q is not a directory on this host", at, m.Source)
		}
		targets[m.Target] = true
		if m.Env == nil {
			continue
		}
		if err := validMountEnv(at, *m.Env, row, envs); err != nil {
			return err
		}
		envs[*m.Env] = true
	}
	return nil
}

// validMountEnv requires name to be a variable name used once among the row's mounts and set by
// no other part of the row: not a generic thread variable, a caches env, private_env or thread_env.
func validMountEnv(at, name string, row contract.ImageRow, used map[string]bool) error {
	switch {
	case !validEnvVarName(name):
		return fmt.Errorf("%s env %q is not a valid environment variable name", at, name)
	case used[name]:
		return fmt.Errorf("%s env %s is named by another mount of the row", at, name)
	case slices.Contains(genericThreadVars, name):
		return fmt.Errorf("%s env %s is set by every dev container already", at, name)
	case row.PrivateEnv != nil && name == *row.PrivateEnv,
		slices.ContainsFunc(row.Caches, func(c contract.ToolchainCache) bool { return c.Env == name }),
		slices.ContainsFunc(row.ThreadEnv, func(e contract.ThreadEnvVar) bool { return e.Name == name }):
		return fmt.Errorf("%s env %s is set by the row's caches, private_env or thread_env", at, name)
	}
	return nil
}

// overlaps reports whether a and b are the same path or one lies inside the other, by path
// component.
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}
