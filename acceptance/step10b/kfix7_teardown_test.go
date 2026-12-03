package step10b_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const kfix7FakePodman = `#!/bin/sh
set -eu
bin=${0%/*}
state=${bin%/*}
case "$1" in
  info) printf '{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}\n';;
  create)
    [ "${2:-}" = "--name" ]
    printf '%s\n' "$3" > "$state/container"
    for arg do
      case "$arg" in
        faro.run=*) printf '%s\n' "${arg#*=}" > "$state/container-run";;
      esac
    done;;
  start)
    : > "$state/running"
    while [ -f "$state/running" ]; do /bin/sleep 0.02; done;;
  inspect)
    [ -f "$state/container" ] || exit 1
    running=false
    if [ -f "$state/running" ]; then running=true; fi
    printf '[{"Id":"fixture-cid","State":{"Running":%s,"Pid":4242},"Config":{"Labels":{"faro.run":"%s","faro.instance":"0193a5d0-0001-7000-8000-00000000fa23"}}}]\n' "$running" "$(/bin/cat "$state/container-run")";;
  exec)
    [ -f "$state/running" ]
    shift
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --interactive|-i) shift;;
        --env|--workdir|-e|-w) shift 2;;
        *) break;;
      esac
    done
    shift 2
    session=
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --session-id|--resume) session="$2"; shift 2;;
        *) shift;;
      esac
    done
    /bin/cat > /dev/null
    result=$(/bin/cat "$state/result.json")
    printf '{"type":"result","subtype":"success","is_error":false,"session_id":"%s","total_cost_usd":0.01,"structured_output":%s}\n' "$session" "$result";;
  rm)
    if [ -f "$state/fail-removal" ]; then
      echo "fixture removal refused" >&2
      exit 79
    fi
    /bin/rm -f "$state/running" "$state/container";;
  *) exit 125;;
esac
`

