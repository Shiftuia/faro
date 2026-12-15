package prepare

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// gitReadTarget is where every dev container finds the mounted token file (run-isolation: "A
// read-only git credential in dev containers").
const gitReadTarget = "/faro/git-read-token"

// ErrDevSettings marks an rw-main run whose main branch contract cannot resolve a dev run: no
// [dev] table, or a scratch_mib leaving no room for the stage's own memory. The run ends
// failed(protocol_error), before any container.
var ErrDevSettings = errors.New("worker/prepare: invalid dev settings")

// ErrToolchainMissing marks an rw-main run whose [dev] toolchain key names no config
// [images.<key>] row. The run ends failed(toolchain_missing), before any container.
var ErrToolchainMissing = errors.New("worker/prepare: unconfigured toolchain key")

// ResolveToolchain fills dev from declared, the main branch's repo contract, and returns the
// stage's image resolved to the toolchain's own digest-pinned ref. It fails closed, before any
// container, each refusal naming repoID and its condition: without declared.Dev, ErrDevSettings;
// scratch_mib + 512 not below memMiB, ErrDevSettings; a toolchain key dev.Images lacks,
// ErrToolchainMissing.
func ResolveToolchain(repoID contract.Key, dev *contract.DevSpec, declared *contract.RepoContract, memMiB int) (string, error) {
	settings, err := requireDev(declared, repoID, memMiB)
	if err != nil {
		return "", err
	}
	ref, err := lookupToolchain(repoID, dev, settings)
	if err != nil {
		return "", err
	}
	scratch, toolchain := settings.ScratchMiB, settings.Toolchain
	dev.ScratchMiB = &scratch
	dev.Toolchain = &toolchain
	dev.CheckArgv = append([]string{}, settings.Check.Argv...)
	dev.Protected = protectedPaths(dev, settings.ProtectedPaths)
	return ref, nil
}

// requireDevTable is declared's [dev] table, or ErrDevSettings naming repoID and which part of its contract is
// missing: the whole faro-contract.toml (a repo without one declares nothing) or its [dev] table.
func requireDevTable(declared *contract.RepoContract, repoID contract.Key) (*contract.DevSettings, error) {
	switch {
	case declared == nil:
		return nil, fmt.Errorf("worker/prepare: repo %s has no faro-contract.toml, so it names no [dev] table: %w", repoID, ErrDevSettings)
	case declared.Dev == nil:
		return nil, fmt.Errorf("worker/prepare: repo %s names no [dev] table: %w", repoID, ErrDevSettings)
	}
	return declared.Dev, nil
}

// requireDev is declared's [dev] table, or ErrDevSettings naming repoID: without one, or with a
// scratch_mib that leaves no room for the stage's own memory in memMiB.
func requireDev(declared *contract.RepoContract, repoID contract.Key, memMiB int) (*contract.DevSettings, error) {
	settings, err := requireDevTable(declared, repoID)
	if err != nil {
		return nil, err
	}
	if settings.ScratchMiB+512 >= memMiB {
		return nil, fmt.Errorf("worker/prepare: repo %s scratch_mib %d leaves no room in %d MiB: %w",
			repoID, settings.ScratchMiB, memMiB, ErrDevSettings)
	}
	return settings, nil
}

// ServesDev is nil when declared can serve a dev run of repoID, so intake refuses at once what Prepare would
// refuse later: a [dev] table, and a toolchain key that known names (the config's [images.<key>] rows).
// Prepare's own refusals stay the owner of the rest: scratch_mib depends on the capacity a run is given.
func ServesDev(declared *contract.RepoContract, repoID contract.Key, known func(toolchain string) bool) error {
	settings, err := requireDevTable(declared, repoID)
	if err != nil {
		return err
	}
	if !known(string(settings.Toolchain)) {
		return toolchainMissing(repoID, settings)
	}
	return nil
}

// lookupToolchain is the digest-pinned image ref of settings' toolchain key in dev.Images, or
// ErrToolchainMissing naming repoID.
func lookupToolchain(repoID contract.Key, dev *contract.DevSpec, settings *contract.DevSettings) (string, error) {
	ref, ok := dev.Images[string(settings.Toolchain)]
	if !ok {
		return "", toolchainMissing(repoID, settings)
	}
	return ref, nil
}

func toolchainMissing(repoID contract.Key, settings *contract.DevSettings) error {
	return fmt.Errorf("worker/prepare: repo %s names toolchain %q, which config declares no [images.<key>] row for: %w",
		repoID, settings.Toolchain, ErrToolchainMissing)
}

