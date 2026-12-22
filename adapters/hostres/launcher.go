package hostres

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

var _ broker.Launcher = (*Manager)(nil)

// ResolveExecutable finds the absolute path of the executable the service
// manager starts under `hostres exec` (ADR 0031): an explicit
// hostres.executable overrides lookup on the daemon's own PATH, since the
// unit manager does not share it. Either way the result must name a
// regular, executable file, never a directory.
func ResolveExecutable(cfg contract.Config) (string, error) {
	name := "hostres"
	if cfg.Hostres != nil && cfg.Hostres.Executable != nil {
		name = string(*cfg.Hostres.Executable)
	}
	resolved, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("hostres: executable %q: %w", name, err)
	}
	return resolved, nil
}

// launcherExits is what the exit status of `hostres exec` means while the payload
// was never entered. A payload can exit with the same numbers, so they say nothing
// once it was.
func launcherExits() map[int]contract.FailureClass {
	return map[int]contract.FailureClass{
		wire.ExitLeaseLost:   contract.FailureClassCapacityLost,
		wire.ExitUnavailable: contract.FailureClassSpawnError,
		wire.ExitUsage:       contract.FailureClassSpawnError,
	}
}

// Launch wraps the payload in `hostres exec`, which confirms the lease before
// anything of the payload runs. It reads the lease anew, so that the grant it
// hands out is one this process read, in the current history, from the current
// session, and it replaces lease.json in the writer turn that checks the run
// still accepts that grant. It needs Run running, and answers
// broker.ErrUnavailable when there is no such grant to hand out now.
func (m *Manager) Launch(ctx context.Context, run broker.Run, payload []string) (broker.Launch, error) {
	var none broker.Launch
	if m.executableErr != nil {
		return none, m.executableErr
	}
	unavailable := func(cause error) error {
		return fmt.Errorf("%w: no grant to start run %s: %w", broker.ErrUnavailable, run.ID, cause)
	}
	stored, err := m.state.HostresRun(ctx, run.ID)
	if err != nil {
		return none, err
	}
	switch {
	case stored.LeaseID == "" || !accepts(stored):
		return none, unavailable(errors.New("hostres: the run holds no lease it still accepts"))
	case !m.isReady():
		return none, unavailable(errNoSession)
	}
	cursor, err := m.cursor(ctx)
	if err != nil {
		return none, err
	}
	// Only a grant read from here on counts: a read that finds the manager
	// halted keeps none.
	m.forgetGrant(run.ID)
	if _, err := m.refresh(ctx, cursor.HistoryGen, stored.LeaseID, 0); err != nil {
		return none, unavailable(err)
	}
	current, ref, confirmed, err := m.confirmedGrant(ctx, run.ID)
	if err != nil {
		return none, err
	}
	kept, read := m.grantOf(run.ID)
	if !confirmed || !read || kept.ref.LeaseID != ref.LeaseID || len(kept.env) == 0 || current.Job == nil {
		return none, unavailable(errors.New("hostres: the lease is not granted"))
	}
	handed, err := m.handOff(ctx, run.ID, string(current.Job.Paths.RunDir), ref)
	if err != nil {
		return none, err
	}
	if !handed {
		return none, unavailable(errors.New("hostres: the run no longer accepts the grant"))
	}
	return broker.Launch{
		Argv:           slices.Concat([]string{m.executable, "exec", "--"}, payload),
		Env:            kept.env,
		Slice:          ref.Slice,
		MemoryMaxBytes: memoryMaxBytes(kept.memMaxMiB),
		Exits:          launcherExits(),
	}, nil
}

// memoryMaxBytes is the grant's memory ceiling in bytes, nil when unlimited.
func memoryMaxBytes(mib *int) *uint64 {
	if mib == nil {
		return nil
	}
	limit := uint64(*mib) << 20
	return &limit
}
