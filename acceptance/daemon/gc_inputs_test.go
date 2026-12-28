package daemon_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/maintenance"
)

// seedClosableTask records a research task under its own idempotency key and returns it.
func seedClosableTask(t *testing.T, f *fixture, db *sql.DB, cfg contract.Config, key string) contract.UUID {
	t.Helper()
	doc := example[document](t, "task-spec.research")
	doc["idempotency_key"] = key
	raw := jsonBytes(t, doc)
	spec := decodeAs[*contract.TaskSpec](t, "faro/task-spec.v1", raw)
	reply, err := fixtureEngine(db, cfg, f.pin).CreateTask(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"},
		*spec, contract.SHA256(digest(raw)))
	must(t, err)
	return reply.TaskID
}

// taskHex names a task's own dirs under the run root.
func taskHex(task contract.UUID) string { return strings.ReplaceAll(string(task), "-", "") }

// seedInputs writes a task's input dir under the run root as intake leaves it.
func seedInputs(t *testing.T, f *fixture, name string) string {
	t.Helper()
	return seedTaskDir(t, f, "inputs", name)
}

// seedTaskDir writes <run_root>/<kind>/<name>: read-only files in a dir only the owner may enter, which GC must still
// remove.
func seedTaskDir(t *testing.T, f *fixture, kind, name string) string {
	t.Helper()
	dir := filepath.Join(f.dir, "runs", kind, name)
	must(t, os.MkdirAll(dir, 0o700))
	for file, body := range map[string]string{"frame.png": "\x89PNG frame", "notes.txt": "Two boats.\n"} {
		put(t, filepath.Join(dir, file), []byte(body))
		must(t, os.Chmod(filepath.Join(dir, file), 0o400))
	}
	must(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir
}

// TestGCRemovesAClosedTasksInputFiles: `faro maintenance gc` removes the input dir of a task closed more than
// workspace_retention_days ago, read-only files included, and keeps the dir of a task closed more recently, of an
// open task and one no task names.
func TestGCRemovesAClosedTasksInputFiles(t *testing.T) {
	f := newFixture(t)
	f.cfg["maintenance"].(document)["workspace_retention_days"] = int64(3)
	f.writeConfig(t)
	db, cfg := f.seedDB(t)
	closedAgo := func(task contract.UUID, days int) {
		closed := time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02T15:04:05.000000000Z")
		execSQL(t, db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', closed_at=?,
			outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}' WHERE id=?`, closed, task)
	}
	old := seedClosableTask(t, f, db, cfg, "inputs-old")
	recent := seedClosableTask(t, f, db, cfg, "inputs-recent")
	open := seedClosableTask(t, f, db, cfg, "inputs-open")
	closedAgo(old, 10)
	closedAgo(recent, 1)
	dirs := map[string]bool{
		seedInputs(t, f, taskHex(old)):                       false,
		seedInputs(t, f, taskHex(recent)):                    true,
		seedInputs(t, f, taskHex(open)):                      true,
		seedInputs(t, f, "0193a1b20000700080000000000ffff0"): true,
	}
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	if gc := finishedMaintenance(t, f.cliOK(t, nil, nil, "maintenance", "gc"), "gc").GC; gc == nil || gc.BytesFreed <= 0 {
		t.Fatalf("gc result %+v, want the freed input bytes counted", gc)
	}
	for dir, kept := range dirs {
		if got := exists(t, dir); got != kept {
			t.Errorf("%s exists=%v after gc, want %v", dir, got, kept)
		}
	}
	if !exists(t, filepath.Join(f.dir, "runs", "inputs")) {
		t.Error("gc removed the inputs root")
	}
}

// seedStaging writes an intake staging dir under the inputs root as a killed serve leaves it: a read-only file in
// a .staging- dir, both last changed age before now.
func seedStaging(t *testing.T, f *fixture, name string, now time.Time, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(f.dir, "runs", "inputs", name)
	must(t, os.MkdirAll(dir, 0o700))
	file := filepath.Join(dir, "frame.png")
	put(t, file, []byte("\x89PNG half a frame"))
	must(t, os.Chmod(file, 0o400))
	at := now.Add(-age)
	must(t, os.Chtimes(file, at, at))
	must(t, os.Chtimes(dir, at, at))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir
}

// TestGCSweepsStagingDirsOlderThanTheSafetyWindow: a staging dir intake left behind (a killed serve never runs its
// deferred removal) goes at GC once it is more than an hour old, read-only file included, while a younger one, which
// an intake may still be writing, stays, and so does a task's input dir. The sweep runs on a fixed clock.
func TestGCSweepsStagingDirsOlderThanTheSafetyWindow(t *testing.T) {
	f := newFixture(t)
	db, cfg := f.seedDB(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	open := seedClosableTask(t, f, db, cfg, "staging-open")
	dirs := map[string]bool{
		seedStaging(t, f, ".staging-1111", now, 2*time.Hour):    false,
		seedStaging(t, f, ".staging-2222", now, 25*time.Hour):   false,
		seedStaging(t, f, ".staging-3333", now, 10*time.Minute): true,
		seedStaging(t, f, ".staging-4444", now, 50*time.Minute): true,
		seedInputs(t, f, taskHex(open)):                         true,
	}

	result, err := maintenance.New(db, cfg, func() time.Time { return now }, nil).Run(t.Context(),
		contract.CommandPayloadRunMaintenance{Kind: contract.MaintenanceKindGC, Trigger: contract.CommandPayloadRunMaintenanceTriggerOperator})
	must(t, err)
	if result.GC == nil {
		t.Fatal("gc returned no gc result")
	}
	if failed := result.GC.RemovalsFailed; failed != nil && *failed != 0 {
		t.Errorf("gc counts %d failed removals, want none", *failed)
	}
	for dir, kept := range dirs {
		if got := exists(t, dir); got != kept {
			t.Errorf("%s exists=%v after gc, want %v", filepath.Base(dir), got, kept)
		}
	}
	if !exists(t, filepath.Join(f.dir, "runs", "inputs")) {
		t.Error("gc removed the inputs root")
	}
}
