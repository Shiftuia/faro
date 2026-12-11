package step10_test

import "testing"

// Faro never pulls an image: Ansible provides each digest on the host, so every container a run creates passes
// --pull=never and a missing image fails the launch instead of reaching a registry.
func TestContainerNeverPulls(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		_ = f.execute(t)
		created := 0
		for _, call := range f.fake.calls(t) {
			args := normalizeArgs(call)
			if args[0] != "run" && args[0] != "create" {
				continue
			}
			created++
			if !hasOption(args, "--pull", "never") {
				t.Errorf("container command without --pull=never: %q", args)
			}
		}
		if created == 0 {
			t.Fatal("no container was created")
		}
	})
}
