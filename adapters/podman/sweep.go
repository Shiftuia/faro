package podman

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// Sweep lists every container Podman still records, including a stopped one,
// across every daemon generation of this deployment alone. A listing is only
// a candidate: faro.run alone, read from it, decides whether to inspect it at
// all. Candidate's freshly inspected labels, not the listing's, decide
// whether it is ever touched, since a container can change between the two
// (ADR 0026). Only one with a well-formed faro.run and faro.instance, and an
// inspected faro.deployment that matches this runtime's own, is asked about
// through owned, and only its immutable inspected ID, never its name, is
// ever removed: a foreign or unscoped container, from another data directory
// on the same rootless Podman or from before this label existed, is
// preserved untouched (K-89). owned's error, or one inspecting a candidate,
// aborts the sweep at once, before removing a container whose ownership it
// could not verify (INV-3).
func (r *Runtime) Sweep(ctx context.Context, owned func(context.Context, contract.UUID) (bool, error)) error {
	if !isUUID(string(r.settings.DeploymentID)) {
		return errors.New("adapters/podman: sweep: no deployment id configured")
	}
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
		id, verified, deployment, valid, err := r.verifiedLabels(ctx, target)
		if err != nil {
			return fmt.Errorf("adapters/podman: sweep: inspect %s: %w", target, err)
		}
		if !valid || deployment != string(r.settings.DeploymentID) {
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

// verifiedLabels inspects target now and returns its immutable ID, its
// faro.run and its faro.deployment labels, valid only when that inspection,
// not any earlier listing, shows a well-formed faro.run and faro.instance.
// deployment is returned whether or not it is well-formed, or empty when the
// label is absent entirely (a container from before it existed): Sweep alone
// decides what to make of it (K-89); Close, the only other caller, does not.
func (r *Runtime) verifiedLabels(ctx context.Context, target string) (id, run, deployment string, valid bool, err error) {
	out, err := r.podman(ctx, "inspect", "--format", "json", target)
	if err != nil {
		return "", "", "", false, fmt.Errorf("%w", err)
	}
	var inspected []struct {
		ID     string `json:"Id"`
		Config struct {
			Labels map[string]string
		}
	}
	if err := json.Unmarshal(out, &inspected); err != nil {
		return "", "", "", false, fmt.Errorf("%w", err)
	}
	if len(inspected) != 1 {
		return "", "", "", false, fmt.Errorf("expected one container, got %d", len(inspected))
	}
	labels := inspected[0].Config.Labels
	run, instance := labels["faro.run"], labels["faro.instance"]
	valid = run != "" && isUUID(run) && instance != "" && isUUID(instance)
	return inspected[0].ID, run, labels["faro.deployment"], valid, nil
}

// isUUID checks the canonical lowercase UUIDv7 format without regex (INV-2):
// a label is data faro itself wrote, and every id faro generates is a
// UUIDv7 (AGENTS.md "Ids"), so its version and variant nibbles, not only its
// shape, are what a forged or truncated one would get wrong.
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
	return s[14] == '7' && strings.ContainsRune("89ab", rune(s[19]))
}
