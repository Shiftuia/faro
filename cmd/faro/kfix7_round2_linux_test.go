//go:build linux

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/adapters/systemd"
	"github.com/Shiftuia/faro/contract"
	"github.com/godbus/dbus/v5"
)

const r2FakePodmanProgram = `#!/bin/sh
set -eu
bin=${0%/*}
state=${bin%/*}
printf '%s\n' "$1" >> "$state/podman-calls"
case "$1" in
  ps)
    printf '[]\n';;
  info)
    printf '{"host":{"security":{"rootless":true},"ociRuntime":{"name":"crun"},"cgroupVersion":"v2"}}\n';;
  create)
    [ "${2:-}" = "--name" ]
    printf '%s\n' "$3" > "$state/container"
    for arg do
      case "$arg" in
        faro.run=*) printf '%s\n' "${arg#*=}" > "$state/container-run";;
        FARO_MODEL_PROXY_SOCKET=*) printf '%s\n' "${arg#*=}" > "$state/bridge-socket";;
        --env=FARO_MODEL_PROXY_SOCKET=*) printf '%s\n' "${arg#--env=FARO_MODEL_PROXY_SOCKET=}" > "$state/bridge-socket";;
      esac
    done;;
  start)
    if [ -f "$state/require-bridge" ]; then
      [ -r "$state/bridge-socket" ] && [ -S "$(/bin/cat "$state/bridge-socket")" ] ||
        { echo "fake image entrypoint has no literal model proxy socket" >&2; exit 78; }
    fi
    if [ -f "$state/hold-setup" ]; then
      : > "$state/in-setup"
      i=0
      while [ -f "$state/hold-setup" ] && [ ! -f "$state/stop-all" ] && [ "$i" -lt 500 ]; do
        /bin/sleep 0.02
        i=$((i + 1))
      done
      exit 0
    fi
    : > "$state/running"
    i=0
    while [ -f "$state/running" ] && [ ! -f "$state/stop-all" ] && [ "$i" -lt 500 ]; do
      /bin/sleep 0.02
      i=$((i + 1))
    done;;
  inspect)
    [ -f "$state/container" ] || exit 1
    running=false
    if [ -f "$state/running" ]; then running=true; fi
    printf '[{"Id":"fixture-container-id","State":{"Running":%s,"Pid":4242},"Config":{"Labels":{"faro.run":"%s","faro.instance":"0193a5d0-0001-7000-8000-00000000fa23","faro.deployment":"0193a5d0-0001-7000-8000-00000000fa22"}}}]\n' "$running" "$(/bin/cat "$state/container-run")";;
  container)
    [ "$2" = "exists" ] && [ -f "$state/container" ];;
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
    [ "$1" = "$(/bin/cat "$state/container")" ] && [ "$2" = "claude" ]
    shift 2
    exec "$bin/model-fixture" "$@";;
  rm)
    if [ -f "$state/container" ]; then
      if [ -f "$state/fail-removal" ]; then
        printf 'fail\n' >> "$state/rm-failures"
        echo "fixture removal refused" >&2
        exit 79
      fi
      /bin/rm -f "$state/running" "$state/container" "$state/work-alive" "$state/hold-setup"
    fi;;
  *) exit 125;;
esac
`

const r2FakeModelProgram = `#!/bin/sh
set -eu
bin=${0%/*}
state=${bin%/*}
session=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --session-id|--resume) session="$2"; shift 2;;
    *) shift;;
  esac
done
[ -n "$session" ]
printf '%s\n' "$session" >> "$state/model-turns"
/bin/cat > "$state/model-prompt"
: > "$state/work-alive"
: > "$state/in-turn"
if [ -f "$state/hold-turn" ]; then
  printf '{"type":"system","subtype":"init","session_id":"%s"}\n' "$session"
  exec /bin/sleep 30
fi
result=$(/bin/cat "$state/model-result")
printf '{"type":"result","subtype":"success","is_error":false,"session_id":"%s","total_cost_usd":0.01,"structured_output":%s}\n' "$session" "$result"
/bin/rm -f "$state/work-alive"
`

