package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// GC decides what to remove from its own records, never from what it finds
// inside an agent-writable tree: a link at a run dir, a workspace's ancestor or
// a marker is never followed, a directory merely named .faro-owner is just a
// directory, each raw log it cannot remove is counted on its own, and a
// directory it keeps only ever gains its owner's write bit.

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
// keeps the four raw logs of its two recorded invocations and its mode; GC
// counts each log as one failed removal, names each in the daemon log, and
// still removes another expired run's logs and both runs' dirs.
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
	stuckLogs := []string{"inv-1.stdout", "inv-1.stderr", "inv-2.stdout", "inv-2.stderr"}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	if ok || removalsFailed(gc) != len(stuckLogs) || gc.CLILogsRemoved != 2 || gc.WorkspacesRemoved != 2 || gc.TempDirsRemoved != 2 {
		t.Errorf("gc ok=%v result %+v (removals_failed %d), want 4 failed removals and 2 logs, 2 workspaces and 2 temp dirs removed",
			ok, gc, removalsFailed(gc))
	}
	for _, name := range stuckLogs {
		if !exists(t, filepath.Join(stuck.runDir, name)) {
			t.Errorf("%s left its read-only run dir", name)
		}
	}
	for _, name := range []string{"inv-1.stdout", "inv-1.stderr"} {
		if exists(t, filepath.Join(fine.runDir, name)) {
			t.Errorf("the writable run dir kept %s", name)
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

// TestGCFollowsNoLinkToARunDirOrWorkspace: an expired run whose run dir was
// replaced by a link to its relocated directory, and one whose recorded
// workspace lies under a link inside the workspace root, leave every link and
// everything behind them as it was.
func TestGCFollowsNoLinkToARunDirOrWorkspace(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	linkedRun := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b51", created: "0193a1b2-0000-7000-8000-000000000c51",
		attempt: 1, endedDaysAgo: 40}
	linkedWorkspace := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b52", created: "0193a1b2-0000-7000-8000-000000000c52",
		attempt: 2, endedDaysAgo: 10}
	for _, r := range []*gcRun{linkedRun, linkedWorkspace} {
		f.seedGCRun(t, db, task, r)
	}
	relocatedRun := filepath.Join(f.dir, "relocated", filepath.Base(linkedRun.runDir))
	must(t, os.MkdirAll(filepath.Dir(relocatedRun), 0o700))
	must(t, os.Rename(linkedRun.runDir, relocatedRun))
	must(t, os.Symlink(relocatedRun, linkedRun.runDir))

	elsewhere := filepath.Join(f.dir, "elsewhere")
	must(t, os.Mkdir(elsewhere, 0o700))
	relocatedWorkspace := filepath.Join(elsewhere, filepath.Base(linkedWorkspace.workspace))
	must(t, os.Rename(linkedWorkspace.workspace, relocatedWorkspace))
	via := filepath.Join(f.dir, "workspaces", "via")
	must(t, os.Symlink(elsewhere, via))
	execSQL(t, db, "UPDATE stage_runs SET workspace_path = ? WHERE id = ?",
		filepath.Join(via, filepath.Base(relocatedWorkspace)), linkedWorkspace.id)

	targets := []string{
		filepath.Join(relocatedRun, "inv-1.stdout"), filepath.Join(relocatedRun, "inv-1.stderr"),
		filepath.Join(relocatedRun, "manifest.json"), relocatedWorkspace,
		filepath.Join(relocatedWorkspace, ".faro-owner"), filepath.Join(relocatedWorkspace, "checkout", "README.md"),
	}
	before := map[string]pathState{}
	for _, p := range append(targets, linkedRun.runDir, via) {
		before[p] = stateOf(t, p)
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	gcOutcome(t, f)
	for path, was := range before {
		if !exists(t, path) {
			t.Errorf("%s is gone after gc", path)
		} else if got := stateOf(t, path); got != was {
			t.Errorf("%s changed from %+v to %+v", path, was, got)
		}
	}
	for _, gone := range []string{linkedRun.workspace, linkedRun.tempD, linkedWorkspace.tempD} {
		if exists(t, gone) {
			t.Errorf("%s, expired and reached without a link, survived gc", gone)
		}
	}
}

// TestGCReadsNoMarkerThroughALink: an expired workspace whose .faro-owner is a
// link to a named pipe outside every root does not stall GC, which finishes
// and leaves the pipe where it was.
func TestGCReadsNoMarkerThroughALink(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b61", created: "0193a1b2-0000-7000-8000-000000000c61",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, task, r)
	pipe := filepath.Join(f.dir, "outside", "owner.fifo")
	must(t, os.MkdirAll(filepath.Dir(pipe), 0o700))
	must(t, syscall.Mkfifo(pipe, 0o600))
	marker := filepath.Join(r.workspace, ".faro-owner")
	must(t, os.Remove(marker))
	must(t, os.Symlink(pipe, marker))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	// Half the CLI's own deadline, so a stalled GC shows as an open command.
	waitS := max(1, int(exitDeadline/time.Second)/2)
	gcOutcome(t, f, "--wait-s", strconv.Itoa(waitS))
	if info, err := os.Lstat(pipe); err != nil || info.Mode().Type() != os.ModeNamedPipe {
		t.Errorf("the pipe behind the marker link: %v, %v; want it kept", info, err)
	}
}

// TestGCRetriesAWorkspaceItCouldNotUnlink: an expired workspace under a 0555
// parent fails the first GC with its .faro-owner still naming the run; once
// the owner makes the parent writable again, the next GC removes it.
func TestGCRetriesAWorkspaceItCouldNotUnlink(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b71", created: "0193a1b2-0000-7000-8000-000000000c71",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, task, r)
	locked := filepath.Join(f.dir, "workspaces", "locked")
	must(t, os.Mkdir(locked, 0o700))
	moved := filepath.Join(locked, filepath.Base(r.workspace))
	must(t, os.Rename(r.workspace, moved))
	execSQL(t, db, "UPDATE stage_runs SET workspace_path = ? WHERE id = ?", moved, r.id)
	must(t, os.Chmod(locked, 0o555))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if ok, gc := gcOutcome(t, f); ok || removalsFailed(gc) != 1 || gc.WorkspacesRemoved != 0 {
		t.Errorf("first gc ok=%v result %+v, want the workspace counted as one failed removal", ok, gc)
	}
	if owner, err := os.ReadFile(filepath.Join(moved, ".faro-owner")); err != nil || string(owner) != r.id {
		t.Errorf(".faro-owner after the failed removal: %q, %v; want it kept naming %s", owner, err, r.id)
	}
	must(t, os.Chmod(locked, 0o755))
	if ok, gc := gcOutcome(t, f); !ok || gc.WorkspacesRemoved != 1 || removalsFailed(gc) != 0 {
		t.Errorf("second gc ok=%v result %+v, want the workspace removed", ok, gc)
	}
	if exists(t, moved) {
		t.Errorf("%s survived the second gc", moved)
	}
}

// TestGCTreatsANestedOwnerNameAsADirectory: an expired checkout holding a
// directory named .faro-owner, and deeper a file of that name naming another
// run, goes whole like any other tree.
func TestGCTreatsANestedOwnerNameAsADirectory(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b81", created: "0193a1b2-0000-7000-8000-000000000c81",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, task, r)
	checkout := filepath.Join(r.workspace, "checkout")
	for _, dir := range []string{".faro-owner", "vendor"} {
		must(t, os.Mkdir(filepath.Join(checkout, dir), 0o700))
	}
	put(t, filepath.Join(checkout, ".faro-owner", "notes.txt"), []byte("a directory, not a marker\n"))
	put(t, filepath.Join(checkout, "vendor", ".faro-owner"), []byte("0193a1b2-0000-7000-8000-0000000000ff"))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	for i := range 2 {
		if ok, gc := gcOutcome(t, f); !ok || removalsFailed(gc) != 0 || gc.WorkspacesRemoved != 1-i {
			t.Errorf("gc %d ok=%v result %+v, want the workspace removed by the first", i+1, ok, gc)
		}
	}
	if exists(t, r.workspace) {
		t.Errorf("%s survived gc", r.workspace)
	}
}

// TestGCOnlyAddsOwnerWriteToDirsItKeeps: an expired workspace (0550) whose
// checkout (0555) holds a directory its owner cannot open either goes whole,
// or the directories GC keeps differ from before only by the owner's write
// bit.
func TestGCOnlyAddsOwnerWriteToDirsItKeeps(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b91", created: "0193a1b2-0000-7000-8000-000000000c91",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, task, r)
	checkout := filepath.Join(r.workspace, "checkout")
	sealed := filepath.Join(checkout, "sealed")
	must(t, os.MkdirAll(filepath.Join(sealed, "inner"), 0o700))
	put(t, filepath.Join(sealed, "inner", "x.txt"), []byte("x\n"))
	put(t, filepath.Join(checkout, "other.txt"), []byte("x\n"))
	must(t, os.Chmod(sealed, 0))
	must(t, os.Chmod(checkout, 0o555))
	must(t, os.Chmod(r.workspace, 0o550))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	if !exists(t, sealed) {
		if !ok || gc.WorkspacesRemoved != 1 || exists(t, r.workspace) {
			t.Fatalf("gc ok=%v result %+v removed the sealed directory but not its whole workspace", ok, gc)
		}
		return
	}
	for dir, want := range map[string]os.FileMode{r.workspace: 0o750, checkout: 0o755} {
		if got := stateOf(t, dir).mode.Perm(); got != want {
			t.Errorf("%s kept by gc has mode %v, want %v (its own plus the owner's write bit)", dir, got, want)
		}
	}
}
