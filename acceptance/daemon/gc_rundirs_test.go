package daemon_test

import (
	"database/sql"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/maintenance"
	"github.com/Shiftuia/faro/transcripts"
)

// Task 1562 (AC-1): past run_dir_retention_days GC trims an ended run's dir to its files, unless the run's native
// transcript is not in the store (ADR 0035), and a closed task's delivery dir goes at the next GC.

// utcLayout is the canonical timestamp the store keeps.
const utcLayout = "2006-01-02T15:04:05.000000000Z"

// scratchBytes are the bytes of the regular files seedScratch writes.
const scratchBytes = len("package sub\n") + len("{}\n") + len("half a tree\n")

// numberedRun is a run with ids of its own, ended days ago.
func numberedRun(n, days int) *gcRun {
	return &gcRun{id: fmt.Sprintf("0193a1b2-0000-7000-8000-00000015%04x", n), created: fmt.Sprintf("0193a1b2-0000-7000-8000-00000016%04x", n),
		attempt: n, endedDaysAgo: days, transcript: transcriptBody(fmt.Sprintf("session %d", n))}
}

// seedScratch gives r's dir the directories a run leaves in it, a CLI's config dir with a read-only skill and a
// harvest's leftover, and the files the worker writes beside them.
func seedScratch(t *testing.T, r *gcRun) {
	t.Helper()
	readOnlyTree(t, filepath.Join(r.runDir, "cli", "skills", "research"), nil)
	put(t, filepath.Join(r.runDir, "cli", "settings.json"), []byte("{}\n"))
	must(t, os.Mkdir(filepath.Join(r.runDir, "harvest"), 0o700))
	put(t, filepath.Join(r.runDir, "harvest", "index"), []byte("half a tree\n"))
	for _, name := range []string{"job.json", "exec.json", "result.json", "lease.json", "check.log"} {
		put(t, filepath.Join(r.runDir, name), []byte(name+"\n"))
	}
}

// storeTranscript moves r's seeded transcript into the store, as a run's end does.
func (f *fixture) storeTranscript(t *testing.T, db *sql.DB, r *gcRun) {
	t.Helper()
	_, object, err := transcripts.New(f.storeDir()).Put(r.transcript)
	must(t, err)
	must(t, os.Remove(r.transcriptPath))
	execSQL(t, db, "UPDATE stage_runs SET transcript_path=? WHERE id=?", object, r.id)
}

// seedTrimmable seeds r with its scratch and its transcript in the store: past retention, GC trims it.
func (f *fixture) seedTrimmable(t *testing.T, db *sql.DB, task contract.UUID, r *gcRun) {
	t.Helper()
	f.seedGCRun(t, db, task, r)
	seedScratch(t, r)
	f.storeTranscript(t, db, r)
}

// dropCLI makes r the record of a run that launched no agent CLI, such as a check's.
func dropCLI(t *testing.T, db *sql.DB, r *gcRun) {
	t.Helper()
	execSQL(t, db, `UPDATE stage_runs SET resolved_cli=NULL, account_id=NULL, resolved_model=NULL, resolved_effort=NULL,
		route_source=NULL, role=NULL WHERE id=?`, r.id)
}

// runDirRetention sets run_dir_retention_days in the fixture's config.
func (f *fixture) runDirRetention(t *testing.T, days int64) {
	t.Helper()
	f.cfg["maintenance"].(document)["run_dir_retention_days"] = days
	f.writeConfig(t)
}

// gcAt runs one GC over the fixture's database with its clock at now, which must remove all it tries to.
func (f *fixture) gcAt(t *testing.T, db *sql.DB, now time.Time) contract.MaintenanceResultGC {
	t.Helper()
	cfg, err := config.Load(f.configPath)
	must(t, err)
	result, err := maintenance.New(db, cfg, func() time.Time { return now }, nil).Run(t.Context(),
		contract.CommandPayloadRunMaintenance{Kind: contract.MaintenanceKindGC, Trigger: contract.CommandPayloadRunMaintenanceTriggerOperator})
	must(t, err)
	if result.GC == nil {
		t.Fatal("gc returned no gc result")
	}
	if n := removalsFailed(*result.GC); n != 0 {
		t.Errorf("gc counts %d failed removals, want none", n)
	}
	return *result.GC
}

// topLevel is the state of every entry of dir that is no directory.
func topLevel(t *testing.T, dir string) map[string]pathState {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	states := map[string]pathState{}
	for _, e := range entries {
		if !e.IsDir() {
			states[e.Name()] = stateOf(t, filepath.Join(dir, e.Name()))
		}
	}
	return states
}

