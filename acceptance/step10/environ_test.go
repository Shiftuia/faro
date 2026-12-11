package step10_test

import (
	"os"
	"slices"
	"testing"
)

// fixtureToken is the account token preparedRun writes to the job's token file.
const fixtureToken = "CLAUDE_CODE_OAUTH_TOKEN=step10-fixture-token"

// Every podman call runs with podman.Settings.Environ, the daemon's own environment when it is nil, and a turn's
// exec has each secret's validated value in place of an ambient one of its name (ADR 0029). Tests hand their host
// variables to the adapter there, so the canaries of the environment tests reach Podman without touching the
// process environment parallel tests share.
func TestPodmanRunsWithTheConfiguredEnvironment(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		t.Run("configured", func(t *testing.T) {
			t.Parallel()
			const canary = "FARO_STEP10_ENVIRON_CANARY=configured"
			const poisoned = "CLAUDE_CODE_OAUTH_TOKEN=poisoned-ambient-value"
			f := preparedRun(t)
			f.settings.environ = append(environWith(map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "poisoned-ambient-value"}), canary)
			if got := runContainerTurn(t, f, invocationFor(f.job)); got.Result == nil {
				t.Fatalf("fixture turn did not produce a result: %+v", got.Failure)
			}
			var execs int
			for _, call := range podmanEnvirons(t, f) {
				verb := normalizeArgs(call.Args)[0]
				if !slices.Contains(call.Env, canary) {
					t.Errorf("podman %s ran without the configured environment", verb)
				}
				if verb != "exec" {
					continue
				}
				execs++
				if !slices.Contains(call.Env, fixtureToken) || slices.Contains(call.Env, poisoned) {
					t.Errorf("turn exec ran without the validated token in place of the ambient one")
				}
			}
			if execs != 1 {
				t.Errorf("%d turn execs, want 1", execs)
			}
		})
		t.Run("default", func(t *testing.T) {
			t.Parallel()
			f := preparedRun(t)
			if got := runContainerTurn(t, f, invocationFor(f.job)); got.Result == nil {
				t.Fatalf("fixture turn did not produce a result: %+v", got.Failure)
			}
			// TestMain's PATH is this process's own: a podman call run with another environment lacks it.
			path := "PATH=" + os.Getenv("PATH")
			for _, call := range podmanEnvirons(t, f) {
				verb := normalizeArgs(call.Args)[0]
				if !slices.Contains(call.Env, path) {
					t.Errorf("podman %s ran without the daemon's own environment", verb)
				}
				if verb == "exec" && !slices.Contains(call.Env, fixtureToken) {
					t.Errorf("turn exec ran without the validated token")
				}
			}
		})
	})
}

// podmanEnvirons is every recorded podman call, failing when there is none.
func podmanEnvirons(t *testing.T, f runFixture) []environCall {
	t.Helper()
	calls := f.fake.environs(t)
	if len(calls) == 0 {
		t.Fatal("no podman call recorded")
	}
	return calls
}