// Container removal failures must survive alongside supervision errors and
// cancellation, propagate from Exec, and block normal collection settlement
// until teardown is confirmed.
// INV-3
func TestKfix7ContainerTeardownAndSettlement(t *testing.T) {
	t.Run("podman-supervision-and-removal-both-fail", func(t *testing.T) {
		dir, err := os.MkdirTemp("", "fk7p-")
		kfix7Must(t, err)
		t.Cleanup(func() {
			_ = os.Remove(filepath.Join(dir, "running"))
			_ = os.RemoveAll(dir)
		})
		podmanPath := filepath.Join(dir, "bin", "podman")
		kfix7Must(t, os.MkdirAll(filepath.Dir(podmanPath), 0o700))
		kfix7Must(t, os.WriteFile(podmanPath, []byte(kfix7FakePodman), 0o700))
		kfix7Write(t, filepath.Join(dir, "result.json"), loadResearchDoneBody(t))

		socket := filepath.Join(dir, "m.sock")
		ln, err := net.Listen("unix", socket)
		kfix7Must(t, err)
		t.Cleanup(func() { _ = ln.Close() })

		rt := podman.New(podman.Settings{
			Image:           "localhost/faro-fixture@sha256:" + strings.Repeat("a", 64),
			Executable:      podmanPath,
			ProxySocket:     socket,
			InstanceID:      "0193a5d0-0001-7000-8000-00000000fa23",
			DeploymentID:    "0193a5d0-0001-7000-8000-00000000fa22",
			VerifyPlacement: func(context.Context, int) error { return nil },
		})

		job := kfix7AgentJob(t, dir)
		inv := worker.Invocation{Job: job, Runner: claudecli.New(), Stdin: []byte("prompt\n")}
		// First turn creates and caches the run container without interrupting it.
		if _, err := rt.Run(t.Context(), inv); err != nil {
			t.Fatalf("initial turn failed: %v", err)
		}
		// Arm removal refusal and cancel before the second turn so Supervise returns
		// context.Canceled while endContainer also fails.
		kfix7Write(t, filepath.Join(dir, "fail-removal"), nil)
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = rt.Run(canceledCtx, inv)
		if err == nil {
			t.Fatal("expected error when supervision and container removal both failed")
		}
		if !strings.Contains(err.Error(), "remov") && !strings.Contains(err.Error(), "fixture removal refused") {
			t.Errorf("podman dropped removal failure when supervision also failed: %v", err)
		}
	})

	t.Run("exec-cancellation-preserves-teardown-error", func(t *testing.T) {
		dir := t.TempDir()
		job := kfix7AgentJob(t, dir)
		job.Spec.Agent.Permissions = []contract.Permission{}
		runDir := string(job.Paths.RunDir)
		kfix7Write(t, filepath.Join(runDir, "job.json"), mustJSON(t, job))
		kfix7Write(t, filepath.Join(runDir, "prompt.md"), []byte("prompt\n"))

		errTeardown := errors.New("remove container after interruption: exit 79")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rt := &fakeAgentRuntime{
			run: func(context.Context, worker.Invocation) (worker.InvocationResult, error) {
				cancel()
				return worker.InvocationResult{}, errTeardown
			},
		}
		w := worker.New(worker.Dependencies{
			Process:      fakeProcess{},
			AgentRuntime: rt,
			Runners:      kfix7Runners(),
			Now:          func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
		})
		err := w.Exec(ctx, runDir)
		if !errors.Is(err, errTeardown) {
			t.Errorf("Exec replaced teardown error with %v, want errors.Is(_, %v)", err, errTeardown)
		}
	})

	t.Run("exec-propagates-deferred-close-failure", func(t *testing.T) {
		dir := t.TempDir()
		job := kfix7AgentJob(t, dir)
		job.Spec.Agent.Permissions = []contract.Permission{}
		runDir := string(job.Paths.RunDir)
		kfix7Write(t, filepath.Join(runDir, "job.json"), mustJSON(t, job))
		kfix7Write(t, filepath.Join(runDir, "prompt.md"), []byte("prompt\n"))

		errClose := errors.New("podman rm failed on close")
		sess := job.Spec.Agent.Session.SessionID
		var body map[string]any
		kfix7Must(t, json.Unmarshal(loadResearchDoneBody(t), &body))
		rt := &fakeAgentRuntime{
			run: func(context.Context, worker.Invocation) (worker.InvocationResult, error) {
				return worker.InvocationResult{
					TerminalEvent: true,
					SessionID:     &sess,
					Result: &contract.EventPayloadStageRunEndedResult{
						Schema:     contract.OutputContractFaroResultResearchV1,
						RoutingKey: "done",
						Body:       body,
					},
				}, nil
			},
			closeFn: func(context.Context, contract.Job) error { return errClose },
		}
		w := worker.New(worker.Dependencies{
			Process:      fakeProcess{},
			AgentRuntime: rt,
			Runners:      kfix7Runners(),
			Now:          func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
		})
		err := w.Exec(t.Context(), runDir)
		if !errors.Is(err, errClose) {
			t.Errorf("Exec swallowed deferred container close failure: got %v, want errors.Is(_, %v)", err, errClose)
		}
	})

	t.Run("collection-requires-confirmed-container-close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			dir := t.TempDir()
			cmd := loadStartCommand(t, dir, dir, strings.Repeat("a", 40))
			var payload contract.CommandPayloadStartJob
			pb, err := json.Marshal(cmd.Payload)
			kfix7Must(t, err)
			kfix7Must(t, json.Unmarshal(pb, &payload))
			job := payload.Job
			job.WorkspaceKind = contract.WorkspaceKindDir
			job.Repos = []contract.JobReposElem{}
			payload.Job = job
			var m map[string]any
			pb, err = json.Marshal(payload)
			kfix7Must(t, err)
			kfix7Must(t, json.Unmarshal(pb, &m))
			cmd.Payload = m

			errClose := errors.New("container still alive")
			var closeAttempts atomic.Int32
			var settledBeforeClose atomic.Bool

			state := newKfix7WorkerState(job)
			rt := &fakeAgentRuntime{
				closeFn: func(context.Context, contract.Job) error {
					if closeAttempts.Add(1) < 3 {
						return errClose
					}
					return nil
				},
			}
			sys := &finishingSystemd{
				runDir: string(job.Paths.RunDir),
				result: loadResearchDoneBody(t),
			}
			checkedState := &checkingState{
				kfix7WorkerState: state,
				onEnd: func() {
					if closeAttempts.Load() < 3 {
						settledBeforeClose.Store(true)
					}
				},
			}
			w := worker.New(worker.Dependencies{
				State:        checkedState,
				Systemd:      sys,
				Launcher:     noopLauncher{},
				AgentRuntime: rt,
				Runners:      kfix7Runners(),
				Instructions: func(context.Context, contract.Job) (string, string, error) { return "role", "stage", nil },
				Now:          time.Now,
				Revision:     contract.GitSHA(strings.Repeat("a", 40)),
				Executable:   "/nonexistent/faro",
			})

			if err := w.Handle(livewait.Context(t), cmd, 1); err != nil {
				t.Fatalf("Handle returned error: %v", err)
			}
			if closeAttempts.Load() < 3 {
				t.Errorf("normal collection settled after only %d AgentRuntime.Close attempts, want >= 3", closeAttempts.Load())
			}
			if settledBeforeClose.Load() {
				t.Error("normal collection submitted stage_run.ended before container close succeeded")
			}
			ended := state.endedPayload(t)
			if ended.State != contract.TerminalStageRunStateSucceeded {
				t.Errorf("expected succeeded run once close succeeded, got %s (%+v)", ended.State, ended.Failure)
			}
		})
	})
}