func installR2Podman(t *testing.T, dir string) {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	round2Must(t, os.MkdirAll(bin, 0o700))
	round2Must(t, os.WriteFile(filepath.Join(bin, "podman"), []byte(r2FakePodmanProgram), 0o700))
	round2Must(t, os.WriteFile(filepath.Join(bin, "model-fixture"), []byte(r2FakeModelProgram), 0o700))
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(dir, "stop-all"), nil, 0o600)
		_ = os.Remove(filepath.Join(dir, "running"))
		_ = os.Remove(filepath.Join(dir, "hold-setup"))
		_ = os.Remove(filepath.Join(dir, "fail-removal"))
	})
	result := round2Example[map[string]any](t, "result.research.done")
	result["status"] = "blocked"
	result["question"] = map[string]any{
		"text": "Which source should be used next?", "default_option": "read-local",
		"options": []map[string]string{{"id": "read-local", "label": "Read the local source"}},
	}
	round2Write(t, filepath.Join(dir, "model-result"), round2JSON(t, result))
}

type r2UserManager struct {
	mu               sync.Mutex
	name, state      string
	result           string
	pid              uint32
	status           int32
	proc             *os.Process
	runDir           string
	exitCode         int
	rmFailuresAtExit int
	exited           chan struct{}
	exitOnce         sync.Once
	fixture          serveFixture
	executable       string
	brokerClient     *http.Client
	t                *testing.T
}

func newR2UserManager(t *testing.T, f serveFixture, executable string) *r2UserManager {
	t.Helper()
	return &r2UserManager{
		exited:       make(chan struct{}),
		fixture:      f,
		executable:   executable,
		brokerClient: round2Client(t, f.path("hostres.sock")),
		t:            t,
	}
}

func (m *r2UserManager) StartTransientUnit(name, mode string, properties []busProperty, aux []busAuxiliary) (dbus.ObjectPath, *dbus.Error) {
	if mode != "fail" || len(aux) != 0 {
		return "/", dbus.MakeFailedError(errors.New("unexpected transient start options"))
	}
	props := make(map[string]dbus.Variant, len(properties))
	for _, p := range properties {
		props[p.Name] = p.Value
	}
	spec, err := fixtureCommand(props)
	if err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	args := spec.Argv
	if len(args) != 7 || filepath.Base(args[0]) != "hostres" ||
		!slices.Equal(args[1:6], []string{"exec", "--", m.executable, "worker", "exec"}) {
		return "/", dbus.MakeFailedError(fmt.Errorf("unexpected launch argv %q", args))
	}
	env := fixtureEnvironment(props)
	if err := confirmFakeGrant(m.t.Context(), m.brokerClient); err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	cgroup := "/user.slice/user-1000.slice/user@1000.service/res.slice/res-work.slice/" + testSlice + "/" + name
	if err := fixtureCgroup(m.fixture.root, cgroup); err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	cmd := exec.CommandContext(m.t.Context(), args[3], args[4:]...)
	cmd.Env = []string{"PATH=" + m.fixture.path("bin")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	logFile, err := os.Create(m.fixture.path("payload.log"))
	if err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	err = cmd.Start()
	_ = logFile.Close()
	if err != nil {
		return "/", dbus.MakeFailedError(err)
	}
	m.mu.Lock()
	m.name = name
	m.state = "active"
	m.pid = uint32(cmd.Process.Pid)
	m.proc = cmd.Process
	m.runDir = args[6]
	m.mu.Unlock()
	go func() {
		waitErr := cmd.Wait()
		code := 0
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		failures := countNonEmptyLines(m.fixture.path("rm-failures"))
		m.mu.Lock()
		m.proc = nil
		m.pid = 0
		m.exitCode = code
		m.rmFailuresAtExit = failures
		if waitErr != nil {
			m.state, m.status, m.result = "failed", int32(code), "exit-code"
		} else {
			m.state, m.status, m.result = "inactive", 0, "success"
		}
		m.mu.Unlock()
		m.exitOnce.Do(func() { close(m.exited) })
	}()
	return testJobPath, nil
}

func (m *r2UserManager) ListJobs() ([]busJob, *dbus.Error) { return nil, nil }

func (m *r2UserManager) GetUnit(name string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != m.name || m.state == "" {
		return "/", dbus.NewError(testBusName+".NoSuchUnit", nil)
	}
	return testUnitPath, nil
}

func (m *r2UserManager) Get(iface, property string) (dbus.Variant, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case iface == testUnit && property == "ActiveState":
		return dbus.MakeVariant(m.state), nil
	case iface == testService && property == "MainPID":
		return dbus.MakeVariant(m.pid), nil
	case iface == testService && property == "Result":
		return dbus.MakeVariant(m.result), nil
	case iface == testService && property == "ExecMainStatus":
		return dbus.MakeVariant(m.status), nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", nil)
}

func (m *r2UserManager) StopUnit(name, _ string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	proc := m.proc
	known := name == m.name
	m.mu.Unlock()
	if !known {
		return "/", dbus.NewError(testBusName+".NoSuchUnit", nil)
	}
	if proc != nil {
		_ = proc.Signal(syscall.SIGTERM)
	}
	return testJobPath, nil
}

func (m *r2UserManager) CancelJob(uint32) *dbus.Error {
	return dbus.NewError(testBusName+".NoSuchJob", nil)
}

func countNonEmptyLines(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return len(strings.Fields(string(raw)))
}

func r2Poll(t *testing.T, name string, probe func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for !probe() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", name)
		case <-ticker.C:
		}
	}
}

