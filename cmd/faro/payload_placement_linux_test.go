//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// The payload runs an agent turn only from the cgroup its grant placed it in:
// its own unit directly under the lease.json slice, whatever the environment
// claims, and a container whose PID sits there too. Anything else is refused
// before Podman runs, or before the turn for a container PID outside (INV-3).
func TestPayloadRefusesAPlacementItWasNotGranted(t *testing.T) {
	dir := shortTempDir(t)
	bin := faroExecutable(t, dir)
	fakePodmanRuntime(t, dir)
	job := agentJobFixture(t, dir)
	job.Spec.Agent.Permissions = []contract.Permission{}
	runDir := string(job.Paths.RunDir)
	writeFixtureFile(t, filepath.Join(runDir, "job.json"), fixtureJSON(t, job))
	writeFixtureFile(t, filepath.Join(runDir, "prompt.md"), []byte("Synthetic prompt.\n"))
	writeFixtureFile(t, filepath.Join(runDir, "lease.json"), fixtureJSON(t, map[string]any{
		"session_id": testHostresSession, "request_id": testDeployment, "lease_id": testHostresLease,
		"seq": 1, "slice": testSlice,
	}))
	unit := "faro-R" + strings.ReplaceAll(string(job.StageRunID), "-", "") + ".service"
	for _, tc := range []struct {
		name, cgroup, envSlice string
		escapedPID             bool
	}{
		{"other-unit", "/user.slice/" + testSlice + "/faro-R0193a5d000017000800000000000fa23.service", testSlice, false},
		{"other-slice", "/user.slice/foreign.slice/" + unit, testSlice, false},
		{"environment-claims-other-slice", "/user.slice/foreign.slice/" + unit, "foreign.slice", false},
		{"nested-in-other-slice", "/user.slice/" + testSlice + "/foreign.slice/" + unit, testSlice, false},
		{"container-pid-outside", "/user.slice/" + testSlice + "/" + unit, testSlice, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, file := range []string{"podman-calls", "exec.json", "exit.json", "result.json", "inv-1.stdout", "inv-1.stderr"} {
				path := filepath.Join(runDir, file)
				if file == "podman-calls" {
					path = filepath.Join(dir, file)
				}
				fixtureMust(t, os.RemoveAll(path))
			}
			fixtureMust(t, fixtureCgroup(dir, tc.cgroup))
			if tc.escapedPID {
				writeFixtureFile(t, filepath.Join(dir, "proc", "4242", "cgroup"), []byte("0::/user.slice/foreign.slice/"+unit+"\n"))
			}
			cmd := exec.CommandContext(t.Context(), bin, "worker", "exec", runDir)
			cmd.Env = []string{"PATH=" + filepath.Join(dir, "bin"),
				"HOSTRES_LEASE=" + testHostresLease, "HOSTRES_SLICE=" + tc.envSlice,
			}
			raw, err := cmd.CombinedOutput()
			calls := strings.Fields(readOptional(filepath.Join(dir, "podman-calls")))
			if tc.escapedPID {
				if err == nil || !strings.Contains(string(raw), "placement") || !slices.Contains(calls, "inspect") || slices.Contains(calls, "exec") {
					t.Errorf("payload must verify the container PID before the turn: error=%v output=%s calls=%v", err, raw, calls)
				}
			} else if err == nil || !strings.Contains(string(raw), "placement") || len(calls) != 0 {
				t.Errorf("payload must refuse %s before invoking Podman: error=%v output=%s calls=%v", tc.cgroup, err, raw, calls)
			}
		})
	}
}
