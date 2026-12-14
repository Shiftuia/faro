package podman

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Sweep lists every container Podman still records, including a stopped one. A listing's own name
// alone, never an inspected label, decides whether it is ever touched: only a name that is
// "faro-" plus 32 lowercase hex, the run id with its dashes re-inserted, is a candidate. owned
// decides whether that run is still alive; a stale one is force-removed by its name, absence
// tolerated. owned's error aborts the sweep at once, before removing a container whose ownership
// it could not verify (INV-3).
func (r *Runtime) Sweep(ctx context.Context, owned func(context.Context, contract.UUID) (bool, error)) error {
	return r.sweep(ctx, []string{"ps", "--all", "--format", "json"}, owned)
}

// SweepStale force-removes every run's container created more than age ago, whatever its run: a
// container the machine holds past the job's wall budget belongs to no live run, the budget being what
// its own timeout enforces. Containers of any other name stay.
func (r *Runtime) SweepStale(ctx context.Context, age time.Duration) error {
	return r.sweep(ctx, []string{"ps", "--all", "--filter", "until=" + age.String(), "--format", "json"},
		func(context.Context, contract.UUID) (bool, error) { return false, nil })
}

// sweep is Sweep over the containers list names.
func (r *Runtime) sweep(ctx context.Context, list []string, owned func(context.Context, contract.UUID) (bool, error)) error {
	out, err := r.podman(ctx, list...)
	if err != nil {
		return fmt.Errorf("adapters/podman: sweep: %w", err)
	}
	var listed []struct{ Names []string }
	if err := json.Unmarshal(out, &listed); err != nil {
		return fmt.Errorf("adapters/podman: sweep: %w", err)
	}
	for _, c := range listed {
		if len(c.Names) == 0 {
			continue
		}
		name := c.Names[0]
		run, ok := runIDFromName(name)
		if !ok {
			continue
		}
		alive, err := owned(ctx, run)
		if err != nil {
			return fmt.Errorf("adapters/podman: sweep: verify %s: %w", run, err)
		}
		if alive {
			continue
		}
		if _, err := r.podman(ctx, "rm", "-f", "--ignore", name); err != nil {
			return fmt.Errorf("adapters/podman: sweep: remove %s: %w", name, err)
		}
	}
	return nil
}

// runIDFromName reads name as a run's container name, "faro-" plus 32 lowercase hex, into the run
// id it names with its dashes re-inserted at the canonical positions; false for any other name.
func runIDFromName(name string) (contract.UUID, bool) {
	hex, ok := strings.CutPrefix(name, "faro-")
	if !ok || len(hex) != 32 || !isHex(hex) {
		return "", false
	}
	return contract.UUID(hex[0:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:32]), true
}