// The end of a worker turn is a typed outcome rather than an error tree: every
// combination of {cancelled during setup, cancelled during turn, normal end} x
// {teardown confirmed, teardown failed} must produce the exact exit.json,
// payload exit code and log line, container-close settlement gate, and terminal
// run state through the shipped faro serve and faro worker exec binaries.
// INV-3
func TestKfix7Round2TurnEndMatrix(t *testing.T) {
	type cell struct {
		name           string
		phase          string // "setup", "turn", "normal"
		teardownFailed bool
		wantRunState   contract.StageRunState
		wantTaskState  contract.TaskState
		wantExitCode   int
		wantExecFailed bool
	}
	cases := []cell{
		{
			name: "cancelled-during-setup/teardown-confirmed", phase: "setup", teardownFailed: false,
			wantRunState: contract.StageRunStateStopped, wantTaskState: contract.TaskStateCancelled,
			wantExitCode: 0, wantExecFailed: false,
		},
		{
			name: "cancelled-during-setup/teardown-failed", phase: "setup", teardownFailed: true,
			wantRunState: contract.StageRunStateStopped, wantTaskState: contract.TaskStateCancelled,
			wantExitCode: 1, wantExecFailed: true,
		},
		{
			name: "cancelled-during-turn/teardown-confirmed", phase: "turn", teardownFailed: false,
			wantRunState: contract.StageRunStateStopped, wantTaskState: contract.TaskStateCancelled,
			wantExitCode: 0, wantExecFailed: false,
		},
		{
			name: "cancelled-during-turn/teardown-failed", phase: "turn", teardownFailed: true,
			wantRunState: contract.StageRunStateStopped, wantTaskState: contract.TaskStateCancelled,
			wantExitCode: 1, wantExecFailed: true,
		},
		{
			name: "normal-end/teardown-confirmed", phase: "normal", teardownFailed: false,
			wantRunState: contract.StageRunStateSucceeded, wantTaskState: contract.TaskStateBlocked,
			wantExitCode: 0, wantExecFailed: false,
		},
		{
			name: "normal-end/teardown-failed", phase: "normal", teardownFailed: true,
			wantRunState: contract.StageRunStateSucceeded, wantTaskState: contract.TaskStateBlocked,
			wantExitCode: 1, wantExecFailed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newServeFixture(t)
			bin := buildRound2Faro(t, f.root)
			installR2Podman(t, f.root)
			round2Write(t, f.path("require-bridge"), nil)
			if tc.phase == "setup" {
				round2Write(t, f.path("hold-setup"), nil)
			}
			if tc.phase == "turn" {
				round2Write(t, f.path("hold-turn"), nil)
			}
			if tc.teardownFailed {
				round2Write(t, f.path("fail-removal"), nil)
			}
			startRound2Broker(t, f.path("hostres.sock"))
			manager := newR2UserManager(t, f, bin)
			startCustomBus(t, f.path("bus"), manager)

			f.start(t, bin)
			client := round2Client(t, f.path("api/faro.sock"))
			r2Poll(t, "shipped serve listeners", func() bool {
				status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
				return err == nil && status == http.StatusOK
			})

			spec := round2Example[map[string]any](t, "task-spec.research")
			spec["idempotency_key"] = "kfix7-r2:" + tc.name
			spec["title"] = "Turn end matrix " + tc.name
			status, raw, err := round2Request(t.Context(), client, http.MethodPost, "/v1/tasks", round2JSON(t, spec))
			round2Must(t, err)
			if status != http.StatusCreated {
				t.Fatalf("task intake: HTTP %d %s", status, raw)
			}
			var created struct {
				TaskID contract.UUID `json:"task_id"`
			}
			round2Must(t, json.Unmarshal(raw, &created))

			if tc.phase == "setup" || tc.phase == "turn" {
				marker := f.path("in-setup")
				if tc.phase == "turn" {
					marker = f.path("in-turn")
				}
				r2Poll(t, "payload reaching "+tc.phase, func() bool {
					_, err := os.Stat(marker)
					return err == nil
				})
				cancelReq := contract.CancelRequest{
					Schema:         "faro.task-cancel.v1",
					Reason:         contract.ReasonText("cancel during " + tc.phase),
					IdempotencyKey: contract.IdempotencyKey("kfix7-r2:cancel:" + tc.name),
				}
				status, raw, err = round2Request(t.Context(), client, http.MethodPost, "/v1/tasks/"+string(created.TaskID)+"/cancel", round2JSON(t, cancelReq))
				round2Must(t, err)
				if status != http.StatusOK {
					t.Fatalf("task cancel: HTTP %d %s", status, raw)
				}
			}

			select {
			case <-manager.exited:
			case <-time.After(15 * time.Second):
				t.Fatalf("timed out waiting for payload exit\ndaemon: %s\npayload: %s",
					readOptional(f.path("faro.log")), readOptional(f.path("payload.log")))
			}

			manager.mu.Lock()
			gotExitCode := manager.exitCode
			runDir := manager.runDir
			failuresAtExit := manager.rmFailuresAtExit
			manager.mu.Unlock()

			if gotExitCode != tc.wantExitCode {
				t.Errorf("payload exit code = %d, want %d\npayload.log:\n%s", gotExitCode, tc.wantExitCode, readOptional(f.path("payload.log")))
			}
			payloadLog := readOptional(f.path("payload.log"))
			hasExecFailed := strings.Contains(payloadLog, "worker_exec_failed")
			if hasExecFailed != tc.wantExecFailed {
				t.Errorf("payload.log contains worker_exec_failed = %t, want %t\npayload.log:\n%s", hasExecFailed, tc.wantExecFailed, payloadLog)
			}

			checkExitJSON(t, runDir, tc.phase, tc.teardownFailed)

			if tc.teardownFailed {
				// Confirm the daemon retries container close and does not settle the
				// run while container removal is still failing.
				r2Poll(t, "daemon retry of failed container close", func() bool {
					return countNonEmptyLines(f.path("rm-failures")) > failuresAtExit
				})
				detail := fetchTaskDetail(t, client, created.TaskID)
				if len(detail.StageRuns) > 0 {
					st := detail.StageRuns[0].State
					if st == contract.StageRunStateSucceeded || st == contract.StageRunStateFailed || st == contract.StageRunStateStopped {
						t.Errorf("daemon settled run to %s before container removal succeeded", st)
					}
				}
				_ = os.Remove(f.path("fail-removal"))
				_ = os.Remove(f.path("hold-setup"))
			}

			var detail contract.TaskDetail
			var run contract.StageRunRecord
			r2Poll(t, "terminal settled stage run", func() bool {
				status, raw, err := round2Request(t.Context(), client, http.MethodGet, "/v1/tasks/"+string(created.TaskID), nil)
				if err != nil || status != http.StatusOK {
					return false
				}
				round2Must(t, json.Unmarshal(raw, &detail))
				for _, record := range detail.StageRuns {
					if record.Stage == "execute" && record.Attempt == 1 {
						run = record
						terminal := run.State == contract.StageRunStateSucceeded ||
							run.State == contract.StageRunStateFailed ||
							run.State == contract.StageRunStateStopped
						return terminal && run.Capacity != nil && run.Capacity.Settled
					}
				}
				return false
			})

			if run.State != tc.wantRunState {
				t.Errorf("run terminal state = %s (failure=%v), want %s\ndaemon:\n%s\npayload:\n%s",
					run.State, run.FailureClass, tc.wantRunState, readOptional(f.path("faro.log")), payloadLog)
			}
			if run.FailureClass != nil {
				t.Errorf("run failure_class = %s, want nil", *run.FailureClass)
			}
			if detail.Task.State != tc.wantTaskState {
				t.Errorf("task state = %s, want %s", detail.Task.State, tc.wantTaskState)
			}
		})
	}
}

