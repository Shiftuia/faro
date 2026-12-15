package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// GC counts each path it cannot remove and goes on with the rest.

// gcOutcome runs `faro maintenance gc` (with any extra flags) and returns
// whether its command finished ok and its gc result; a failed one must have
// failed unavailable.
func gcOutcome(t *testing.T, f *fixture, flags ...string) (bool, contract.MaintenanceResultGC) {
	t.Helper()
	out, stderr, err := f.cli(t, nil, nil, append([]string{"maintenance", "gc"}, flags...)...)
	if len(out) == 0 {
		t.Fatalf("faro maintenance gc printed no finished command (%v):\n%s", err, stderr)
	}
	doc := decodeAs[*contract.MaintenanceCommand](t, schemaMaintenance, out)
	if doc.Finished == nil {
		t.Fatalf("faro maintenance gc printed an open command:\n%s", out)
	}
	if doc.Finished.Ok {
		must(t, err)
	} else {
		requireCLIFailure(t, err, stderr, "unavailable")
	}
	var result contract.MaintenanceResult
	must(t, json.Unmarshal(jsonBytes(t, doc.Finished.Result), &result))
	if result.GC == nil {
		t.Fatalf("gc finished without a gc result:\n%s", out)
	}
	return doc.Finished.Ok, *result.GC
}

func removalsFailed(gc contract.MaintenanceResultGC) int {
	if gc.RemovalsFailed == nil {
		return 0
	}
	return *gc.RemovalsFailed
}

// TestGCCountsEachRawLogItCannotRemove: an expired run dir made read-only
// keeps the raw stderr of its two recorded invocations and its mode; GC
// counts each as one failed removal, names each in the daemon log, and
// still removes another expired run's stderr and both runs' dirs. No stdout,
// an agent's transcript, is ever tried.
func TestGCCountsEachRawLogItCannotRemove(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	stuck := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b41", created: "0193a1b2-0000-7000-8000-000000000c41",
		attempt: 1, endedDaysAgo: 40, invocations: 2}
	fine := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b42", created: "0193a1b2-0000-7000-8000-000000000c42",
		attempt: 2, endedDaysAgo: 40}
	for _, r := range []*gcRun{stuck, fine} {
		f.seedGCRun(t, db, task, r)
	}
	must(t, os.Chmod(stuck.runDir, 0o555))
	stuckLogs := []string{"inv-1.stderr", "inv-2.stderr"}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	if ok || removalsFailed(gc) != len(stuckLogs) || gc.CLILogsRemoved != 1 || gc.WorkspacesRemoved != 2 || gc.TempDirsRemoved != 2 {
		t.Errorf("gc ok=%v result %+v (removals_failed %d), want 2 failed removals and 1 log, 2 workspaces and 2 temp dirs removed",
			ok, gc, removalsFailed(gc))
	}
	for _, name := range stuckLogs {
		if !exists(t, filepath.Join(stuck.runDir, name)) {
			t.Errorf("%s left its read-only run dir", name)
		}
	}
	if exists(t, filepath.Join(fine.runDir, "inv-1.stderr")) {
		t.Error("the writable run dir kept inv-1.stderr")
	}
	for _, path := range []string{filepath.Join(fine.runDir, "inv-1.stdout"), filepath.Join(stuck.runDir, "inv-2.stdout")} {
		if !exists(t, path) {
			t.Errorf("gc removed %s, an agent's transcript", path)
		}
	}
	if mode := stateOf(t, stuck.runDir).mode; mode.Perm() != 0o555 {
		t.Errorf("gc changed the mode of the run dir it keeps to %v", mode)
	}
	p.terminate(t)
	for _, name := range stuckLogs {
		if path := filepath.Join(stuck.runDir, name); !strings.Contains(p.output.String(), path) {
			t.Errorf("the daemon log does not name %s:\n%s", path, redact(p.output.String()))
		}
	}
}