// requireTrimmed asserts that dir holds exactly the files it held before, and no directory.
func requireTrimmed(t *testing.T, dir string, files map[string]pathState) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("gc kept the directory %s", filepath.Join(dir, e.Name()))
		}
	}
	if got := topLevel(t, dir); !maps.Equal(got, files) {
		t.Errorf("gc changed the files of %s from %v to %v", dir, files, got)
	}
}

// requireUntouched asserts that the tree at root is as it was.
func requireUntouched(t *testing.T, what, root string, was map[string]pathState) {
	t.Helper()
	if !exists(t, root) {
		t.Errorf("%s: gc removed %s", what, root)
	} else if got := treeStates(t, root); !maps.Equal(got, was) {
		t.Errorf("%s: gc changed %s", what, root)
	}
}

// TestGCTrimsExpiredRunDirs: with run_dir_retention_days the shortest retention, a run past it loses every directory
// of its run dir, read-only skills included, and nothing else: each file stays, stderr within its own retention too,
// and so does its workspace. A run inside it keeps all. The counts are the run's and its bytes; a second GC has none.
func TestGCTrimsExpiredRunDirs(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	f.cfg["maintenance"].(document)["workspace_retention_days"] = int64(20)
	f.runDirRetention(t, 5)
	old, recent := numberedRun(1, 10), numberedRun(2, 2)
	f.seedTrimmable(t, db, task, old)
	f.seedTrimmable(t, db, task, recent)
	files, kept := topLevel(t, old.runDir), treeStates(t, recent.runDir)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	if !ok || gc.RunDirsTrimmed != 1 || int(gc.BytesFreed) != scratchBytes || gc.CLILogsRemoved != 0 || gc.WorkspacesRemoved != 0 {
		t.Errorf("gc ok=%v result %+v, want 1 run dir trimmed of %d bytes and nothing else", ok, gc, scratchBytes)
	}
	requireTrimmed(t, old.runDir, files)
	requireUntouched(t, "a run inside its retention", recent.runDir, kept)
	if !exists(t, old.workspace) {
		t.Error("gc removed a workspace inside workspace_retention_days")
	}
	if got := readTranscript(t, f, old.id); got != string(old.transcript) {
		t.Error("the trimmed run's transcript does not read back")
	}
	if ok, gc := gcOutcome(t, f); !ok || gc.RunDirsTrimmed != 0 || gc.BytesFreed != 0 {
		t.Errorf("second gc ok=%v result %+v, want nothing left to trim", ok, gc)
	}
}

// TestGCTrimsARunDirOnlyPastItsOwnRetention: a run that ended exactly run_dir_retention_days ago keeps its run dir,
// though its workspace, whose retention is shorter, goes; one that ended a nanosecond earlier is trimmed.
func TestGCTrimsARunDirOnlyPastItsOwnRetention(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	f.runDirRetention(t, 20)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cutoff := now.AddDate(0, 0, -20)
	at, past := numberedRun(1, 0), numberedRun(2, 0)
	for r, ended := range map[*gcRun]time.Time{at: cutoff, past: cutoff.Add(-time.Nanosecond)} {
		f.seedTrimmable(t, db, task, r)
		execSQL(t, db, "UPDATE stage_runs SET ended_at=? WHERE id=?", ended.Format(utcLayout), r.id)
	}
	kept, files := treeStates(t, at.runDir), topLevel(t, past.runDir)

	if gc := f.gcAt(t, db, now); gc.RunDirsTrimmed != 1 || gc.WorkspacesRemoved != 2 {
		t.Errorf("gc result %+v, want 1 run dir trimmed and both workspaces removed", gc)
	}
	requireUntouched(t, "a run at its retention", at.runDir, kept)
	requireTrimmed(t, past.runDir, files)
}