func checkExitJSON(t *testing.T, runDir, phase string, teardownFailed bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(runDir, "exit.json"))
	if errors.Is(err, os.ErrNotExist) {
		if phase == "normal" {
			t.Errorf("normal end missing exit.json in %s", runDir)
		}
		if phase == "turn" && !teardownFailed {
			t.Errorf("cancelled turn with confirmed teardown missing exit.json in %s", runDir)
		}
		return
	}
	round2Must(t, err)
	var exit struct {
		Interrupted bool                                       `json:"interrupted"`
		Failure     *contract.EventPayloadStageRunEndedFailure `json:"failure"`
		Invocations []contract.Invocation                      `json:"invocations"`
	}
	round2Must(t, json.Unmarshal(raw, &exit))
	if exit.Failure != nil {
		t.Errorf("exit.json carries unexpected failure %+v for phase=%s teardownFailed=%t", exit.Failure, phase, teardownFailed)
	}
	switch phase {
	case "setup":
		if !exit.Interrupted {
			t.Errorf("exit.json during setup cancel has interrupted=false, want true")
		}
		if len(exit.Invocations) != 0 {
			t.Errorf("exit.json during setup cancel has %d invocations, want 0", len(exit.Invocations))
		}
	case "turn":
		if !exit.Interrupted {
			t.Errorf("exit.json during turn cancel has interrupted=false, want true")
		}
		if !teardownFailed && len(exit.Invocations) != 1 {
			t.Errorf("exit.json during turn cancel with confirmed teardown has %d invocations, want 1", len(exit.Invocations))
		}
	case "normal":
		if exit.Interrupted {
			t.Errorf("normal end exit.json has interrupted=true, want false")
		}
		if len(exit.Invocations) != 1 {
			t.Errorf("normal end exit.json has %d invocations, want 1", len(exit.Invocations))
		}
		if _, err := os.Stat(filepath.Join(runDir, "result.json")); err != nil {
			t.Errorf("normal end missing result.json: %v", err)
		}
	}
}

