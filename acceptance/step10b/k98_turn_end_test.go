package step10b_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// k98FakePodman models one run's container as files under its state dir.
// block-<sub> makes the next <sub> (info, rm or create) mark entered-<sub> and
// hang until killed, once; create records the container before it hangs, so a
// cancelled create may leave one behind. fail-rm refuses removing a container
// that exists (a stale-name removal of none still succeeds) and fail-start
// ends the attached start at once.
const k98FakePodman = `#!/bin/sh
set -eu
bin=${0%/*}
state=${bin%/*}
sub=$1
printf '%s\n' "$sub" >> "$state/calls"
case "$sub" in
  create) printf 'faro\n' > "$state/container";;
esac
if [ -f "$state/block-$sub" ]; then
  /bin/rm -f "$state/block-$sub"
  : > "$state/entered-$sub"
  while :; do /bin/sleep 0.02; done
fi
case "$sub" in
  info) printf '{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}\n';;
  create) ;;
  start)
    if [ -f "$state/fail-start" ]; then
      echo "fixture start refused" >&2
      exit 3
    fi
    : > "$state/running"
    while [ -f "$state/running" ]; do /bin/sleep 0.02; done;;
  inspect)
    [ -f "$state/container" ] || exit 1
    running=false
    if [ -f "$state/running" ]; then running=true; fi
    printf '[{"Id":"fixture-cid","State":{"Running":%s,"Pid":4242},"Config":{"Labels":{}}}]\n' "$running";;
  container)
    [ "${2:-}" = "exists" ]
    [ -f "$state/container" ] || exit 1;;
  exec)
    echo "fixture: no turn may start in this test" >&2
    exit 97;;
  rm)
    if [ -f "$state/fail-rm" ] && [ -f "$state/container" ]; then
      echo "fixture removal refused" >&2
      exit 79
    fi
    /bin/rm -f "$state/running" "$state/container";;
  *) exit 125;;
esac
`

// k98Fixture is one agent run's directory and a podman.Runtime over the fake
// podman in its own state directory.
type k98Fixture struct {
	state  string
	runDir string
	worker *worker.Worker
}

func newK98Fixture(t *testing.T) *k98Fixture {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "podman")
	podmanPath := filepath.Join(state, "bin", "podman")
	kfix7Must(t, os.MkdirAll(filepath.Dir(podmanPath), 0o700))
	kfix7Must(t, fakebin.Write(podmanPath, []byte(k98FakePodman), 0o700))
	t.Cleanup(func() { _ = os.Remove(filepath.Join(state, "running")) })

	job := kfix7AgentJob(t, dir)
	job.Spec.Agent.Permissions = []contract.Permission{}
	runDir := string(job.Paths.RunDir)
	kfix7Write(t, filepath.Join(runDir, "job.json"), mustJSON(t, job))
	kfix7Write(t, filepath.Join(runDir, "prompt.md"), []byte("prompt\n"))

	rt := podman.New(podman.Settings{
		Executable:      podmanPath,
		VerifyPlacement: func(context.Context, int) error { return nil },
	})
	w := worker.New(worker.Dependencies{
		Process:      fakeProcess{},
		AgentRuntime: rt,
		Runners:      kfix7Runners(),
		Now:          func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) },
	})
	return &k98Fixture{state: state, runDir: runDir, worker: w}
}

func (f *k98Fixture) arm(t *testing.T, name string) {
	t.Helper()
	kfix7Write(t, filepath.Join(f.state, name), nil)
}

// execCancelledIn runs Exec and cancels its context once podman's sub is
// running, returning what Exec returned.
func (f *k98Fixture) execCancelledIn(t *testing.T, sub string) error {
	t.Helper()
	f.arm(t, "block-"+sub)
	ctx, cancel := context.WithCancel(livewait.Context(t))
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.worker.Exec(ctx, f.runDir) }()
	entered := filepath.Join(f.state, "entered-"+sub)
	bound := time.After(livewait.Bound(t))
	for {
		if _, err := os.Stat(entered); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("Exec returned before podman %s ran: %v", sub, err)
		case <-bound:
			t.Fatalf("podman %s never ran", sub)
		case <-time.After(livewait.Interval):
		}
	}
	cancel()
	select {
	case err := <-done:
		return err
	case <-time.After(livewait.Bound(t)):
		t.Fatalf("Exec did not return after a cancel during podman %s", sub)
		return nil
	}
}

