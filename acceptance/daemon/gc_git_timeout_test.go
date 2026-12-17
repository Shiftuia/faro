package daemon_test

// A `git` on the daemon's `PATH` whose `gc` sleeps until killed, with `timeouts.git_s` 2 (task 10610): GC finishes ok
// with no failed removal, `gc.repo_gc_timeouts` 1 (`contract.MaintenanceResultGC.RepoGCTimeouts`), the clone named in the log,
// the out ref deleted, and `bytes_freed` exactly the regular files of the logs, workspace and temp dir it removed.

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/internal/fakebin"
)

// hangingGitGC replaces the daemon's git with one that runs every subcommand on the host's git but gc, which waits
// until it is ended: the clone's git gc can only end by timeouts.git_s.
func hangingGitGC(t *testing.T, f *fixture) {
	t.Helper()
	link := filepath.Join(f.dir, "bin", "git")
	real, err := os.Readlink(link)
	must(t, err)
	sleep, err := exec.LookPath("sleep")
	must(t, err)
	sleep, err = filepath.Abs(sleep)
	must(t, err)
	must(t, os.Remove(link))
	script := "#!/bin/sh\nfor arg in \"$@\"; do\n\tif [ \"$arg\" = gc ]; then exec '" + sleep + "' 120; fi\ndone\nexec '" + real + "' \"$@\"\n"
	must(t, fakebin.Write(link, []byte(script), 0o700))
}

// regularBytes is the size of the regular files under each of paths, a file counted as itself.
func regularBytes(t *testing.T, paths ...string) int {
	t.Helper()
	total := 0
	for _, path := range paths {
		must(t, filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err == nil && info.Mode().IsRegular() {
				total += int(info.Size())
			}
			return err
		}))
	}
	return total
}

// TestGCWarnsWhenACloneGitGCTimesOut: the configured clone's git gc never finishes within timeouts.git_s. GC still
// deletes the closed task's out ref and removes the expired run's raw logs, workspace and temp dir; it finishes ok
// with nothing failed, counts the clone in repo_gc_timeouts, names it in the daemon log, and reports in bytes_freed
// exactly the bytes of the regular files it removed.
func TestGCWarnsWhenACloneGitGCTimesOut(t *testing.T) {
	f, db, closed := expiredGCSetup(t)
	f.cfg["timeouts"].(document)["git_s"] = int64(2)
	f.writeConfig(t)
	expired := &gcRun{id: "0193a1b2-0000-7000-8000-000000000f41", created: "0193a1b2-0000-7000-8000-000000000f51",
		attempt: 1, endedDaysAgo: 40}
	f.seedGCRun(t, db, closed, expired)
	put(t, filepath.Join(expired.workspace, "checkout", "build.bin"), []byte(strings.Repeat("b", 1<<20)))
	want := regularBytes(t, expired.workspace, expired.tempD, filepath.Join(expired.runDir, "inv-1.stderr"))

	clone := filepath.Join(f.dir, "inputs")
	runGit(t, clone, "init", "-q", "--object-format=sha1")
	put(t, filepath.Join(clone, "README.md"), []byte("inputs\n"))
	runGit(t, clone, "add", "-A")
	runGit(t, clone, "commit", "-qm", "inputs")
	outRef := "refs/faro/out/" + strings.ReplaceAll(expired.id, "-", "")
	runGit(t, clone, "update-ref", outRef, runGit(t, clone, "rev-parse", "HEAD"))
	hangingGitGC(t, f)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	p.terminate(t)
	timeouts := 0
	if gc.RepoGCTimeouts != nil {
		timeouts = *gc.RepoGCTimeouts
	}
	if !ok || removalsFailed(gc) != 0 || timeouts != 1 {
		t.Errorf("gc ok=%v, removals_failed %d, repo_gc_timeouts %d; want ok, nothing failed and one clone timed out",
			ok, removalsFailed(gc), timeouts)
	}
	if gc.CLILogsRemoved != 1 || gc.WorkspacesRemoved != 1 || gc.TempDirsRemoved != 1 || gc.BytesFreed != want {
		t.Errorf("gc result %+v, want 1 log, 1 workspace, 1 temp dir and bytes_freed %d", gc, want)
	}
	for _, path := range []string{expired.workspace, expired.tempD, filepath.Join(expired.runDir, "inv-1.stderr")} {
		if exists(t, path) {
			t.Errorf("%s is still there after gc", path)
		}
	}
	if refs := runGit(t, clone, "for-each-ref", "--format=%(refname)", "refs/faro/out/"); strings.Contains(refs, outRef) {
		t.Errorf("the closed task's out ref %s survived gc:\n%s", outRef, refs)
	}
	if !strings.Contains(p.output.String(), clone) {
		t.Errorf("the daemon log does not name the clone %s whose git gc timed out:\n%s", clone, redact(p.output.String()))
	}
}