func fetchTaskDetail(t *testing.T, client *http.Client, taskID contract.UUID) contract.TaskDetail {
	t.Helper()
	status, raw, err := round2Request(t.Context(), client, http.MethodGet, "/v1/tasks/"+string(taskID), nil)
	round2Must(t, err)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/tasks/%s: HTTP %d %s", taskID, status, raw)
	}
	var detail contract.TaskDetail
	round2Must(t, json.Unmarshal(raw, &detail))
	return detail
}

// Retrying against a wedged D-Bus session bus must close the underlying private
// socket when the deadline fires so goroutines and open file descriptors do not
// grow across retries.
// INV-3
func TestKfix7Round2SystemdHandshakeNoResourceLeak(t *testing.T) {
	for _, mode := range []struct {
		name         string
		completeSASL bool
	}{
		{name: "wedged-during-auth", completeSASL: false},
		{name: "wedged-during-hello", completeSASL: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			socket := filepath.Join(round2ShortDir(t), "wedged-bus")
			bus := startWedgedHandshakeBus(t, socket, mode.completeSASL)
			defer bus.close()

			t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
			port := systemd.New(nil, 40*time.Millisecond)

			callOnce := func() {
				ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancel()
				if _, err := port.ListJobs(ctx); err == nil {
					t.Fatal("ListJobs succeeded against a wedged bus")
				}
			}

			// Warm up once so any one-time runtime goroutines are already created.
			callOnce()
			waitForWedgedDrain(bus, 1, 200*time.Millisecond)
			baseGoroutines := runtime.NumGoroutine()
			baseFDs := countSelfFDs(t)

			const retries = 20
			for range retries {
				callOnce()
			}
			// Give just-unblocked goroutines and peer EOF readers a brief moment to exit.
			waitForWedgedDrain(bus, 1+retries, time.Second)

			accepted := bus.accepted.Load()
			closed := bus.closed.Load()
			afterGoroutines := runtime.NumGoroutine()
			afterFDs := countSelfFDs(t)

			if accepted < retries {
				t.Fatalf("wedged bus only observed %d connections across %d retries", accepted, retries)
			}
			if mode.completeSASL && bus.reachedHello.Load() < retries {
				t.Fatalf("wedged bus only reached Hello %d times across %d retries", bus.reachedHello.Load(), retries)
			}
			if closed < accepted {
				t.Errorf("wedged bus saw %d accepted connections but only %d closed by client (client sockets leaked)", accepted, closed)
			}
			if growth := afterGoroutines - baseGoroutines; growth > 8 {
				t.Errorf("goroutines grew by %d across %d wedged D-Bus retries (before=%d after=%d)", growth, retries, baseGoroutines, afterGoroutines)
			}
			if growth := afterFDs - baseFDs; growth > 6 {
				t.Errorf("open FDs grew by %d across %d wedged D-Bus retries (before=%d after=%d)", growth, retries, baseFDs, afterFDs)
			}
		})
	}
}

