package daemon_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// GC of read-only trees: a workspace may hold a Go module cache (directories
// 0555, files 0444) and links an agent wrote; GC removes it without following a
// link, and one path it cannot remove stops nothing else.

// writableOnCleanup makes every directory under root writable again before the
// fixture removes it, so a failing test leaves nothing behind.
func writableOnCleanup(t *testing.T, root string) {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
	})
}

// readOnlyTree writes a module-cache-like tree under dir: nested 0555
// directories, 0444 files and the given links, made read-only after the links
// exist. dir itself becomes 0555 too.
func readOnlyTree(t *testing.T, dir string, links map[string]string) {
	t.Helper()
	leaf := filepath.Join(dir, "pkg", "mod", "example.com", "m@v1.0.0", "sub")
	must(t, os.MkdirAll(leaf, 0o700))
	put(t, filepath.Join(leaf, "m.go"), []byte("package sub\n"))
	for name, target := range links {
		must(t, os.Symlink(target, filepath.Join(leaf, name)))
	}
	must(t, os.Chmod(filepath.Join(leaf, "m.go"), 0o444))
	for p := leaf; ; p = filepath.Dir(p) {
		must(t, os.Chmod(p, 0o555))
		if p == dir {
			return
		}
	}
}

type pathState struct {
	mode fs.FileMode
	data string
}

// stateOf is a path's mode and, for a regular file, its content.
func stateOf(t *testing.T, path string) pathState {
	t.Helper()
	info, err := os.Lstat(path)
	must(t, err)
	s := pathState{mode: info.Mode()}
	if info.Mode().IsRegular() {
		s.data = string(readFile(t, path))
	}
	return s
}

// expiredGCSetup is a fixture whose workspaces expire after 3 days and raw CLI
// logs after 30, with one cancelled task to hang runs on.
func expiredGCSetup(t *testing.T) (*fixture, *sql.DB, contract.UUID) {
	t.Helper()
	f := newFixture(t)
	writableOnCleanup(t, f.dir)
	retention := f.cfg["maintenance"].(document)
	retention["workspace_retention_days"], retention["cli_log_retention_days"] = int64(3), int64(30)
	f.writeConfig(t)
	db, cfg := f.seedDB(t)
	task := seedTask(t, db, cfg, f.pin)
	execSQL(t, db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', closed_at=?,
		outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}' WHERE id=?`, fixtureTime, task)
	return f, db, task
}

// TestGCRemovesReadOnlyTreesWithoutFollowingLinks: an expired workspace and
// temp dir made of 0555 directories and 0444 files both go, though they hold
// absolute links to a directory and a file outside them and dangling links;
// every link target keeps its content and mode.
func TestGCRemovesReadOnlyTreesWithoutFollowingLinks(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	outside := filepath.Join(f.dir, "outside")
	must(t, os.MkdirAll(filepath.Join(outside, "keep"), 0o700))
	put(t, filepath.Join(outside, "keep", "data.txt"), []byte("not Faro's\n"))
	put(t, filepath.Join(outside, "file.txt"), []byte("not Faro's either\n"))
	must(t, os.Chmod(filepath.Join(outside, "keep", "data.txt"), 0o444))
	must(t, os.Chmod(filepath.Join(outside, "file.txt"), 0o444))
	must(t, os.Chmod(filepath.Join(outside, "keep"), 0o555))
	targets := []string{filepath.Join(outside, "keep"), filepath.Join(outside, "keep", "data.txt"), filepath.Join(outside, "file.txt")}
	before := map[string]pathState{}
	for _, p := range targets {
		before[p] = stateOf(t, p)
	}

	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b11", created: "0193a1b2-0000-7000-8000-000000000c11",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, task, r)
	links := map[string]string{
		"dir-link": targets[0], "file-link": targets[2],
		"dangling": filepath.Join(f.dir, "nowhere", "missing"), "relative-dangling": "../../../../missing",
	}
	readOnlyTree(t, filepath.Join(r.workspace, "checkout", "gomodcache"), links)
	readOnlyTree(t, filepath.Join(r.tempD, "gocache"), links)
	must(t, os.Chmod(filepath.Join(r.workspace, "checkout"), 0o555))
	must(t, os.Chmod(r.workspace, 0o555))
	must(t, os.Chmod(r.tempD, 0o555))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	gc := finishedMaintenance(t, f.cliOK(t, nil, nil, "maintenance", "gc"), "gc").GC
	if gc == nil || gc.WorkspacesRemoved != 1 || gc.TempDirsRemoved != 1 {
		t.Fatalf("gc result %+v, want the read-only workspace and temp dir removed", gc)
	}
	for _, gone := range []string{r.workspace, r.tempD} {
		if exists(t, gone) {
			t.Errorf("%s survived gc", gone)
		}
	}
	for _, p := range targets {
		if got := stateOf(t, p); got != before[p] {
			t.Errorf("link target %s changed from %+v to %+v", p, before[p], got)
		}
	}
}