// TestGCKeepsTheRunDirOfAnUnstoredTranscript: an expired agent run is trimmed only when its record names an object
// that is in the store. Without that evidence the whole run dir stays, counted neither trimmed nor failed. A run that
// used no CLI has no transcript to lose and is trimmed.
func TestGCKeepsTheRunDirOfAnUnstoredTranscript(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	f.runDirRetention(t, 5)
	setPath := func(r *gcRun, path string) {
		execSQL(t, db, "UPDATE stage_runs SET transcript_path=? WHERE id=?", path, r.id)
	}
	kept := map[*gcRun]string{}
	for i, c := range []struct {
		what    string
		arrange func(r *gcRun)
	}{
		{"a transcript still in the run dir", func(*gcRun) {}},
		{"no transcript recorded", func(r *gcRun) {
			execSQL(t, db, `UPDATE stage_runs SET transcript_path=NULL, transcript_sha256=NULL, transcript_bytes=NULL,
				transcript_offset_start=NULL, transcript_offset_end=NULL WHERE id=?`, r.id)
		}},
		{"a record naming an object that is not there", func(r *gcRun) { setPath(r, f.object(digest(r.transcript))) }},
		{"an object the record does not name yet", func(r *gcRun) {
			_, _, err := transcripts.New(f.storeDir()).Put(r.transcript)
			must(t, err)
		}},
		{"a record naming another run's object", func(r *gcRun) {
			_, other, err := transcripts.New(f.storeDir()).Put(transcriptBody("another session"))
			must(t, err)
			setPath(r, string(other))
		}},
	} {
		r := numberedRun(i+1, 10)
		f.seedGCRun(t, db, task, r)
		seedScratch(t, r)
		c.arrange(r)
		kept[r] = c.what
	}
	before := map[*gcRun]map[string]pathState{}
	for r := range kept {
		before[r] = treeStates(t, r.runDir)
	}
	check := numberedRun(20, 10)
	check.transcript = nil
	f.seedGCRun(t, db, task, check)
	seedScratch(t, check)
	dropCLI(t, db, check)
	files := topLevel(t, check.runDir)

	if gc := f.gcAt(t, db, time.Now()); gc.RunDirsTrimmed != 1 {
		t.Errorf("gc result %+v, want only the run without a CLI trimmed", gc)
	}
	for r, what := range kept {
		requireUntouched(t, what, r.runDir, before[r])
	}
	requireTrimmed(t, check.runDir, files)
}

// TestMigratedTranscriptReleasesItsRunDir: GC leaves the run dir that holds the only copy of a transcript until
// `faro maintenance migrate-transcripts` has stored it; the next GC trims it, and the transcript reads the same.
func TestMigratedTranscriptReleasesItsRunDir(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	f.runDirRetention(t, 5)
	r := numberedRun(1, 10)
	f.seedGCRun(t, db, task, r)
	seedScratch(t, r)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	if ok, gc := gcOutcome(t, f); !ok || gc.RunDirsTrimmed != 0 {
		t.Errorf("gc before the migration ok=%v result %+v, want no run dir trimmed", ok, gc)
	}
	if got := readTranscript(t, f, r.id); got != string(r.transcript) {
		t.Fatal("gc lost an unmigrated transcript")
	}
	if ok, got := migrateOutcome(t, f); !ok {
		t.Fatalf("migrate-transcripts failed: %+v", got)
	}
	files := topLevel(t, r.runDir)
	if ok, gc := gcOutcome(t, f); !ok || gc.RunDirsTrimmed != 1 {
		t.Errorf("gc after the migration ok=%v result %+v, want the run dir trimmed", ok, gc)
	}
	requireTrimmed(t, r.runDir, files)
	if got := readTranscript(t, f, r.id); got != string(r.transcript) {
		t.Error("the migrated transcript changed with the trim")
	}
}

// TestGCTrimFollowsNoLink: a link in a run dir stays and one inside a directory that goes is only unlinked; what
// either points at keeps its content and mode.
func TestGCTrimFollowsNoLink(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	f.runDirRetention(t, 5)
	outside := filepath.Join(f.dir, "outside")
	for _, name := range []string{"top", "nested"} {
		readOnlyTree(t, filepath.Join(outside, name), nil)
	}
	before := treeStates(t, outside)
	r := numberedRun(1, 10)
	f.seedTrimmable(t, db, task, r)
	link := filepath.Join(r.runDir, "linked")
	must(t, os.Symlink(filepath.Join(outside, "top"), link))
	must(t, os.Symlink(filepath.Join(outside, "nested"), filepath.Join(r.runDir, "cli", "linked")))
	files := topLevel(t, r.runDir)

	if gc := f.gcAt(t, db, time.Now()); gc.RunDirsTrimmed != 1 {
		t.Errorf("gc result %+v, want the run dir trimmed", gc)
	}
	requireTrimmed(t, r.runDir, files)
	if target, err := os.Readlink(link); err != nil || target != filepath.Join(outside, "top") {
		t.Errorf("the run dir's own link reads %q, %v after gc", target, err)
	}
	requireUntouched(t, "a link's target", outside, before)
}