type wedgedHandshakeBus struct {
	ln           net.Listener
	accepted     atomic.Int64
	reachedHello atomic.Int64
	closed       atomic.Int64
	once         sync.Once
	mu           sync.Mutex
	conns        []net.Conn
}

func startWedgedHandshakeBus(t *testing.T, socket string, completeSASL bool) *wedgedHandshakeBus {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	round2Must(t, err)
	b := &wedgedHandshakeBus{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b.accepted.Add(1)
			b.mu.Lock()
			b.conns = append(b.conns, c)
			b.mu.Unlock()
			go func(conn net.Conn) {
				defer func() {
					_ = conn.Close()
					b.closed.Add(1)
				}()
				if completeSASL {
					r := bufio.NewReader(conn)
					// Consume the leading NUL byte of the D-Bus SASL stream.
					if _, err := r.ReadByte(); err != nil {
						return
					}
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						cmd := strings.TrimSpace(line)
						switch {
						case cmd == "AUTH":
							if _, err := conn.Write([]byte("REJECTED EXTERNAL\r\n")); err != nil {
								return
							}
						case strings.HasPrefix(cmd, "AUTH EXTERNAL"):
							if _, err := conn.Write([]byte("OK 0123456789abcdef0123456789abcdef\r\n")); err != nil {
								return
							}
						case strings.HasPrefix(cmd, "NEGOTIATE_UNIX_FD"):
							if _, err := conn.Write([]byte("ERROR\r\n")); err != nil {
								return
							}
						case cmd == "BEGIN":
							// SASL complete: now stall during D-Bus Hello until client closes.
							b.reachedHello.Add(1)
							buf := make([]byte, 256)
							for {
								if _, err := r.Read(buf); err != nil {
									return
								}
							}
						}
					}
				}
				buf := make([]byte, 256)
				for {
					if _, err := conn.Read(buf); err != nil {
						return
					}
				}
			}(c)
		}
	}()
	t.Cleanup(b.close)
	return b
}

func (b *wedgedHandshakeBus) close() {
	b.once.Do(func() {
		_ = b.ln.Close()
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, c := range b.conns {
			_ = c.Close()
		}
	})
}

func waitForWedgedDrain(bus *wedgedHandshakeBus, wantClosed int64, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if bus.closed.Load() >= wantClosed {
			time.Sleep(25 * time.Millisecond) //nolint:forbidigo // real goroutines and FDs need real time to exit
			return
		}
		time.Sleep(15 * time.Millisecond) //nolint:forbidigo // polls a real socket peer within a real-time limit
	}
}

func countSelfFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	round2Must(t, err)
	return len(entries)
}

