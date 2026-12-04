package prepare

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

// ErrDevSettings marks an rw-main run whose main branch contract cannot resolve a dev run: no
// [dev] table, or a scratch_mib leaving no room for the stage's own memory. The run ends
// failed(protocol_error), before any container.
var ErrDevSettings = errors.New("worker/prepare: invalid dev settings")

// ErrToolchainMissing marks an rw-main run whose [dev] toolchain key names no config
// [images.<key>] row. The run ends failed(toolchain_missing), before any container.
var ErrToolchainMissing = errors.New("worker/prepare: unconfigured toolchain key")

// ResolveDev fills dev from declared, the main branch's repo contract, and returns the stage's
// image resolved to the toolchain's own digest-pinned ref. It fails closed, before any container,
// each refusal naming repoID and its condition: without declared.Dev, ErrDevSettings; scratch_mib
// + 512 not below memMiB, ErrDevSettings; a toolchain key dev.Images lacks, ErrToolchainMissing.
func ResolveDev(repoID contract.Key, dev *contract.DevSpec, declared *contract.RepoContract, memMiB int) (string, error) {
	if declared == nil || declared.Dev == nil {
		return "", fmt.Errorf("worker/prepare: repo %s names no [dev] table: %w", repoID, ErrDevSettings)
	}
	settings := declared.Dev
	if settings.ScratchMiB+512 >= memMiB {
		return "", fmt.Errorf("worker/prepare: repo %s scratch_mib %d leaves no room in %d MiB: %w",
			repoID, settings.ScratchMiB, memMiB, ErrDevSettings)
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
	dev.Protected = slices.Clone(settings.ProtectedPaths)
	return ref, nil
}