// TestGCContinuesPastAFailedRemoval: an expired workspace that cannot be
// unlinked from its read-only parent stops nothing: every other expired log
// and dir goes, the parent keeps its mode, and the command fails unavailable
// with a result counting what went and the one failed removal; the daemon's log
// names the path.
func TestGCContinuesPastAFailedRemoval(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	// Runs are judged in creation order: the stuck one comes first, and within
	// it the workspace before the temp dir.
	stuck := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b21", created: "0193a1b2-0000-7000-8000-000000000c21",
		attempt: 1, endedDaysAgo: 40}
	fine := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b22", created: "0193a1b2-0000-7000-8000-000000000c22",
		attempt: 2, endedDaysAgo: 40}
	for _, r := range []*gcRun{stuck, fine} {
		f.seedGCRun(t, db, task, r)
	}
	locked := filepath.Join(f.dir, "workspaces", "locked")
	must(t, os.Mkdir(locked, 0o700))
	moved := filepath.Join(locked, filepath.Base(stuck.workspace))
	must(t, os.Rename(stuck.workspace, moved))
	execSQL(t, db, "UPDATE stage_runs SET workspace_path = ? WHERE id = ?", moved, stuck.id)
	stuck.workspace = moved
	must(t, os.Chmod(locked, 0o555))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	out, stderr, err := f.cli(t, nil, nil, "maintenance", "gc")
	requireCLIFailure(t, err, stderr, "unavailable")
	doc := decodeAs[*contract.MaintenanceCommand](t, schemaMaintenance, out)
	if doc.State != contract.MaintenanceCommandStateFailed || doc.Finished == nil || doc.Finished.Ok ||
		doc.Finished.Error == nil || doc.Finished.Error.Code != contract.EventPayloadCommandFinishedErrorCodeUnavailable {
		t.Fatalf("faro maintenance gc printed %s, want a command failed unavailable", out)
	}
	var result struct {
		Kind contract.MaintenanceKind `json:"kind"`
		GC   *struct {
			CLILogsRemoved    int `json:"cli_logs_removed"`
			WorkspacesRemoved int `json:"workspaces_removed"`
			TempDirsRemoved   int `json:"temp_dirs_removed"`
			RemovalsFailed    int `json:"removals_failed"`
		} `json:"gc"`
	}
	must(t, json.Unmarshal(jsonBytes(t, doc.Finished.Result), &result))
	if result.Kind != "gc" || result.GC == nil || result.GC.CLILogsRemoved != 4 || result.GC.WorkspacesRemoved != 1 ||
		result.GC.TempDirsRemoved != 2 || result.GC.RemovalsFailed != 1 {
		t.Errorf("failed gc result %s, want 4 logs, 1 workspace and 2 temp dirs removed and 1 removal failed",
			jsonBytes(t, doc.Finished.Result))
	}
	for path, kept := range map[string]bool{
		stuck.workspace: true, fine.workspace: false, stuck.tempD: false, fine.tempD: false,
		filepath.Join(stuck.runDir, "inv-1.stdout"): false, filepath.Join(fine.runDir, "inv-1.stderr"): false,
		filepath.Join(stuck.runDir, "manifest.json"): true, filepath.Join(fine.runDir, "manifest.json"): true,
	} {
		if got := exists(t, path); got != kept {
			t.Errorf("%s exists=%v after gc, want %v", path, got, kept)
		}
	}
	if mode := stateOf(t, locked).mode; mode.Perm() != 0o555 {
		t.Errorf("gc changed the mode of %s, outside what it removes, to %v", locked, mode)
	}
	if got := operatorRows(t, f.openDB(t, "ro")); !slices.Equal(got, []string{"gc operator failed"}) {
		t.Errorf("run_maintenance rows %v, want one failed operator gc", got)
	}
	p.terminate(t)
	if !strings.Contains(p.output.String(), stuck.workspace) {
		t.Errorf("the daemon log does not name %s:\n%s", stuck.workspace, redact(p.output.String()))
	}
}

