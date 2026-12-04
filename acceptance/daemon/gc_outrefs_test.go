package daemon_test

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

// liveTask is a second, still queued task beside the fixture's own.
func liveTask(t *testing.T, f *fixture, db *sql.DB) contract.UUID {
	t.Helper()
	cfg, err := config.Load(f.configPath)
	must(t, err)
	spec := example[document](t, "task-spec.research")
	spec["idempotency_key"] = "reviewer:2026-11-26:live-task"
	raw := jsonBytes(t, spec)
	parsed := decodeAs[*contract.TaskSpec](t, "faro/task-spec.v1", raw)
	reply, err := fixtureEngine(db, cfg, f.pin).CreateTask(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"},
		*parsed, contract.SHA256(digest(raw)))
	must(t, err)
	return reply.TaskID
}

// TestGCDeletesExpiredOutRefsAndPrunesClones: a configured clone holds the out ref of a run whose task closed past
// workspace_retention_days and one of a run of a live task, an unreachable blob last touched in 1971 and one
// written now. GC deletes only the closed task's ref and prunes only the old blob: a blob a refused harvest left
// never reaches a later checkout, while a harvest still running keeps its fresh objects.
func TestGCDeletesExpiredOutRefsAndPrunesClones(t *testing.T) {
	f, db, closed := expiredGCSetup(t)
	expired := &gcRun{id: "0193a1b2-0000-7000-8000-000000000e41", created: "0193a1b2-0000-7000-8000-000000000e51",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, closed, expired)
	live := &gcRun{id: "0193a1b2-0000-7000-8000-000000000e42", created: "0193a1b2-0000-7000-8000-000000000e52",
		attempt: 1, endedDaysAgo: 10}
	f.seedGCRun(t, db, liveTask(t, f, db), live)

	clone := filepath.Join(f.dir, "inputs")
	runGit(t, clone, "init", "-q", "--object-format=sha1")
	put(t, filepath.Join(clone, "README.md"), []byte("inputs\n"))
	runGit(t, clone, "add", "-A")
	runGit(t, clone, "commit", "-qm", "inputs")
	head := runGit(t, clone, "rev-parse", "HEAD")
	outRef := func(run string) string { return "refs/faro/out/" + strings.ReplaceAll(run, "-", "") }
	runGit(t, clone, "update-ref", outRef(expired.id), head)
	runGit(t, clone, "update-ref", outRef(live.id), head)
	old := blob(t, clone, "a blob a refused harvest wrote\n")
	ancient := time.Date(1971, 1, 1, 0, 0, 0, 0, time.UTC)
	must(t, os.Chtimes(filepath.Join(clone, ".git", "objects", old[:2], old[2:]), ancient, ancient))
	fresh := blob(t, clone, "a blob a running harvest wrote\n")

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if ok, gc := gcOutcome(t, f); !ok || removalsFailed(gc) != 0 {
		t.Errorf("gc ok=%v result %+v, want success with nothing failed", ok, gc)
	}
	p.terminate(t)
	refs := runGit(t, clone, "for-each-ref", "--format=%(refname)", "refs/faro/out/")
	if strings.Contains(refs, outRef(expired.id)) || !strings.Contains(refs, outRef(live.id)) {
		t.Errorf("out refs after gc:\n%s\nwant only the live task's %s", refs, outRef(live.id))
	}
	if objectExists(t, clone, old) {
		t.Errorf("gc kept the unreachable blob %s from 1971", old)
	}
	if !objectExists(t, clone, fresh) {
		t.Errorf("gc pruned the fresh unreachable blob %s", fresh)
	}
}

// TestGCCountsAClonesItCannotRead: a configured clone GC cannot even look into may hold an out ref past retention or
// a refused blob; GC counts it as a failed removal and fails instead of reporting a clean sweep.
func TestGCCountsAClonesItCannotRead(t *testing.T) {
	f, db, closed := expiredGCSetup(t)
	f.seedGCRun(t, db, closed, &gcRun{id: "0193a1b2-0000-7000-8000-000000000e43", created: "0193a1b2-0000-7000-8000-000000000e53",
		attempt: 1, endedDaysAgo: 10})
	clone := filepath.Join(f.dir, "inputs")
	runGit(t, clone, "init", "-q", "--object-format=sha1")
	put(t, filepath.Join(clone, "README.md"), []byte("inputs\n"))
	runGit(t, clone, "add", "-A")
	runGit(t, clone, "commit", "-qm", "inputs")

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	must(t, os.Chmod(clone, 0))
	ok, gc := gcOutcome(t, f)
	must(t, os.Chmod(clone, 0o700))
	p.terminate(t)
	if ok || removalsFailed(gc) == 0 {
		t.Errorf("gc ok=%v result %+v over a clone it cannot read, want a failure counted", ok, gc)
	}
}

// gitleaksPath is the host's scanner: FARO_TEST_GITLEAKS, else gitleaks on PATH, else ~/bin/gitleaks.
func gitleaksPath(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("FARO_TEST_GITLEAKS"); path != "" {
		return path
	}
	if path, err := exec.LookPath("gitleaks"); err == nil {
		return path
	}
	if home, err := os.UserHomeDir(); err == nil {
		if info, err := os.Stat(filepath.Join(home, "bin", "gitleaks")); err == nil && info.Mode()&0o111 != 0 {
			return filepath.Join(home, "bin", "gitleaks")
		}
	}
	t.Fatal("no gitleaks: put it on PATH or in ~/bin, or set FARO_TEST_GITLEAKS")
	return ""
}

// blob writes content as a loose object of clone, reachable from nothing.
func blob(t *testing.T, clone, content string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "hash-object", "-w", "--stdin")
	cmd.Dir = clone
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	cmd.Stdin = strings.NewReader(content)
	out, err := cmd.Output()
	must(t, err)
	return strings.TrimSpace(string(out))
}

func objectExists(t *testing.T, clone, oid string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "cat-file", "-e", oid)
	cmd.Dir = clone
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	return cmd.Run() == nil
}