func loadResearchDoneBody(t *testing.T) []byte {
	t.Helper()
	return shipped.Instance[json.RawMessage](t, "result.research.done")
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	kfix7Must(t, err)
	return b
}

func kfix7AgentJob(t *testing.T, dir string) contract.Job {
	t.Helper()
	job := shipped.Instance[struct {
		Payload contract.CommandPayloadStartJob
	}](t, "command.start-job").Payload.Job
	job.Paths.RunDir = contract.AbsPath(filepath.Join(dir, "run"))
	job.Paths.Workspace = contract.AbsPath(filepath.Join(dir, "workspace"))
	job.Paths.TempRoot = contract.AbsPath(filepath.Join(dir, "tmp"))
	job.Spec.Agent.TokenFile = contract.AbsPath(filepath.Join(dir, "account.token"))
	job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeNew
	job.Spec.Agent.Session.PreviousTotalCostUSD = nil
	kfix7Must(t, os.MkdirAll(filepath.Join(string(job.Paths.RunDir), "cli", "skills"), 0o700))
	kfix7Must(t, os.MkdirAll(string(job.Paths.Workspace), 0o700))
	kfix7Must(t, os.MkdirAll(string(job.Paths.TempRoot), 0o700))
	kfix7Write(t, string(job.Spec.Agent.TokenFile), []byte("CLAUDE_CODE_OAUTH_TOKEN=kfix7-fixture-token\n"))
	return job
}

type fakeProcess struct{}

func (fakeProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{Pid: 42, PidStartTime: 1, BootID: "boot-fixture"}, nil
}

func (fakeProcess) Run(context.Context, worker.Invocation) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, errors.New("unexpected host Process.Run")
}

// kfix7Runners is the payload's runner registry; the fake runtimes here never
// start the runner's process.
func kfix7Runners() map[contract.CLI]worker.Runner {
	return map[contract.CLI]worker.Runner{contract.CLISubscription: claudecli.New()}
}

type fakeAgentRuntime struct {
	run     func(context.Context, worker.Invocation) (worker.InvocationResult, error)
	closeFn func(context.Context, contract.Job) error
}

func (f *fakeAgentRuntime) Run(ctx context.Context, inv worker.Invocation) (worker.InvocationResult, error) {
	if f.run != nil {
		return f.run(ctx, inv)
	}
	return worker.InvocationResult{}, nil
}

func (f *fakeAgentRuntime) Close(ctx context.Context, job contract.Job) error {
	if f.closeFn != nil {
		return f.closeFn(ctx, job)
	}
	return nil
}

func (f *fakeAgentRuntime) Sweep(context.Context, func(context.Context, contract.UUID) (bool, error)) error {
	return nil
}

type checkingState struct {
	*kfix7WorkerState
	onEnd func()
}

func (c *checkingState) Submit(ctx context.Context, report contract.EventRecord) error {
	if report.Kind == contract.EventKindStageRunEnded && c.onEnd != nil {
		c.onEnd()
	}
	return c.kfix7WorkerState.Submit(ctx, report)
}

func (c *checkingState) SubmitCompletion(ctx context.Context, started, ended contract.EventRecord) error {
	if ended.Kind == contract.EventKindStageRunEnded && c.onEnd != nil {
		c.onEnd()
	}
	return c.kfix7WorkerState.SubmitCompletion(ctx, started, ended)
}

type finishingSystemd struct {
	mu      sync.Mutex
	started bool
	runDir  string
	result  []byte
}

func (f *finishingSystemd) StartTransientUnit(_ context.Context, _ worker.UnitSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = true
	var body map[string]any
	if err := json.Unmarshal(f.result, &body); err != nil {
		return err
	}
	res := contract.EventPayloadStageRunEndedResult{
		Schema:     contract.OutputContractFaroResultResearchV1,
		RoutingKey: "done",
		Body:       body,
	}
	rawRes, err := json.Marshal(res)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(f.runDir, "exec.json"), []byte(`{"pid":42,"pid_start_time":1,"boot_id":"b","started_at":"2026-12-01T12:00:00Z"}`), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(f.runDir, "result.json"), rawRes, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(f.runDir, "exit.json"), []byte(`{"invocations":[],"failure":null}`), 0o600)
}

func (f *finishingSystemd) ListJobs(context.Context) ([]worker.UnitJob, error) { return nil, nil }

func (f *finishingSystemd) GetUnit(context.Context, string) (worker.Unit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.started {
		return worker.Unit{State: worker.UnitAbsent}, nil
	}
	code := 0
	return worker.Unit{State: worker.UnitInactive, ExitCode: &code}, nil
}

func (f *finishingSystemd) CancelJob(context.Context, int) error   { return nil }
func (f *finishingSystemd) StopUnit(context.Context, string) error { return nil }