// Prepare must load only the job's own role at the job's pinned commit (so a
// newer unrelated role added in config.toml and the daemon's startup commit
// does not break an older pending job), and must validate the stage lookup
// before writing any skill files into the workspace.
// INV-3
func TestKfix7Round2InstructionsRoleIsolationAndOrdering(t *testing.T) {
	t.Run("pending-job-loads-only-its-own-role", func(t *testing.T) {
		t.Parallel()
		f := newServeFixture(t)
		skills := f.path("skills")
		const roleTextA = "Research role instructions at commit A before reviewer role existed."
		const roleTextB = "Research role instructions at commit B alongside new reviewer role."
		commitA := commitFlatSkills(t, skills, roleTextA, "commitA")
		round2Git(t, skills, "branch", "-f", "selected", commitA)

		// Seed a pending first-attempt start_job for role research at commit A using
		// the initial config (which has only research).
		taskID := seedPendingResearchJob(t, f, commitA, nil)

		// Now advance the agent-skills repo to commit B adding a brand-new role
		// "reviewer" (absent at commit A) and add [roles.reviewer] to faro.toml.
		round2Write(t, filepath.Join(skills, "roles", "reviewer", "role.yaml"), []byte(
			"version: \"1\"\nid: reviewer\nstatus: active\ndescription: \"New role added at commit B.\"\ninstructions:\n  - instructions.md\nskills: []\n",
		))
		round2Write(t, filepath.Join(skills, "roles", "reviewer", "instructions.md"), []byte("Reviewer role at commit B.\n"))
		commitB := commitFlatSkills(t, skills, roleTextB, "commitB")
		round2Git(t, skills, "branch", "-f", "selected", commitB)

		cfgRaw := string(round2Read(t, f.configPath))
		cfgRaw += "\n[roles.reviewer]\npermission_ceiling = [\"ro\"]\nwork_types = [\"research\"]\n"
		round2Write(t, f.configPath, []byte(cfgRaw))

		bin := buildRound2Faro(t, f.root)
		installRound2Podman(t, f.root)
		round2Write(t, f.path("require-bridge"), nil)
		startRound2Broker(t, f.path("hostres.sock"))
		manager := &fakeUserManager{}
		manager.start = f.launchUnit(t, manager, bin)
		startFixtureBus(t, f.path("bus"), manager)

		f.start(t, bin)
		client := round2Client(t, f.path("api/faro.sock"))
		r2Poll(t, "shipped serve listeners", func() bool {
			status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
			return err == nil && status == http.StatusOK
		})

		run := waitForFirstExecuteRun(t, client, taskID)
		if run.State != contract.StageRunStateSucceeded {
			t.Fatalf("pending job at commit A failed after unrelated reviewer role was added at commit B: state=%s failure=%v\ndaemon: %s\npayload: %s",
				run.State, run.FailureClass, readOptional(f.path("faro.log")), readOptional(f.path("payload.log")))
		}
		if run.AgentSkillsCommit == nil || string(*run.AgentSkillsCommit) != commitA {
			t.Fatalf("run agent_skills_commit = %v, want commit A (%s)", run.AgentSkillsCommit, commitA)
		}
		prompt := round2Read(t, f.path("model-prompt"))
		text := string(prompt)
		if !strings.Contains(text, roleTextA) || strings.Contains(text, roleTextB) {
			t.Errorf("Prepare loaded wrong role instructions:\n%s", text)
		}
		if run.PromptSHA256 == nil || string(*run.PromptSHA256) != fmt.Sprintf("%x", sha256.Sum256(prompt)) {
			t.Error("prompt_sha256 does not match delivered prompt")
		}
	})

	t.Run("unknown-stage-checks-lookup-before-skill-install", func(t *testing.T) {
		t.Parallel()
		f := newServeFixture(t)
		skills := f.path("skills")
		pin := commitFlatSkills(t, skills, testRoleText, "stage-order")
		round2Git(t, skills, "branch", "-f", "selected", pin)

		taskID := seedPendingResearchJob(t, f, pin, func(job *contract.Job) {
			job.Spec.Agent.WorkType.Version = 99
		})

		bin := buildRound2Faro(t, f.root)
		installRound2Podman(t, f.root)
		round2Write(t, f.path("require-bridge"), nil)
		startRound2Broker(t, f.path("hostres.sock"))
		manager := &fakeUserManager{}
		manager.start = f.launchUnit(t, manager, bin)
		startFixtureBus(t, f.path("bus"), manager)

		f.start(t, bin)
		client := round2Client(t, f.path("api/faro.sock"))
		r2Poll(t, "shipped serve listeners", func() bool {
			status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
			return err == nil && status == http.StatusOK
		})

		run := waitForFirstExecuteRun(t, client, taskID)
		if run.State != contract.StageRunStateFailed || run.FailureClass == nil || *run.FailureClass != contract.FailureClassSpawnError {
			t.Fatalf("unknown stage tuple must fail Prepare with spawn_error, got state=%s failure=%v", run.State, run.FailureClass)
		}
		workspace := f.path("ws/" + strings.ReplaceAll(string(run.ID), "-", ""))
		if _, err := os.Lstat(filepath.Join(workspace, ".claude")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Prepare installed skills into %s/.claude before stage lookup rejected unknown stage tuple: err=%v", workspace, err)
		}
		runDir := f.path("runs/runs/" + strings.ReplaceAll(string(run.ID), "-", ""))
		if _, err := os.Lstat(filepath.Join(runDir, "cli", "skills")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Prepare installed skills into %s/cli/skills before stage lookup rejected unknown stage tuple: err=%v", runDir, err)
		}
	})
}