// TestGCTrimsOnlyADirUnderTheRunDirs: a record whose run_dir is not a real directory below <run_root>/runs names
// nothing GC may trim: it is left as it is, counted neither trimmed nor failed, as is one whose dir is gone.
func TestGCTrimsOnlyADirUnderTheRunDirs(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	f.runDirRetention(t, 5)
	runRoot := filepath.Join(f.dir, "runs")
	linked := filepath.Join(f.dir, "elsewhere", "linked")
	before := map[string]map[string]pathState{}
	for i, c := range []struct{ runDir, tree string }{
		{"inputs/foreign", filepath.Join(runRoot, "inputs", "foreign")},
		{"runs/../deliveries/foreign", filepath.Join(runRoot, "deliveries", "foreign")},
		{"runs/../../elsewhere/escaped", filepath.Join(f.dir, "elsewhere", "escaped")},
		{"runs/link", linked},
		{"runs", filepath.Join(runRoot, "runs", "unrecorded")},
		{"runs/gone", ""},
	} {
		r := numberedRun(i+1, 10)
		r.transcript = nil
		f.seedGCRun(t, db, task, r)
		dropCLI(t, db, r)
		must(t, os.RemoveAll(r.runDir))
		execSQL(t, db, "UPDATE stage_runs SET run_dir=? WHERE id=?", c.runDir, r.id)
		if c.tree != "" {
			readOnlyTree(t, filepath.Join(c.tree, "sub"), nil)
			before[c.tree] = treeStates(t, c.tree)
		}
	}
	must(t, os.Symlink(linked, filepath.Join(runRoot, "runs", "link")))
	good := numberedRun(20, 10)
	f.seedTrimmable(t, db, task, good)
	files := topLevel(t, good.runDir)

	if gc := f.gcAt(t, db, time.Now()); gc.RunDirsTrimmed != 1 {
		t.Errorf("gc result %+v, want only the well-recorded run dir trimmed", gc)
	}
	requireTrimmed(t, good.runDir, files)
	for tree, was := range before {
		requireUntouched(t, "a damaged record", tree, was)
	}
}

// TestGCCountsEachDirItCannotTrim: each directory a read-only run dir will not give up, and a delivery dir its
// read-only root will not, is one failed removal named in the daemon log; another run is still trimmed, and the
// command fails unavailable with those counts.
func TestGCCountsEachDirItCannotTrim(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	f.runDirRetention(t, 5)
	stuck, fine := numberedRun(1, 10), numberedRun(2, 10)
	f.seedTrimmable(t, db, task, stuck)
	f.seedTrimmable(t, db, task, fine)
	files := topLevel(t, fine.runDir)
	delivery := seedTaskDir(t, f, "deliveries", taskHex(task))
	locked := []string{stuck.runDir, filepath.Dir(delivery)}
	for _, dir := range locked {
		must(t, os.Chmod(dir, 0o555))
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	left := []string{filepath.Join(stuck.runDir, "cli"), filepath.Join(stuck.runDir, "harvest"), delivery}
	if ok, gc := gcOutcome(t, f); ok || gc.RunDirsTrimmed != 1 || removalsFailed(gc) != len(left) {
		t.Errorf("gc ok=%v result %+v (removals_failed %d), want a failure counting 1 run dir trimmed and %d failed removals",
			ok, gc, removalsFailed(gc), len(left))
	}
	requireTrimmed(t, fine.runDir, files)
	for _, dir := range locked {
		if mode := stateOf(t, dir).mode; mode.Perm() != 0o555 {
			t.Errorf("gc changed the mode of %s, which it keeps, to %v", dir, mode)
		}
	}
	p.terminate(t)
	for _, path := range left {
		if !strings.Contains(p.output.String(), path) {
			t.Errorf("the daemon log does not name %s:\n%s", path, redact(p.output.String()))
		}
	}
}

// TestGCRemovesAClosedTasksDeliveryDir: the delivery dir of a task closed just now goes at the next GC, read-only
// files included and its bytes counted, while the task's input dir waits for workspace_retention_days. The delivery
// dir of an open task, one no task names and the root stay.
func TestGCRemovesAClosedTasksDeliveryDir(t *testing.T) {
	f := newFixture(t)
	db, cfg := f.seedDB(t)
	closed := seedClosableTask(t, f, db, cfg, "delivery-closed")
	open := seedClosableTask(t, f, db, cfg, "delivery-open")
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	execSQL(t, db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', closed_at=?,
		outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}' WHERE id=?`, now.Add(-time.Nanosecond).Format(utcLayout), closed)
	gone := seedTaskDir(t, f, "deliveries", taskHex(closed))
	size := 0
	must(t, filepath.WalkDir(gone, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			size += int(info.Size())
		}
		return err
	}))
	kept := []string{
		seedInputs(t, f, taskHex(closed)),
		seedTaskDir(t, f, "deliveries", taskHex(open)),
		seedTaskDir(t, f, "deliveries", "0193a1b20000700080000000000ffff1"),
	}

	if gc := f.gcAt(t, db, now); int(gc.BytesFreed) != size {
		t.Errorf("gc result %+v, want the %d bytes of the closed task's delivery dir freed", gc, size)
	}
	if exists(t, gone) {
		t.Error("gc kept the delivery dir of a closed task")
	}
	for _, dir := range kept {
		if !exists(t, dir) {
			t.Errorf("gc removed %s", dir)
		}
	}
}