func (f *k98Fixture) calls(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.state, "calls"))
	kfix7Must(t, err)
	return strings.Fields(string(raw))
}

func (f *k98Fixture) containerLeft() bool {
	_, err := os.Stat(filepath.Join(f.state, "container"))
	return err == nil
}

type k98ExitRecord struct {
	Invocations []json.RawMessage                          `json:"invocations"`
	Failure     *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	Interrupted bool                                       `json:"interrupted"`
}

func (f *k98Fixture) exitRecord(t *testing.T) k98ExitRecord {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.runDir, "exit.json"))
	kfix7Must(t, err)
	var out k98ExitRecord
	kfix7Must(t, json.Unmarshal(raw, &out))
	return out
}

// K-98: a cancel that lands while the run's container is being prepared (podman
// info, the stale-container removal, create) and whose teardown is confirmed
// is a clean interruption: Exec returns nil, so `faro worker exec` exits 0
// without worker_exec_failed, and exit.json records an interrupted payload with
// no failure and no turn. No agent turn ever starts and no container is left.
func TestK98CancelDuringContainerPreparationIsCleanInterruption(t *testing.T) {
	for _, sub := range []string{"info", "rm", "create"} {
		t.Run(sub, func(t *testing.T) {
			f := newK98Fixture(t)
			if err := f.execCancelledIn(t, sub); err != nil {
				t.Errorf("Exec after a confirmed cancel during podman %s = %v, want nil (a clean cancel)", sub, err)
			}
			out := f.exitRecord(t)
			if !out.Interrupted || out.Failure != nil || len(out.Invocations) != 0 {
				t.Errorf("exit.json = interrupted %v, failure %+v, %d invocations; want interrupted, no failure, no invocation",
					out.Interrupted, out.Failure, len(out.Invocations))
			}
			for _, call := range f.calls(t) {
				if call == "exec" || call == "start" {
					t.Errorf("podman %s ran after the cancel; calls %v", call, f.calls(t))
				}
			}
			if f.containerLeft() {
				t.Errorf("the run's container is still present after Exec returned; calls %v", f.calls(t))
			}
		})
	}
}

// K-98: a cancel during create whose container removal is refused is no clean
// interruption: the unconfirmed teardown reaches Exec's caller.
func TestK98CancelDuringCreateWithRefusedRemovalSurfaces(t *testing.T) {
	f := newK98Fixture(t)
	f.arm(t, "fail-rm")
	err := f.execCancelledIn(t, "create")
	if err == nil {
		t.Fatal("Exec = nil after a cancel whose container removal was refused, want the teardown failure")
	}
	if !strings.Contains(err.Error(), "fixture removal refused") {
		t.Errorf("Exec error lacks the refused removal: %v", err)
	}
	if out := f.exitRecord(t); !out.Interrupted || out.Failure != nil {
		t.Errorf("exit.json = interrupted %v, failure %+v; want interrupted, no failure", out.Interrupted, out.Failure)
	}
}

// K-98: a launch that fails on its own (no cancel) and whose teardown also
// fails keeps its own error as the primary one: Exec's error carries both the
// start failure and the refused removal, and exit.json types the run as the
// launch's spawn_error, not as an interruption.
func TestK98FailedTeardownKeepsLaunchErrorPrimary(t *testing.T) {
	f := newK98Fixture(t)
	f.arm(t, "fail-start")
	f.arm(t, "fail-rm")
	err := f.worker.Exec(livewait.Context(t), f.runDir)
	if err == nil {
		t.Fatal("Exec = nil after a failed start and a refused removal")
	}
	if !strings.Contains(err.Error(), "fixture start refused") {
		t.Errorf("Exec error dropped the launch's own failure behind its teardown: %v", err)
	}
	if !strings.Contains(err.Error(), "fixture removal refused") {
		t.Errorf("Exec error dropped the refused removal: %v", err)
	}
	out := f.exitRecord(t)
	if out.Interrupted {
		t.Error("exit.json marks a launch failure with no cancel as interrupted")
	}
	if out.Failure == nil || out.Failure.Class != contract.FailureClassSpawnError {
		t.Errorf("exit.json failure = %+v, want class %s", out.Failure, contract.FailureClassSpawnError)
	}
}
