package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// GC takes what to remove from the store alone: the raw logs of the
// invocations it recorded, under roots it reaches without a link. A file name
// that merely looks like a raw log, or a root a link redirects, removes
// nothing.

// TestGCRemovesOnlyTheLogsOfRecordedInvocations: an expired run with two
// recorded invocations, one of whose logs is already gone, loses exactly the
// three recorded logs still there; the owner's inv-01.stdout and the logs of an
// invocation the store never recorded stay as they were. A second GC finds
// nothing left to remove and nothing failed.
func TestGCRemovesOnlyTheLogsOfRecordedInvocations(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000ba1", created: "0193a1b2-0000-7000-8000-000000000ca1",
		attempt: 1, endedDaysAgo: 40, invocations: 2}
	f.seedGCRun(t, db, task, r)
	must(t, os.Remove(filepath.Join(r.runDir, "inv-2.stderr")))
	kept := []string{"inv-01.stdout", "inv-3.stdout", "inv-3.stderr"}
	for _, name := range kept {
		put(t, filepath.Join(r.runDir, name), []byte("the owner's copy\n"))
	}
	kept = append(kept, "manifest.json", "exit.json")
	before := map[string]pathState{}
	for _, name := range kept {
		before[name] = stateOf(t, filepath.Join(r.runDir, name))
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if ok, gc := gcOutcome(t, f); !ok || gc.CLILogsRemoved != 3 || removalsFailed(gc) != 0 {
		t.Errorf("gc ok=%v result %+v, want the 3 recorded logs still there removed and nothing failed", ok, gc)
	}
	for _, name := range []string{"inv-1.stdout", "inv-1.stderr", "inv-2.stdout"} {
		if exists(t, filepath.Join(r.runDir, name)) {
			t.Errorf("gc kept %s, a recorded invocation's raw log", name)
		}
	}
	for name, was := range before {
		path := filepath.Join(r.runDir, name)
		if !exists(t, path) {
			t.Errorf("gc removed %s, which no recorded invocation wrote", path)
		} else if got := stateOf(t, path); got != was {
			t.Errorf("%s changed from %+v to %+v", path, was, got)
		}
	}
	if ok, gc := gcOutcome(t, f); !ok || gc.CLILogsRemoved != 0 || removalsFailed(gc) != 0 {
		t.Errorf("second gc ok=%v result %+v, want nothing removed and nothing failed", ok, gc)
	}
}

// TestGCFollowsNoLinkAtOrAboveARoot: a run root configured below a link (the
// owner moved its directory and left a link to a copy with the same layout)
// and a workspace root that is itself a link leave everything behind both
// links as it was; GC does not pass that off as a clean run: it removes what it
// reaches without a link, fails unavailable counting what it could not reach,
// and its log names both roots.
func TestGCFollowsNoLinkAtOrAboveARoot(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000bb1", created: "0193a1b2-0000-7000-8000-000000000cb1",
		attempt: 1, endedDaysAgo: 40}
	f.seedGCRun(t, db, task, r)

	copied := filepath.Join(f.dir, "copy")
	must(t, os.Mkdir(copied, 0o700))
	must(t, os.Rename(filepath.Join(f.dir, "runs"), filepath.Join(copied, "runs")))
	must(t, os.Symlink(copied, filepath.Join(f.dir, "current")))
	runRoot := filepath.Join(f.dir, "current", "runs")
	workspaceRoot := filepath.Join(f.dir, "workspaces")
	realWorkspaces := filepath.Join(f.dir, "real-workspaces")
	must(t, os.Rename(workspaceRoot, realWorkspaces))
	must(t, os.Symlink(realWorkspaces, workspaceRoot))
	f.cfg["server"].(document)["run_root"] = runRoot
	f.writeConfig(t)

	behind := []string{
		filepath.Join(copied, "runs", "runs", filepath.Base(r.runDir), "inv-1.stdout"),
		filepath.Join(copied, "runs", "runs", filepath.Base(r.runDir), "inv-1.stderr"),
		filepath.Join(realWorkspaces, filepath.Base(r.workspace), ".faro-owner"),
		filepath.Join(realWorkspaces, filepath.Base(r.workspace), "checkout", "README.md"),
	}
	before := map[string]pathState{}
	for _, path := range behind {
		before[path] = stateOf(t, path)
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	if ok || removalsFailed(gc) < 2 || gc.CLILogsRemoved != 0 || gc.WorkspacesRemoved != 0 || gc.TempDirsRemoved != 1 {
		t.Errorf("gc ok=%v result %+v (removals_failed %d), want the temp dir removed and the run's logs and workspace counted as failed removals",
			ok, gc, removalsFailed(gc))
	}
	for path, was := range before {
		if !exists(t, path) {
			t.Errorf("%s, behind a link, is gone after gc", path)
		} else if got := stateOf(t, path); got != was {
			t.Errorf("%s, behind a link, changed from %+v to %+v", path, was, got)
		}
	}
	p.terminate(t)
	for _, root := range []string{runRoot, workspaceRoot} {
		if !strings.Contains(p.output.String(), root) {
			t.Errorf("the daemon log does not name %s:\n%s", root, redact(p.output.String()))
		}
	}
}