// TestGCKeepsAPartlyRemovedWorkspaceClaimed: an expired workspace holding a
// directory its owner cannot open (mode 000) either goes whole, or GC removes
// every other entry it holds, keeps its .faro-owner, fails unavailable counting
// it, and counts it again at the next GC: it never becomes unclaimed.
func TestGCKeepsAPartlyRemovedWorkspaceClaimed(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b31", created: "0193a1b2-0000-7000-8000-000000000c31",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, task, r)
	checkout := filepath.Join(r.workspace, "checkout")
	sealed := filepath.Join(checkout, "sealed")
	must(t, os.MkdirAll(filepath.Join(sealed, "inner"), 0o700))
	// Siblings on both levels, so some come after the sealed directory in any
	// readdir order.
	for i := range 16 {
		put(t, filepath.Join(checkout, fmt.Sprintf("f%02d", i)), []byte("x\n"))
		must(t, os.Mkdir(filepath.Join(checkout, fmt.Sprintf("d%02d", i)), 0o500))
	}
	put(t, filepath.Join(r.workspace, "a.txt"), []byte("x\n"))
	put(t, filepath.Join(r.workspace, "z.txt"), []byte("x\n"))
	must(t, os.Chmod(sealed, 0))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	out, stderr, err := f.cli(t, nil, nil, "maintenance", "gc")
	if !exists(t, sealed) {
		gc := finishedMaintenance(t, out, "gc").GC
		if gc == nil || gc.WorkspacesRemoved != 1 || exists(t, r.workspace) {
			t.Fatalf("gc result %+v removed the sealed directory but not its whole workspace", gc)
		}
		return
	}
	if owner, err := os.ReadFile(filepath.Join(r.workspace, ".faro-owner")); err != nil || string(owner) != r.id {
		t.Errorf(".faro-owner of the partly removed workspace: %q, %v; want it kept naming %s", owner, err, r.id)
	}
	for dir, want := range map[string][]string{r.workspace: {".faro-owner", "checkout"}, checkout: {"sealed"}} {
		entries, err := os.ReadDir(dir)
		must(t, err)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s holds %v after gc, want only %v", dir, names, want)
		}
	}
	for i := range 2 {
		if i > 0 {
			out, stderr, err = f.cli(t, nil, nil, "maintenance", "gc")
		}
		requireCLIFailure(t, err, stderr, "unavailable")
		doc := decodeAs[*contract.MaintenanceCommand](t, schemaMaintenance, out)
		var result contract.MaintenanceResult
		must(t, json.Unmarshal(jsonBytes(t, doc.Finished.Result), &result))
		if gc := result.GC; gc == nil || gc.WorkspacesRemoved != 0 || gc.RemovalsFailed == nil || *gc.RemovalsFailed != 1 {
			t.Errorf("gc %d result %s, want the workspace counted as one failed removal", i+1, jsonBytes(t, doc.Finished.Result))
		}
	}
}

// TestOlderGCResultStaysReadable: GC always writes removals_failed, and a gc
// result an older build stored without it still reads through
// GET /v1/maintenance/{id}.
func TestOlderGCResultStaysReadable(t *testing.T) {
	f := newFixture(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	out := f.cliOK(t, nil, nil, "maintenance", "gc")
	if gc := finishedMaintenance(t, out, "gc").GC; gc == nil || gc.RemovalsFailed == nil || *gc.RemovalsFailed != 0 {
		t.Fatalf("gc result %+v, want removals_failed 0", gc)
	}
	id := decodeAs[*contract.MaintenanceCommand](t, schemaMaintenance, out).CommandID
	res, err := f.openDB(t, "rw").ExecContext(t.Context(), `UPDATE events
		SET payload_json = json_remove(payload_json, '$.result.gc.removals_failed')
		WHERE kind = 'command.finished' AND causation_id = ?`, id)
	must(t, err)
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("rewrote %d command.finished events of %s (%v), want 1", n, id, err)
	}
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodGet, "http://faro/v1/maintenance/"+string(id), "", nil)
	gc := finishedMaintenance(t, response(t, resp, err, http.StatusOK), "gc").GC
	if gc == nil || gc.RemovalsFailed != nil {
		t.Errorf("older gc result read back as %+v, want it without removals_failed", gc)
	}
}
