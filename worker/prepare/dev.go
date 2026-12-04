package prepare

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// ErrDevSettings marks an rw-main run whose main branch contract cannot resolve a dev run: no
// [dev] table, a scratch_mib leaving no room for the stage's own memory, or a protected path
// that is empty or holds a `.` or `..` component. The run ends
// failed(protocol_error), before any container.
var ErrDevSettings = errors.New("worker/prepare: invalid dev settings")

// ErrToolchainMissing marks an rw-main run whose [dev] toolchain key names no config
// [images.<key>] row. The run ends failed(toolchain_missing), before any container.
var ErrToolchainMissing = errors.New("worker/prepare: unconfigured toolchain key")

// FloorProtectedPaths is Faro's own protected paths of a writable checkout, listed before the
// Runner's own and then the repo contract's (run-isolation: "Protected paths of a writable
// checkout").
var FloorProtectedPaths = []contract.RelPath{
	".git", "faro-contract.toml", ".github/", ".gitattributes", ".gitmodules", ".lfsconfig",
	".envrc", ".vscode/", ".devcontainer/",
}

// ResolveDev fills dev from declared, the main branch's repo contract, and the Runner's own
// runnerProtected, and returns the stage's image resolved to the toolchain's own digest-pinned
// ref. It fails closed, before any container, each refusal naming repoID and its condition:
// without declared.Dev, ErrDevSettings; scratch_mib + 512 not below memMiB, ErrDevSettings; a
// protected_paths entry with an empty, "." or ".." component, ErrDevSettings; a toolchain key
// dev.Images lacks, ErrToolchainMissing.
func ResolveDev(
	repoID contract.Key, dev *contract.DevSpec, declared *contract.RepoContract, memMiB int, runnerProtected []contract.RelPath,
) (string, error) {
	if declared == nil || declared.Dev == nil {
		return "", fmt.Errorf("worker/prepare: repo %s names no [dev] table: %w", repoID, ErrDevSettings)
	}
	settings := declared.Dev
	if settings.ScratchMiB+512 >= memMiB {
		return "", fmt.Errorf("worker/prepare: repo %s scratch_mib %d leaves no room in %d MiB: %w",
			repoID, settings.ScratchMiB, memMiB, ErrDevSettings)
	}
	if bad := firstUnmatchableProtectedPath(settings.ProtectedPaths); bad != "" {
		return "", fmt.Errorf("worker/prepare: repo %s protected_paths entry %q cannot match any checkout path: %w",
			repoID, bad, ErrDevSettings)
	}
	ref, ok := dev.Images[string(settings.Toolchain)]
	if !ok {
		return "", fmt.Errorf("worker/prepare: repo %s names toolchain %q, which config declares no [images.<key>] row for: %w",
			repoID, settings.Toolchain, ErrToolchainMissing)
	}
	scratch, toolchain := settings.ScratchMiB, settings.Toolchain
	dev.ScratchMiB = &scratch
	dev.Toolchain = &toolchain
	dev.CheckArgv = append([]string{}, settings.Check.Argv...)
	dev.Protected = slices.Concat(slices.Clone(FloorProtectedPaths), runnerProtected, settings.ProtectedPaths)
	return ref, nil
}

// firstUnmatchableProtectedPath returns the first entry of protected whose path, split on "/"
// after one allowed trailing "/", holds an empty, "." or ".." component: no checkout path ever
// has one, so such an entry would be listed to the agent and left writable. It returns "" when
// every entry can match.
func firstUnmatchableProtectedPath(protected []contract.RelPath) contract.RelPath {
	for _, entry := range protected {
		s := strings.TrimSuffix(string(entry), "/")
		for _, component := range strings.Split(s, "/") {
			if component == "" || component == "." || component == ".." {
				return entry
			}
		}
	}
	return ""
}

// ProtectedReadOnly is every outermost match of protected under workspace: an entry without "/"
// matches any path component, one with "/" the path from the root and everything below it,
// matched component by component after splitting on "/", never a regex (INV-2). A match that is a
// symlink, since a bind mount would follow it, or the checkout's own top-level .git, gets none,
// and matched directories are not descended into, since a nested match inside one is never
// outermost.
func ProtectedReadOnly(workspace string, protected []contract.RelPath) ([]contract.RelPath, error) {
	var out []contract.RelPath
	var walk func(dir string, components []string) error
	walk = func(dir string, components []string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("worker/prepare: %w", err)
		}
		for _, entry := range entries {
			path := append(slices.Clone(components), entry.Name())
			if len(path) == 1 && path[0] == ".git" {
				continue
			}
			isLink := entry.Type()&fs.ModeSymlink != 0
			if !isLink && matchesAny(protected, path) {
				out = append(out, contract.RelPath(strings.Join(path, "/")))
				continue
			}
			if entry.IsDir() && !isLink {
				if err := walk(filepath.Join(dir, entry.Name()), path); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(workspace, nil); err != nil {
		return nil, err
	}
	return out, nil
}

func matchesAny(protected []contract.RelPath, components []string) bool {
	for _, entry := range protected {
		if matchesProtected(entry, components) {
			return true
		}
	}
	return false
}

// matchesProtected applies run-isolation's protected-path rule to one entry: an entry without "/"
// matches components' own last element; one with "/" (a trailing "/" allowed) matches components
// exactly, anchored at the root.
func matchesProtected(entry contract.RelPath, components []string) bool {
	s := string(entry)
	anchored := strings.Contains(s, "/")
	s = strings.TrimSuffix(s, "/")
	if !anchored {
		return len(components) > 0 && components[len(components)-1] == s
	}
	return slices.Equal(components, strings.Split(s, "/"))
}
