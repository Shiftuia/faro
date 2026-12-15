package daemon_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	_ "modernc.org/sqlite"
)

// The operator's `faro maintenance gc|backup` against a real daemon over its
// Unix socket: the command waits for the run_maintenance it queued and exits
// with its outcome, so a timer unit that runs it fails loudly.

const schemaMaintenance = "faro/api-read.v1#/$defs/maintenance_command"

// finishedMaintenance decodes the CLI's output: the command it waited for, done.
func finishedMaintenance(t *testing.T, out []byte, kind contract.MaintenanceKind) contract.MaintenanceResult {
	t.Helper()
	doc := decodeAs[*contract.MaintenanceCommand](t, schemaMaintenance, out)
	if doc.Kind != kind || doc.State != contract.MaintenanceCommandStateDone || doc.Finished == nil || !doc.Finished.Ok {
		t.Fatalf("faro maintenance %s printed an unfinished or failed command:\n%s", kind, out)
	}
	var result contract.MaintenanceResult
	must(t, json.Unmarshal(jsonBytes(t, doc.Finished.Result), &result))
	if result.Kind != kind {
		t.Fatalf("faro maintenance %s finished with a %s result", kind, result.Kind)
	}
	return result
}

// operatorRows lists the daemon's run_maintenance rows as "kind trigger state".
func operatorRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT json_extract(payload_json,'$.kind')||' '||
		json_extract(payload_json,'$.trigger')||' '||state FROM outbox WHERE kind='run_maintenance' ORDER BY seq`)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var row string
		must(t, rows.Scan(&row))
		out = append(out, row)
	}
	must(t, rows.Err())
	return out
}

func lastBackupAt(t *testing.T, f *fixture) *contract.Timestamp {
	t.Helper()
	return readDocument(t, "health", f.cliOK(t, nil, nil, "health")).(*contract.Health).Maintenance.LastBackupAt
}

// restoreCheck opens a backup as a database of its own, writing nothing next to
// it, and returns its integrity verdict and event count.
func restoreCheck(t *testing.T, path string) (string, int) {
	t.Helper()
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", uri.String())
	must(t, err)
	defer func() { _ = db.Close() }()
	var verdict string
	must(t, db.QueryRowContext(t.Context(), "PRAGMA integrity_check").Scan(&verdict))
	return verdict, countEvents(t, db)
}

// TestBackupFromTheCLI: each `faro maintenance backup` queues one
// operator backup, waits for it and prints it done; the copy is the owner's
// alone and passes its restore check; Faro keeps the backup_keep newest copies
// it made and nothing else in the directory changes; health shows the backup.
func TestBackupFromTheCLI(t *testing.T) {
	f := newFixture(t)
	f.cfg["maintenance"].(document)["backup_keep"] = int64(2)
	f.writeConfig(t)
	backups := filepath.Join(f.dir, "backup")
	put(t, filepath.Join(backups, "notes.txt"), []byte("not a backup\n"))
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if lastBackupAt(t, f) != nil {
		t.Fatal("health shows a backup before any ran")
	}
	peer := f.openDB(t, "ro")

	var made []string
	for range 3 {
		before := countEvents(t, peer)
		backup := finishedMaintenance(t, f.cliOK(t, nil, nil, "maintenance", "backup"), "backup").Backup
		if backup == nil || !backup.IntegrityOk {
			t.Fatalf("backup result %+v, want a copy that passed its check", backup)
		}
		path := string(backup.Path)
		if filepath.Dir(path) != backups {
			t.Fatalf("backup written to %s, want a file directly in %s", path, backups)
		}
		info, err := os.Stat(path)
		must(t, err)
		if info.Mode() != 0o600 || info.Size() != int64(backup.Bytes) {
			t.Errorf("backup %s: mode %v size %d, want -rw------- and %d bytes", path, info.Mode(), info.Size(), backup.Bytes)
		}
		verdict, events := restoreCheck(t, path)
		if verdict != "ok" || events != backup.EventCount || events < before {
			t.Errorf("restored %s: integrity %q with %d events, result says %d, %d existed before the trigger",
				path, verdict, events, backup.EventCount, before)
		}
		made = append(made, filepath.Base(path))
	}
	entries, err := os.ReadDir(backups)
	must(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	keep := []string{made[1], made[2], "notes.txt"}
	slices.Sort(keep)
	if !slices.Equal(names, keep) {
		t.Errorf("backup directory holds %v, want the two newest copies and the foreign file %v", names, keep)
	}
	want := []string{"backup operator done", "backup operator done", "backup operator done"}
	if got := operatorRows(t, peer); !slices.Equal(got, want) {
		t.Errorf("run_maintenance rows %v, want %v", got, want)
	}
	if lastBackupAt(t, f) == nil {
		t.Error("health shows no backup after three")
	}
}

// TestFailedBackupFailsTheCLI: a backup that cannot be written fails its
// command unavailable, and the CLI exits 1 naming that code; health shows no
// backup. A malformed maintenance command line sends nothing.
func TestFailedBackupFailsTheCLI(t *testing.T) {
	f := newFixture(t)
	notADirectory := filepath.Join(f.dir, "state", "backup-file")
	put(t, notADirectory, []byte("a file where the backup directory should be\n"))
	f.cfg["maintenance"].(document)["backup_dir"] = notADirectory
	f.writeConfig(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	_, stderr, err := f.cli(t, nil, nil, "maintenance", "backup")
	requireCLIFailure(t, err, stderr, "unavailable")
	peer := f.openDB(t, "ro")
	if got := operatorRows(t, peer); !slices.Equal(got, []string{"backup operator failed"}) {
		t.Errorf("run_maintenance rows %v, want one failed operator backup", got)
	}
	if lastBackupAt(t, f) != nil {
		t.Error("health shows a backup that failed")
	}
	if data := readFile(t, notADirectory); !strings.HasPrefix(string(data), "a file where") {
		t.Error("the failed backup overwrote the file in its place")
	}

	for _, args := range [][]string{{"maintenance"}, {"maintenance", "vacuum"}, {"maintenance", "gc", "--wait-s", "0"},
		{"maintenance", "gc", "--wait-s", "soon"}, {"maintenance", "gc", "extra"}} {
		_, _, err := f.cli(t, nil, nil, args...)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("faro %v: %v, want usage status 2", args, err)
		}
	}
	if got := operatorRows(t, peer); len(got) != 1 {
		t.Errorf("malformed command lines queued maintenance: %v", got)
	}
}

// gcRun is one ended stage run seeded with its directories.
type gcRun struct {
	id, created              string
	attempt, endedDaysAgo    int
	invocations              int // recorded CLI processes; 0 means 1
	foreignTemp              bool
	runDir, workspace, tempD string
	// transcript, when set, is the run's native transcript, recorded whole: at
	// transcriptPath if set (a CLI's shared home), else under <run dir>/cli.
	transcript     []byte
	transcriptPath string
}

// stdout is the raw stdout seeded for the run's nth invocation, distinct per run and invocation.
func (r *gcRun) stdout(n int) []byte {
	return []byte(strings.Repeat("raw stdout of "+r.id+" invocation "+strconv.Itoa(n)+"\n", 64))
}

// seedGCRun stores a failed run of task that ended days ago, with its recorded
// invocations and a run dir holding its manifest and each invocation's raw CLI
// logs (their digests and sizes recorded), its native transcript if it has one,
// and a workspace and temp dir that carry its ownership marker (the temp dir
// another run's, if foreignTemp).
func (f *fixture) seedGCRun(t *testing.T, db *sql.DB, task contract.UUID, r *gcRun) {
	t.Helper()
	hex := strings.ReplaceAll(r.id, "-", "")
	r.runDir = filepath.Join(f.dir, "runs", "runs", hex)
	r.workspace = filepath.Join(f.dir, "workspaces", hex)
	r.tempD = filepath.Join(f.dir, "tmp", "t"+hex[len(hex)-8:])
	for _, dir := range []string{r.runDir, filepath.Join(r.workspace, "checkout"), r.tempD} {
		must(t, os.MkdirAll(dir, 0o700))
	}
	for name, body := range map[string]string{"manifest.json": "{}\n", "exit.json": "{}\n"} {
		put(t, filepath.Join(r.runDir, name), []byte(body))
	}
	invocations := max(r.invocations, 1)
	for n := 1; n <= invocations; n++ {
		prefix := filepath.Join(r.runDir, "inv-"+strconv.Itoa(n))
		put(t, prefix+".stdout", r.stdout(n))
		put(t, prefix+".stderr", []byte("raw stderr\n"))
	}
	put(t, filepath.Join(r.workspace, "checkout", "README.md"), []byte("checked out\n"))
	put(t, filepath.Join(r.workspace, ".faro-owner"), []byte(r.id))
	owner := r.id
	if r.foreignTemp {
		owner = "0193a1b2-0000-7000-8000-0000000000ff"
	}
	put(t, filepath.Join(r.tempD, ".faro-owner"), []byte(owner))
	ended := time.Now().UTC().AddDate(0, 0, -r.endedDaysAgo).Format("2006-01-02T15:04:05.000000000Z")
	payload := contract.EventPayloadStageRunCreated{Stage: "execute", Kind: "execute", Attempt: r.attempt}
	execSQL(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
		VALUES(?,?,'stage_run.created',?,?,'system','engine','event',?,?)`, r.created, fixtureTime, task, r.id, appliedEvent,
		string(jsonBytes(t, payload)))
	execSQL(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,ended_at,failure_class,
		role,resolved_cli,resolved_model,resolved_effort,route_source,account_id,run_dir,workspace_path,temp_dir)
		VALUES(?,?,'execute','execute',?,(SELECT seq FROM events WHERE id=?),'failed',?,?,'transient',
		'research','subscription','pinned-model','high','routing_table','primary-account',?,?,?)`,
		r.id, task, r.attempt, r.created, fixtureTime, ended, "runs/"+hex, r.workspace, r.tempD)
	stderr := []byte("raw stderr\n")
	for n := 1; n <= invocations; n++ {
		kind := "initial"
		if n > 1 {
			kind = "repair"
		}
		execSQL(t, db, `INSERT INTO invocations(stage_run_id,n,kind,started_at,ended_at,terminal_event,input_tokens,
			output_tokens,cache_read_tokens,cache_write_tokens,usage_partial,stdout_sha256,stdout_bytes,stderr_sha256,
			stderr_bytes,event_id) VALUES(?,?,?,?,?,1,0,0,0,0,0,?,?,?,?,?)`,
			r.id, n, kind, fixtureTime, ended, digest(r.stdout(n)), len(r.stdout(n)), digest(stderr), len(stderr), r.created)
	}
	if r.transcript != nil {
		if r.transcriptPath == "" {
			r.transcriptPath = filepath.Join(r.runDir, "cli", "projects", "-work", r.id+".jsonl")
		}
		must(t, os.MkdirAll(filepath.Dir(r.transcriptPath), 0o700))
		put(t, r.transcriptPath, r.transcript)
		execSQL(t, db, `UPDATE stage_runs SET session_id=?, transcript_path=?, transcript_sha256=?, transcript_bytes=?,
			transcript_offset_start=0, transcript_offset_end=? WHERE id=?`,
			r.id, r.transcriptPath, digest(r.transcript), len(r.transcript), len(r.transcript), r.id)
	}
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// TestGCFromTheCLI: `faro maintenance gc` removes the raw CLI stderr of
// runs that ended more than cli_log_retention_days ago, and the workspace and
// temp dir of runs that ended more than workspace_retention_days ago when their
// .faro-owner names the run; an agent's stdout is its transcript and stays
// (task 60599), as do manifests and every other path, and the result counts
// what went.
func TestGCFromTheCLI(t *testing.T) {
	f := newFixture(t)
	retention := f.cfg["maintenance"].(document)
	retention["workspace_retention_days"], retention["cli_log_retention_days"] = int64(3), int64(30)
	f.writeConfig(t)
	db, cfg := f.seedDB(t)
	task := seedTask(t, db, cfg, f.pin)
	execSQL(t, db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', closed_at=?,
		outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}' WHERE id=?`, fixtureTime, task)
	old := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b01", created: "0193a1b2-0000-7000-8000-000000000c01",
		attempt: 1, endedDaysAgo: 40, foreignTemp: true}
	mid := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b02", created: "0193a1b2-0000-7000-8000-000000000c02",
		attempt: 2, endedDaysAgo: 10}
	recent := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b03", created: "0193a1b2-0000-7000-8000-000000000c03",
		attempt: 3, endedDaysAgo: 1}
	for _, r := range []*gcRun{old, mid, recent} {
		f.seedGCRun(t, db, task, r)
	}
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	gc := finishedMaintenance(t, f.cliOK(t, nil, nil, "maintenance", "gc"), "gc").GC
	if gc == nil || gc.CLILogsRemoved != 1 || gc.WorkspacesRemoved != 2 || gc.TempDirsRemoved != 1 ||
		gc.RunDirsTrimmed != 0 || gc.BytesFreed <= 0 {
		t.Fatalf("gc result %+v, want 1 log, 2 workspaces, 1 temp dir, no run dir and some bytes", gc)
	}
	for path, kept := range map[string]bool{
		filepath.Join(old.runDir, "inv-1.stdout"): true, filepath.Join(old.runDir, "inv-1.stderr"): false,
		filepath.Join(old.runDir, "manifest.json"): true, filepath.Join(old.runDir, "exit.json"): true,
		old.workspace: false, old.tempD: true,
		filepath.Join(mid.runDir, "inv-1.stdout"): true, filepath.Join(mid.runDir, "inv-1.stderr"): true,
		mid.workspace: false, mid.tempD: false,
		filepath.Join(recent.runDir, "inv-1.stdout"): true, recent.workspace: true, recent.tempD: true,
		filepath.Join(f.dir, "workspaces"): true, filepath.Join(f.dir, "tmp"): true,
	} {
		if got := exists(t, path); got != kept {
			t.Errorf("%s exists=%v after gc, want %v", path, got, kept)
		}
	}
	if got := operatorRows(t, f.openDB(t, "ro")); !slices.Equal(got, []string{"gc operator done"}) {
		t.Errorf("run_maintenance rows %v, want one finished operator gc", got)
	}
}
