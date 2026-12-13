package worker

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// releaseState answers what ReleaseWorkspaces asks of a State; every other call is a nil interface's.
type releaseState struct {
	State
	targets []contract.EndedWorkspace
	open    bool
	// failed are the runs whose release failed for good, which the store no longer offers.
	failed map[contract.UUID]string
}

func (s *releaseState) EndedRwMainWorkspaces(context.Context) ([]contract.EndedWorkspace, error) {
	var out []contract.EndedWorkspace
	for _, t := range s.targets {
		if _, failed := s.failed[t.RunID]; !failed {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *releaseState) FailWorkspaceRelease(_ context.Context, run contract.UUID, failure string) error {
	if s.failed == nil {
		s.failed = map[contract.UUID]string{}
	}
	s.failed[run] = failure
	return nil
}

func (s *releaseState) OpenGateOn(context.Context, contract.UUID) (bool, error) { return s.open, nil }

// released is one ended run on disk: a workspace and temp dir each owned by the run.
type released struct {
	target contract.EndedWorkspace
	temp   string
}

func newReleased(t *testing.T, id string) released {
	t.Helper()
	root := t.TempDir()
	r := released{temp: filepath.Join(root, "tmp", "t1")}
	dirs := map[string]string{"workspace": filepath.Join(root, "workspaces", id), "temp": r.temp}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{dirs["workspace"], dirs["temp"]} {
		if err := os.WriteFile(filepath.Join(dir, ".faro-owner"), []byte(id), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	temp := contract.AbsPath(r.temp)
	r.target = contract.EndedWorkspace{
		RunID: contract.UUID(id), Workspace: contract.AbsPath(dirs["workspace"]),
		TempDir: &temp, TempRoot: contract.AbsPath(filepath.Join(root, "tmp")),
	}
	return r
}

func workerOver(state State) *Worker {
	return New(Dependencies{State: state, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }})
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// logged captures what slog says until the test ends.
func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &out
}

func TestReleaseRemovesTheRecordedDirs(t *testing.T) {
	out := logged(t)
	run := newReleased(t, "run-a")
	state := &releaseState{targets: []contract.EndedWorkspace{run.target}}
	w := workerOver(state)
	if err := w.ReleaseWorkspaces(t.Context()); err != nil {
		t.Fatal(err)
	}
	if present(string(run.target.Workspace)) || present(run.temp) {
		t.Error("the run's workspace or temp dir stayed")
	}
	if len(state.failed) != 0 {
		t.Error("a release that went through marked the run as failed")
	}
	if out.Len() != 0 {
		t.Errorf("a normal release logged: %s", out)
	}
}

func TestReleaseWaitsForAnOpenGate(t *testing.T) {
	run := newReleased(t, "run-a")
	state := &releaseState{targets: []contract.EndedWorkspace{run.target}, open: true}
	w := workerOver(state)
	if err := w.ReleaseWorkspaces(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !present(string(run.target.Workspace)) || len(state.failed) != 0 {
		t.Fatal("a run under an open gate was released or marked")
	}
	state.open = false
	if err := w.ReleaseWorkspaces(t.Context()); err != nil {
		t.Fatal(err)
	}
	if present(string(run.target.Workspace)) {
		t.Error("the answered gate's run kept its workspace")
	}
}

// A temp dir the record puts outside the temp root is not the run's to remove, marker or not.
func TestReleaseKeepsATempDirOutsideTheRecordedRoot(t *testing.T) {
	run := newReleased(t, "run-a")
	elsewhere := newReleased(t, "run-a")
	outside := elsewhere.temp
	run.target.TempDir = (*contract.AbsPath)(&outside)
	w := workerOver(&releaseState{targets: []contract.EndedWorkspace{run.target}})
	if err := w.ReleaseWorkspaces(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !present(outside) {
		t.Error("a temp dir outside the temp root was removed")
	}
	if present(string(run.target.Workspace)) {
		t.Error("the run's own workspace stayed")
	}
}

// A removal that cannot be judged is logged once and the run is handed to GC across timer passes, a
// run-end release and a fresh worker, as after a daemon restart. The failure is
// recorded in the store, not in the run dir, so a run dir the daemon cannot traverse changes nothing.
func TestReleaseOfAnUnjudgeableRunIsLoggedOnceAcrossRestarts(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads an owner file whatever its mode")
	}
	out := logged(t)
	run := newReleased(t, "run-a")
	owner := filepath.Join(string(run.target.Workspace), ".faro-owner")
	if err := os.Chmod(owner, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(owner, 0o600) })
	state := &releaseState{targets: []contract.EndedWorkspace{run.target}}
	w := workerOver(state)
	w.releaseWorkspace(t.Context(), run.target) // the run's end
	for range 2 { // the second worker is a daemon restart
		for range 3 {
			if err := w.ReleaseWorkspaces(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		w = workerOver(state)
	}
	if n := strings.Count(out.String(), "worker_workspace_release_failed"); n != 1 {
		t.Errorf("%d release failures logged, want 1:\n%s", n, out)
	}
	if _, failed := state.failed[run.target.RunID]; !failed {
		t.Error("the store was not told the run's directories are left to GC")
	}
	if !present(string(run.target.Workspace)) {
		t.Error("the workspace whose owner could not be read was removed, want it left for GC")
	}
}
