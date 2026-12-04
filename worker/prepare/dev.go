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
	"github.com/Shiftuia/faro/harvest"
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

// checkToolchainImageKey is work-type.v2's reserved image key: worker/prepare cannot import
// core/graph (ADR layering), so it names the same reserved word graph.ReservedToolchainImageKey
// does, literally.
const checkToolchainImageKey = "repo-toolchain"

// Defaults of a repo contract's [dev.check] table, applied when timeout_s or output_bytes is
// absent (run-isolation: "Check output and time").
const (
	checkDefaultTimeoutS    = 1800
	checkDefaultOutputBytes = 16 * 1024 * 1024
)

// ResolveCheck fills dev's scratch_mib from declared's [dev] table and, when image names the
// reserved toolchain key, resolves it through dev.Images too; it returns that image ref and the
// check's published spec from [dev.check] (env, timeout_s and output_bytes, their defaults
// applied) for the caller to copy onto job.Spec.Check, and fills dev.CheckArgv. It fails closed,
// before any container, each refusal naming repoID and its condition: without declared.Dev,
// ErrDevSettings; scratch_mib + 512 not below memMiB, ErrDevSettings; a reserved toolchain key
// dev.Images lacks, ErrToolchainMissing; a duplicate or malformed env name, ErrDevSettings; a
// timeout_s not below wallS, ErrDevSettings.
func ResolveCheck(
	repoID contract.Key, dev *contract.DevSpec, declared *contract.RepoContract, memMiB, wallS int, image string,
) (string, contract.CheckSpec, error) {
	if declared == nil || declared.Dev == nil {
		return "", contract.CheckSpec{}, fmt.Errorf("worker/prepare: repo %s names no [dev] table: %w", repoID, ErrDevSettings)
	}
	settings := declared.Dev
	if settings.ScratchMiB+512 >= memMiB {
		return "", contract.CheckSpec{}, fmt.Errorf("worker/prepare: repo %s scratch_mib %d leaves no room in %d MiB: %w",
			repoID, settings.ScratchMiB, memMiB, ErrDevSettings)
	}
	ref := image
	if image == checkToolchainImageKey {
		r, ok := dev.Images[string(settings.Toolchain)]
		if !ok {
			return "", contract.CheckSpec{}, fmt.Errorf(
				"worker/prepare: repo %s names toolchain %q, which config declares no [images.<key>] row for: %w",
				repoID, settings.Toolchain, ErrToolchainMissing)
		}
		ref = r
	}
	timeoutS := checkDefaultTimeoutS
	if settings.Check.TimeoutS != nil {
		timeoutS = *settings.Check.TimeoutS
	}
	if timeoutS >= wallS {
		return "", contract.CheckSpec{}, fmt.Errorf(
			"worker/prepare: repo %s check timeout_s %d is not below the run's wall budget %d: %w",
			repoID, timeoutS, wallS, ErrDevSettings)
	}
	outputBytes := checkDefaultOutputBytes
	if settings.Check.OutputBytes != nil {
		outputBytes = *settings.Check.OutputBytes
	}
	env, err := checkEnv(settings.Check.Env)
	if err != nil {
		return "", contract.CheckSpec{}, fmt.Errorf("worker/prepare: repo %s: %w: %w", repoID, ErrDevSettings, err)
	}
	scratch, toolchain := settings.ScratchMiB, settings.Toolchain
	dev.ScratchMiB = &scratch
	dev.Toolchain = &toolchain
	dev.CheckArgv = append([]string{}, settings.Check.Argv...)
	// The check's clone is writable whole (work-types-and-roles: "Published settings"):
	// dev.Protected is provenance alone here, and dev.ReadOnly, which actually restricts the
	// mount, stays empty.
	dev.Protected = slices.Concat(slices.Clone(FloorProtectedPaths), settings.ProtectedPaths)
	return ref, contract.CheckSpec{Env: env, TimeoutS: &timeoutS, OutputBytes: &outputBytes}, nil
}

// checkEnv turns declared's [dev.check] env into the job's own CheckSpecEnvElem list, refusing a
// name that is not ASCII letters, digits and underscore not starting with a digit, a duplicate
// name, or a value holding NUL.
func checkEnv(declared []contract.EnvVar) ([]contract.CheckSpecEnvElem, error) {
	seen := make(map[string]bool, len(declared))
	out := make([]contract.CheckSpecEnvElem, 0, len(declared))
	for _, e := range declared {
		if !validEnvName(e.Name) {
			return nil, errors.New("invalid env name " + e.Name)
		}
		if seen[e.Name] {
			return nil, errors.New("duplicate env name " + e.Name)
		}
		if strings.ContainsRune(e.Value, 0) {
			return nil, errors.New("env " + e.Name + " value holds NUL")
		}
		seen[e.Name] = true
		out = append(out, contract.CheckSpecEnvElem(e))
	}
	return out, nil
}

// validEnvName enforces repo-contract.v1's env_var.name: ASCII letters, digits and underscore,
// not starting with a digit (a byte loop, INV-2).
func validEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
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
			if !isLink && harvest.MatchesAnyProtected(protected, path) {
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
