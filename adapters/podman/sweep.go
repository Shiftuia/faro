package podman

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Shiftuia/faro/contract"
)

// Sweep lists every container Podman still records, including a stopped one,
// across every daemon generation. A listing is only a candidate: faro.run
// alone, read from it, decides whether to inspect it at all. Candidate's
// freshly inspected labels, not the listing's, decide whether it is ever
// touched, since a container can change between the two (ADR 0026 round 2).
// Only one with a well-formed faro.run and faro.instance inspected is asked
// about through owned, and only its immutable inspected ID, never its name,
// is ever removed. owned's error, or one inspecting a candidate, aborts the
// sweep at once, before removing a container whose ownership it could not
// verify (INV-3).
func (r *Runtime) Sweep(ctx context.Context, owned func(context.Context, contract.UUID) (bool, error)) error {
	out, err := r.podman(ctx, "ps", "--all", "--format", "json")
	if err != nil {
		return fmt.Errorf("adapters/podman: sweep: %w", err)
	}
	var listed []struct {
		ID     string
		Names  []string
		Labels map[string]string
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		return fmt.Errorf("adapters/podman: sweep: %w", err)
	}
	for _, c := range listed {
		run, ok := c.Labels["faro.run"]
		if !ok || run == "" {
			continue
		}
		target := c.ID
		if len(c.Names) > 0 && c.Names[0] != "" {
			target = c.Names[0]
		}
		id, verified, valid, err := r.verifiedLabels(ctx, target)
		if err != nil {
			return fmt.Errorf("adapters/podman: sweep: inspect %s: %w", target, err)
		}
		if !valid {
			continue
		}
		alive, err := owned(ctx, contract.UUID(verified))
		if err != nil {
			return fmt.Errorf("adapters/podman: sweep: verify %s: %w", verified, err)
		}
		if alive {
			continue
		}
		if _, err := r.podman(ctx, "rm", "-f", "--ignore", id); err != nil {
			return fmt.Errorf("adapters/podman: sweep: remove %s: %w", id, err)
		}
	}
	return nil
}

// verifiedLabels inspects target now and returns its immutable ID and its
// faro.run label, valid only when that inspection, not any earlier listing,
// shows both a well-formed faro.run and a well-formed faro.instance label.
func (r *Runtime) verifiedLabels(ctx context.Context, target string) (id, run string, valid bool, err error) {
	out, err := r.podman(ctx, "inspect", "--format", "json", target)
	if err != nil {
		return "", "", false, fmt.Errorf("%w", err)
	}
	var inspected []struct {
		ID     string `json:"Id"`
		Config struct {
			Labels map[string]string
		}
	}
	if err := json.Unmarshal(out, &inspected); err != nil {
		return "", "", false, fmt.Errorf("%w", err)
	}
	if len(inspected) != 1 {
		return "", "", false, fmt.Errorf("expected one container, got %d", len(inspected))
	}
	labels := inspected[0].Config.Labels
	run, instance := labels["faro.run"], labels["faro.instance"]
	valid = run != "" && isUUID(run) && instance != "" && isUUID(instance)
	return inspected[0].ID, run, valid, nil
}

// isUUID checks the canonical lowercase 8-4-4-4-12 UUID format without regex
// (INV-2): a label is data faro itself wrote, so its shape, not its version,
// is what a forged or truncated one would get wrong.
func isUUID(s string) bool {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	for i := range len(s) {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