// protectedPaths is the main branch contract's protected_paths, published empty when the job's
// own writes_protected_paths lets this run change them: what it wrote is then protected by its
// output instead of by the contract (work-types-and-roles: "Who writes protected paths").
func protectedPaths(dev *contract.DevSpec, declared []contract.RelPath) []contract.RelPath {
	if dev.WritesProtectedPaths != nil && *dev.WritesProtectedPaths {
		return []contract.RelPath{}
	}
	return slices.Clone(declared)
}

// ResolveProtected fills dev.Protected from declared's [dev] table, the one part of it an integrate run reads: it runs no
// container, so no toolchain, scratch or check applies, but a conflict on a protected path ends conflict_protected. It
// fails closed as ResolveCheck does on a repo with no [dev] table, ErrDevSettings.
func ResolveProtected(repoID contract.Key, dev *contract.DevSpec, declared *contract.RepoContract) error {
	settings, err := requireDevTable(declared, repoID)
	if err != nil {
		return err
	}
	dev.Protected = protectedPaths(dev, settings.ProtectedPaths)
	return nil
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
// reserved toolchain key, resolves it through dev.Images too and sets dev.Toolchain from declared;
// a check stage naming its own image key already has dev.Toolchain set by core, which this leaves
// untouched. It returns that image ref and the check's published spec from [dev.check] (env,
// timeout_s and output_bytes, their defaults applied) for the caller to copy onto job.Spec.Check,
// and fills dev.CheckArgv. It fails closed, before any container, each refusal naming repoID and
// its condition: without declared.Dev, ErrDevSettings; scratch_mib + 512 not below memMiB,
// ErrDevSettings; a reserved toolchain key dev.Images lacks, ErrToolchainMissing; a duplicate or
// malformed env name, ErrDevSettings.
func ResolveCheck(
	repoID contract.Key, dev *contract.DevSpec, declared *contract.RepoContract, memMiB int, image string,
) (string, contract.CheckSpec, error) {
	settings, err := requireDev(declared, repoID, memMiB)
	if err != nil {
		return "", contract.CheckSpec{}, err
	}
	ref := image
	if image == checkToolchainImageKey {
		if ref, err = lookupToolchain(repoID, dev, settings); err != nil {
			return "", contract.CheckSpec{}, err
		}
		toolchain := settings.Toolchain
		dev.Toolchain = &toolchain
	}
	timeoutS := checkDefaultTimeoutS
	if settings.Check.TimeoutS != nil {
		timeoutS = *settings.Check.TimeoutS
	}
	outputBytes := checkDefaultOutputBytes
	if settings.Check.OutputBytes != nil {
		outputBytes = *settings.Check.OutputBytes
	}
	env, err := checkEnv(settings.Check.Env)
	if err != nil {
		return "", contract.CheckSpec{}, fmt.Errorf("worker/prepare: repo %s: %w: %w", repoID, ErrDevSettings, err)
	}
	scratch := settings.ScratchMiB
	dev.ScratchMiB = &scratch
	dev.CheckArgv = append([]string{}, settings.Check.Argv...)
	dev.Protected = protectedPaths(dev, settings.ProtectedPaths)
	return ref, contract.CheckSpec{Env: env, TimeoutS: &timeoutS, OutputBytes: &outputBytes}, nil
}

// PublishLaunch fills dev.Launch from the lease's cpuTokens, dev.GitRead and the resolved
// toolchain's facts in dev.Toolchains, keyed by dev.Toolchain: on the container itself first the
// generic thread budget the broker port owns (broker.ThreadBudget) and the toolchain's thread_env; the token file read-only at gitReadTarget when a
// credential is configured, then each of the toolchain's cache directories read-write at the same path,
// made 0700 when missing and never emptied; on the container itself, the
// credential's GIT_CONFIG_* pairs, then the toolchain's private_env set to the credential's
// prefixes comma-joined when both are non-empty, then each cache's env. Both lists are set, never
// nil, so a job with neither publishes a launch of the thread budget alone (run-isolation: "One module cache per
// toolchain"). Called after ResolveToolchain or ResolveCheck has set dev.Toolchain.
func PublishLaunch(dev *contract.DevSpec, cpuTokens int) error {
	launch := contract.DevLaunch{Mounts: []contract.DevLaunchMountsElem{}, Env: broker.ThreadBudget(cpuTokens)}
	if dev.GitRead != nil {
		launch.Mounts = append(launch.Mounts, contract.DevLaunchMountsElem{
			Source: dev.GitRead.TokenFile, Target: gitReadTarget, ReadOnly: true,
		})
		launch.Env = append(launch.Env, gitCredentialEnv(dev.GitRead.URL)...)
	}
	var facts contract.ToolchainFacts
	if dev.Toolchain != nil {
		facts = dev.Toolchains[string(*dev.Toolchain)]
	}
	launch.Env = append(launch.Env, toolchainThreadEnv(facts.ThreadEnv, cpuTokens)...)
	if dev.GitRead != nil && facts.PrivateEnv != nil && len(dev.GitRead.PrivateModules) > 0 {
		launch.Env = append(launch.Env, contract.DevLaunchEnvElem{
			Name: *facts.PrivateEnv, Value: strings.Join(dev.GitRead.PrivateModules, ","),
		})
	}
	for _, c := range facts.Caches {
		if err := os.MkdirAll(string(c.Dir), 0o700); err != nil {
			return fmt.Errorf("worker/prepare: toolchain cache %s: %w", c.Dir, err)
		}
		launch.Mounts = append(launch.Mounts, contract.DevLaunchMountsElem{Source: c.Dir, Target: c.Dir})
		launch.Env = append(launch.Env, contract.DevLaunchEnvElem{Name: c.Env, Value: string(c.Dir)})
	}
	if err := publishRowMounts(&launch, facts); err != nil {
		return err
	}
	dev.Launch = &launch
	return nil
}

// publishRowMounts adds the toolchain row's host mounts, read-only after the cache, each env set
// to its target, and its /dev/shm size. A source that is no directory now, though config loaded
// with it, ends the run failed(toolchain_missing) before any container: Faro never creates it.
func publishRowMounts(launch *contract.DevLaunch, facts contract.ToolchainFacts) error {
	for _, m := range facts.Mounts {
		if info, err := os.Stat(string(m.Source)); err != nil || !info.IsDir() {
			return fmt.Errorf("worker/prepare: mount source %s is not a directory on this host: %w", m.Source, ErrToolchainMissing)
		}
		launch.Mounts = append(launch.Mounts, contract.DevLaunchMountsElem{Source: m.Source, Target: m.Target, ReadOnly: true})
		if m.Env != nil {
			launch.Env = append(launch.Env, contract.DevLaunchEnvElem{Name: *m.Env, Value: string(m.Target)})
		}
	}
	launch.ShmMiB = facts.ShmMiB
	return nil
}

// MakeScratch gives a run whose toolchain keeps /scratch on disk its own empty directory under
// the run's temp dir (outside the workspace, so never harvested), 0700, and publishes it as
// dev.launch.scratch_dir. A directory left by an earlier Prepare is emptied first.
func MakeScratch(job contract.Job, temp string) error {
	if job.Dev == nil || job.Dev.Launch == nil || job.Dev.Toolchain == nil {
		return nil
	}
	place := job.Dev.Toolchains[string(*job.Dev.Toolchain)].Scratch
	if place == nil || *place != contract.ScratchPlaceDisk {
		return nil
	}
	dir := filepath.Join(temp, "scratch")
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("worker/prepare: scratch %s: %w", dir, err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("worker/prepare: scratch %s: %w", dir, err)
	}
	abs := contract.AbsPath(dir)
	job.Dev.Launch.ScratchDir = &abs
	return nil
}

// toolchainThreadEnv is the toolchain row's thread_env with every {threads} replaced by the
// thread budget; strings.ReplaceAll is no pattern match (INV-2).
func toolchainThreadEnv(declared []contract.ThreadEnvVar, cpuTokens int) []contract.DevLaunchEnvElem {
	threads := strconv.Itoa(max(cpuTokens, 1))
	out := make([]contract.DevLaunchEnvElem, 0, len(declared))
	for _, e := range declared {
		out = append(out, contract.DevLaunchEnvElem{Name: e.Name, Value: strings.ReplaceAll(e.Value, "{threads}", threads)})
	}
	return out
}

// gitCredentialEnv is the GIT_CONFIG_COUNT/KEY/VALUE triple scoping credential.<url>.helper to a
// shell command that answers a "get" request, the only one a fetch makes, with a fixed username
// and the mounted token file's one line as password: git's fill refuses to complete, and so never
// reaches the password it already has, without a username too. The read builtin, not an external
// command, reads the file, so no toolchain image's own PATH decides whether the helper works. The
// token never appears in the value itself, which names only gitReadTarget.
func gitCredentialEnv(url string) []contract.DevLaunchEnvElem {
	helper := `!f() { test "$1" = get || exit 0; IFS= read -r t < ` + gitReadTarget +
		`; printf 'username=faro-git-read\npassword=%s\n' "$t"; }; f`
	return []contract.DevLaunchEnvElem{
		{Name: "GIT_CONFIG_COUNT", Value: "1"},
		{Name: "GIT_CONFIG_KEY_0", Value: "credential." + url + ".helper"},
		{Name: "GIT_CONFIG_VALUE_0", Value: helper},
	}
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
