package step10_test

// `simplify-containers`: every container gets Podman's default network, with no model proxy, socket, `--network`,
// label or `HTTPS_PROXY`; `podman.Settings` keeps `Executable` and `VerifyPlacement`. `close_test.go` closes an absent
// and a present container and three faults of the fake: `refuse-rm`, `rm-noop` (rm answers success and removes
// nothing) and `exists-fails` (`container exists` exits 125). The check flow finds a run's container by its `--name`.

import (
	"os"
	"path/filepath"
	"testing"
)

// Close is what lets the harvest read the checkout: it removes the run's container by its name, absent or not, and
// succeeds only once Podman's own "container exists" answers absent (exit 1). It inspects nothing. A removal that
// fails, a container still present after it, or an answer that is neither present nor absent fails the close.
func TestCloseRemovesTheContainerByNameAndConfirmsItGone(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			present bool
			// fault is the fake Podman's switch: refuse-rm fails the removal, rm-noop answers it without removing
			// anything, exists-fails makes "container exists" exit 125.
			fault string
			// closed is true when Close must succeed.
			closed bool
		}{
			{"absent", false, "", true},
			{"present", true, "", true},
			{"whose removal fails", true, "refuse-rm", false},
			{"still present after its removal", true, "rm-noop", false},
			{"whose existence Podman cannot answer", false, "exists-fails", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := preparedRun(t)
				name := runName(f.job.StageRunID)
				if tc.present {
					f.fake.put(t, "running", name)
				}
				if tc.fault != "" {
					f.fake.put(t, tc.fault, "")
				}
				err := containerRuntime(f).Close(withTimeout(t), f.job)
				if tc.closed != (err == nil) {
					t.Fatalf("close of a container %s = %v, want success %t", tc.name, err, tc.closed)
				}
				calls := f.fake.calls(t)
				removedByName := false
				for _, call := range calls {
					if args := normalizeArgs(call); args[0] == "rm" {
						removedByName = removedByName || forcedRemove(args, name)
					}
				}
				if !removedByName {
					t.Errorf("close of a container %s never removed %s by name: %q", tc.name, name, calls)
				}
				if sawPodmanVerb(calls, "inspect") {
					t.Errorf("close of a container %s inspected it: %q", tc.name, calls)
				}
				if _, statErr := os.Stat(filepath.Join(f.fake.root, "running")); tc.closed && !os.IsNotExist(statErr) {
					t.Errorf("close of a container %s succeeded with the container still there: %v", tc.name, statErr)
				}
			})
		}
	})
}
