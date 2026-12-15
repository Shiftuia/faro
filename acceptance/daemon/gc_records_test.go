package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
)

// GC takes what to remove from the store alone: the raw stderr of the
// invocations it recorded, and recorded dirs that lie under their root as
// resolved at load. A file name that merely looks like a raw log, or a
// recorded path outside its root, removes nothing; an agent's stdout is its
// transcript, never removed (task 60599).

// TestGCRemovesOnlyTheLogsOfRecordedInvocations: an expired run with two
// recorded invocations, one of whose stderr is already gone, loses exactly the
// one recorded stderr still there; both recorded stdouts, the owner's
// inv-01.stdout and the logs of an invocation the store never recorded stay as
// they were. A second GC finds nothing left to remove and nothing failed.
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
	kept = append(kept, "manifest.json", "exit.json", "inv-1.stdout", "inv-2.stdout")
	before := map[string]pathState{}
	for _, name := range kept {
		before[name] = stateOf(t, filepath.Join(r.runDir, name))
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if ok, gc := gcOutcome(t, f); !ok || gc.CLILogsRemoved != 1 || removalsFailed(gc) != 0 {
		t.Errorf("gc ok=%v result %+v, want the 1 recorded stderr still there removed and nothing failed", ok, gc)
	}
	if exists(t, filepath.Join(r.runDir, "inv-1.stderr")) {
		t.Error("gc kept inv-1.stderr, a recorded invocation's raw stderr")
	}
	for name, was := range before {
		path := filepath.Join(r.runDir, name)
		if !exists(t, path) {
			t.Errorf("gc removed %s, a transcript or a file no recorded invocation wrote", path)
		} else if got := stateOf(t, path); got != was {
			t.Errorf("%s changed from %+v to %+v", path, was, got)
		}
	}
	if ok, gc := gcOutcome(t, f); !ok || gc.CLILogsRemoved != 0 || removalsFailed(gc) != 0 {
		t.Errorf("second gc ok=%v result %+v, want nothing removed and nothing failed", ok, gc)
	}
}

// TestGCRemovesThroughSymlinkedRoots: run_root, workspace_root and temp_root
// configured as links, resolved once at load so a run records paths under
// their targets, lose an expired run's logs, workspace and temp dir; GC
// finishes ok and every link stays.
func TestGCRemovesThroughSymlinkedRoots(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000bb1", created: "0193a1b2-0000-7000-8000-000000000cb1",
		attempt: 1, endedDaysAgo: 40}
	f.seedGCRun(t, db, task, r)
	targets := filepath.Join(f.dir, "targets")
	must(t, os.Mkdir(targets, 0o700))
	server := f.cfg["server"].(document)
	var links []string
	for _, key := range []string{"run_root", "workspace_root", "temp_root"} {
		root := server[key].(string)
		target := filepath.Join(targets, filepath.Base(root))
		must(t, os.Rename(root, target))
		link := filepath.Join(f.dir, "linked-"+filepath.Base(root))
		must(t, os.Symlink(target, link))
		server[key] = link
		links = append(links, link)
	}
	f.writeConfig(t)
	workspace := filepath.Join(targets, "workspaces", filepath.Base(r.workspace))
	tempD := filepath.Join(targets, "tmp", filepath.Base(r.tempD))
	execSQL(t, db, "UPDATE stage_runs SET workspace_path = ?, temp_dir = ? WHERE id = ?", workspace, tempD, r.id)
	runDir := filepath.Join(targets, "runs", "runs", filepath.Base(r.runDir))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if ok, gc := gcOutcome(t, f); !ok || gc.CLILogsRemoved != 1 || gc.WorkspacesRemoved != 1 || gc.TempDirsRemoved != 1 ||
		removalsFailed(gc) != 0 {
		t.Errorf("gc ok=%v result %+v, want 1 log, the workspace and the temp dir removed and nothing failed", ok, gc)
	}
	for path, kept := range map[string]bool{
		filepath.Join(runDir, "inv-1.stdout"): true, filepath.Join(runDir, "inv-1.stderr"): false,
		filepath.Join(runDir, "manifest.json"): true, workspace: false, tempD: false,
	} {
		if got := exists(t, path); got != kept {
			t.Errorf("%s exists=%v after gc, want %v", path, got, kept)
		}
	}
	for _, link := range links {
		if info, err := os.Lstat(link); err != nil || info.Mode().Type() != os.ModeSymlink {
			t.Errorf("configured root %s after gc: %v, %v; want the link kept", link, info, err)
		}
	}
}

// TestGCLeavesAPathOutsideItsRoot: an expired run whose recorded workspace
// leaves the workspace root through "..", its .faro-owner naming the run, keeps
// that directory as it was; GC still removes the run's logs and temp dir and
// finishes ok, counting the workspace neither removed nor failed.
func TestGCLeavesAPathOutsideItsRoot(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000bc1", created: "0193a1b2-0000-7000-8000-000000000cc1",
		attempt: 1, endedDaysAgo: 40}
	f.seedGCRun(t, db, task, r)
	outside := filepath.Join(f.dir, "elsewhere", filepath.Base(r.workspace))
	must(t, os.Mkdir(filepath.Dir(outside), 0o700))
	must(t, os.Rename(r.workspace, outside))
	recorded := filepath.Join(f.dir, "workspaces") + "/../elsewhere/" + filepath.Base(r.workspace)
	execSQL(t, db, "UPDATE stage_runs SET workspace_path = ? WHERE id = ?", recorded, r.id)
	before := map[string]pathState{}
	for _, path := range []string{outside, filepath.Join(outside, ".faro-owner"), filepath.Join(outside, "checkout", "README.md")} {
		before[path] = stateOf(t, path)
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if ok, gc := gcOutcome(t, f); !ok || gc.CLILogsRemoved != 1 || gc.WorkspacesRemoved != 0 || gc.TempDirsRemoved != 1 ||
		removalsFailed(gc) != 0 {
		t.Errorf("gc ok=%v result %+v, want 1 log and the temp dir removed, the workspace left and nothing failed", ok, gc)
	}
	for path, was := range before {
		if !exists(t, path) {
			t.Errorf("%s, outside the workspace root, is gone after gc", path)
		} else if got := stateOf(t, path); got != was {
			t.Errorf("%s changed from %+v to %+v", path, was, got)
		}
	}
}
