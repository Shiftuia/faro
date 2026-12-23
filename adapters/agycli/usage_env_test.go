package agycli

import (
	"context"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// What a turn's CLI takes from the host the usage probe takes too, and nothing else.
func TestUsageProbeRunsInATurnsRuntimeEnvironment(t *testing.T) {
	t.Setenv("USER", "owner")
	t.Setenv("HOME", "/home/owner")
	t.Setenv("FARO_AGY_CANARY", "not-for-the-cli")
	var env []string
	p := &UsageProbe{run: func(_ context.Context, got []string) ([]byte, error) {
		env = got
		return []byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"buckets":[` +
			`{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.5}]}]}}}`), nil
	}}
	if _, err := p.Usage(t.Context(), contract.Account{CLI: contract.CLIAgy, TokenFile: "/home/account"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "USER=owner") || !slices.Contains(env, "HOME=/home/account") ||
		slices.Contains(env, "HOME=/home/owner") || slices.Contains(env, "FARO_AGY_CANARY=not-for-the-cli") {
		t.Errorf("probe env = %q", env)
	}
}
