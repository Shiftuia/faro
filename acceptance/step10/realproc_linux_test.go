//go:build realproc

package step10_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
)

type probeReport struct {
	Subtype         string
	UID             int
	PID1            string
	Visible         []string
	Interfaces      []string
	HostNetwork     bool   `json:"host_network"`
	WorkspaceRO     bool   `json:"workspace_ro"`
	RootfsRO        bool   `json:"rootfs_ro"`
	CapEff          string `json:"cap_eff"`
	NoNewPrivileges string `json:"no_new_privileges"`
	Tmpfs           bool
	Tmpdir          string
	Gotmpdir        string
}

type liveRun struct {
	fixture   *liveFixture
	task, run contract.UUID
	unitCG    string
	leaseCG   string
	report    probeReport
}

// AC-8. The production daemon launches a confined probe in the broker's lease.
func TestRealprocContainerLeaseAndIsolation(t *testing.T) {
	live := launchProbe(t, "isolation")
	probe := live.report
	if probe.PID1 != "tini" || probe.UID == 0 || probe.UID != os.Getuid() {
		t.Errorf("container process identity uid=%d pid1=%q", probe.UID, probe.PID1)
	}
	caps, err := strconv.ParseUint(probe.CapEff, 16, 64)
	if err != nil || caps != 0 || probe.NoNewPrivileges != "1" {
		t.Errorf("unexpected effective capabilities or privilege policy: %q / %q", probe.CapEff, probe.NoNewPrivileges)
	}
	// Podman's default rootless network adds an interface beside the container's own loopback, which is not the
	// host's.
	if len(probe.Visible) != 0 || !slices.Contains(probe.Interfaces, "lo") || len(probe.Interfaces) < 2 || probe.HostNetwork {
		t.Errorf("host visibility %q, network interfaces %q, host loopback %v", probe.Visible, probe.Interfaces, probe.HostNetwork)
	}
	if !probe.WorkspaceRO || !probe.RootfsRO || !probe.Tmpfs || probe.Tmpdir != "/tmp" || probe.Gotmpdir != "/tmp" {
		t.Errorf("unexpected mount and temp behavior: %+v", probe)
	}
	live.cancel(t)
	live.settled(t, contract.StageRunStateStopped)
	live.awaitContainerRemoved(t)
}

// AC-9. The stop crosses the real systemd, tini and broker boundaries.
func TestRealprocContainerStopsWithinFiveSeconds(t *testing.T) {
	live := launchProbe(t, "stop")
	if live.report.PID1 != "tini" {
		t.Fatalf("stop probe PID 1 is %q, want tini", live.report.PID1)
	}
	// The five seconds are the behaviour under test (AC-9), so this wait alone
	// keeps a real-time bound.
	began := time.Now()
	live.cancel(t)
	live.awaitNoContainerProcesses(t, 5*time.Second-time.Since(began))
	if elapsed := time.Since(began); elapsed >= 5*time.Second {
		t.Errorf("container stopped after %s, want less than 5s", elapsed)
	}
	live.settled(t, contract.StageRunStateStopped)
	live.awaitContainerRemoved(t)
}

// AC-10. Real kernel OOM evidence precedes a terminal and settled Faro run.
func TestRealprocOOMSettlesWithoutSwap(t *testing.T) {
	live := launchProbe(t, "oom")
	swap := readCgroup(t, live.leaseCG, "memory.swap.max")
	if !live.fixture.swapCap && swap != "0" {
		t.Skip("the pre-v0.8 lease allows swap; withhold memory pressure")
	}
	if swap != "0" || readCgroup(t, live.leaseCG, "memory.swap.current") != "0" {
		t.Fatalf("expected zero lease swap before pressure, max=%q", swap)
	}
	if max := readCgroup(t, live.leaseCG, "memory.max"); max != "805306368" {
		t.Fatalf("expected the 768 MiB test lease before arming pressure, got %q", max)
	}
	before := memoryCounter(t, live.leaseCG, "oom_kill")
	must(t, os.WriteFile(filepath.Join(live.fixture.root, "runs", "runs", strings.TrimPrefix(runName(live.run), "faro-"), "cli", "start-oom"), nil, 0600))
	live.awaitOOM(t, before)
	record := live.settled(t, contract.StageRunStateFailed)
	live.cancel(t)
	if record.Result != nil {
		t.Errorf("OOM run retained a success result: %+v", record)
	}
	live.awaitNoContainerProcesses(t, livewait.Bound(t))
	live.awaitContainerRemoved(t)
}

// AC-1. Read from inside each live container's cgroup namespace. The parent
// slice remains the independent source of the expected byte count.
func TestRealprocAgentContainersSeeTheirLeaseMemoryMax(t *testing.T) {
	for _, workType := range []string{"agent.run", "dev.repo"} {
		t.Run(workType, func(t *testing.T) {
			live := launchWorkTypeProbe(t, "memory", workType)
			want := readCgroup(t, live.leaseCG, "memory.max")
			got := commandOutput(t, "podman", "exec", runName(live.run), "/bin/sh", "-c",
				`read -r limit < /sys/fs/cgroup/memory.max && echo "$limit"`)
			if got != want {
				t.Errorf("%s container memory.max = %q, lease slice has %q bytes", workType, got, want)
			}
			live.cancel(t)
			live.settled(t, contract.StageRunStateStopped)
			live.awaitContainerRemoved(t)
		})
	}
}

func launchProbe(t *testing.T, mode string) liveRun {
	t.Helper()
	return launchWorkTypeProbe(t, mode, "research")
}

func launchWorkTypeProbe(t *testing.T, mode, workType string) liveRun {
	t.Helper()
	f := newLiveFixture(t, mode, workType)
	spec := example[map[string]any](t, "task-spec.research")
	spec["work_type"] = workType
	spec["idempotency_key"] = "step10:" + mode
	stage := contract.Key("execute")
	switch workType {
	case "agent.run":
		spec["repos"], spec["result_schema"] = []any{}, agentRunSchema()
		spec["workdir"] = filepath.Join(f.root, "client", "episode")
	case "dev.repo":
		spec["tier"], stage = "M", "design"
	}
	var reply struct {
		TaskID contract.UUID `json:"task_id"`
	}
	f.request(t, http.MethodPost, "/v1/tasks", spec, http.StatusCreated, &reply)
	if reply.TaskID == "" {
		t.Fatal("daemon accepted the probe without returning a task id")
	}
	live := liveRun{fixture: f, task: reply.TaskID}
	t.Cleanup(func() { live.cleanup(t) })
	livewait.Until(t, "a running probe with a held broker reservation", func() bool {
		detail := live.detail(t)
		for _, run := range detail.StageRuns {
			if run.Stage == stage && run.State == contract.StageRunStateFailed {
				t.Fatalf("production daemon failed the probe: class=%s", optional(run.FailureClass))
			}
			if run.Stage == stage && run.State == contract.StageRunStateRunning &&
				run.Capacity != nil && run.Capacity.Status == contract.BrokerStatusHeld {
				live.run = run.ID
				return live.readReport(t)
			}
		}
		return false
	})
	live.observePlacement(t)
	return live
}

func (l *liveRun) readReport(t *testing.T) bool {
	t.Helper()
	path := filepath.Join(l.fixture.root, "runs", "runs", strings.TrimPrefix(runName(l.run), "faro-"), "inv-1.stdout")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	must(t, err)
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		var got probeReport
		if json.Unmarshal(line, &got) == nil && got.Subtype == "step10_probe" {
			l.report = got
			return true
		}
	}
	return false
}

func (l *liveRun) observePlacement(t *testing.T) {
	t.Helper()
	unit := "faro-R" + strings.TrimPrefix(runName(l.run), "faro-") + ".service"
	l.unitCG = commandOutput(t, "systemctl", "--user", "show", "--property=ControlGroup", "--value", unit)
	if !strings.HasPrefix(l.unitCG, "/") || !strings.HasSuffix(l.unitCG, "/"+unit) {
		t.Fatalf("could not verify Faro's service cgroup: %q", l.unitCG)
	}
	l.leaseCG = filepath.Dir(l.unitCG)
	if !strings.HasSuffix(l.leaseCG, ".slice") || readCgroup(t, l.leaseCG, "memory.max") == "max" {
		t.Fatalf("Faro unit is outside a bounded lease slice: %q", l.unitCG)
	}
	var inspected []struct {
		State         struct{ Pid int }
		ConmonPidFile string
	}
	raw := commandOutput(t, "podman", "inspect", "--format", "json", runName(l.run))
	must(t, json.Unmarshal([]byte(raw), &inspected))
	if len(inspected) != 1 || inspected[0].State.Pid <= 0 || inspected[0].ConmonPidFile == "" {
		t.Fatal("expected one live container with recorded init and monitor PIDs")
	}
	conmon, err := strconv.Atoi(strings.TrimSpace(string(read(t, inspected[0].ConmonPidFile))))
	must(t, err)
	pids := strings.Fields(commandOutput(t, "podman", "top", runName(l.run), "hpid"))
	if len(pids) < 3 || conmon <= 0 {
		t.Fatalf("expected at least tini and the probe in the container, monitor PID %d, top %q", conmon, pids)
	}
	for _, text := range append(pids[1:], strconv.Itoa(inspected[0].State.Pid), strconv.Itoa(conmon)) {
		pid, err := strconv.Atoi(text)
		must(t, err)
		if got := cgroupOf(t, pid); got != l.unitCG {
			t.Fatalf("process %d in %q, expected the lease's Faro unit %q", pid, got, l.unitCG)
		}
	}
}

func cgroupOf(t *testing.T, pid int) string {
	t.Helper()
	path := fmt.Sprintf("/proc/%d/cgroup", pid)
	for line := range strings.SplitSeq(string(read(t, path)), "\n") {
		if group, ok := strings.CutPrefix(line, "0::"); ok {
			return group
		}
	}
	t.Fatalf("PID %d has no cgroup v2 membership", pid)
	return ""
}

func readCgroup(t *testing.T, cg, name string) string {
	t.Helper()
	return strings.TrimSpace(string(read(t, filepath.Join("/sys/fs/cgroup", cg, name))))
}

func memoryCounter(t *testing.T, cg, name string) int {
	t.Helper()
	counter, err := parseMemoryCounter(readCgroup(t, cg, "memory.events"), name)
	must(t, err)
	return counter
}

func parseMemoryCounter(raw, name string) (int, error) {
	for line := range strings.SplitSeq(raw, "\n") {
		key, value, _ := strings.Cut(line, " ")
		if key == name {
			return strconv.Atoi(value)
		}
	}
	return 0, fmt.Errorf("missing kernel memory counter %s", name)
}

func (l liveRun) awaitOOM(t *testing.T, before int) {
	t.Helper()
	livewait.Until(t, "a new lease cgroup OOM kill", func() bool {
		path := filepath.Join("/sys/fs/cgroup", l.leaseCG)
		raw, err := os.ReadFile(filepath.Join(path, "memory.events"))
		if errors.Is(err, os.ErrNotExist) {
			t.Fatal("lease disappeared before the test saw an OOM kill")
		}
		must(t, err)
		counter, err := parseMemoryCounter(string(raw), "oom_kill")
		must(t, err)
		swap, err := os.ReadFile(filepath.Join(path, "memory.swap.current"))
		if err == nil && strings.TrimSpace(string(swap)) != "0" {
			t.Errorf("lease used swap during OOM: %s", bytes.TrimSpace(swap))
		} else if err != nil && (counter <= before || !errors.Is(err, os.ErrNotExist)) {
			must(t, err)
		}
		return counter > before
	})
}

func (l liveRun) awaitNoContainerProcesses(t *testing.T, within time.Duration) {
	t.Helper()
	empty := livewait.Poll(t.Context(), within, func() bool {
		raw, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", l.unitCG, "cgroup.events"))
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		must(t, err)
		return slices.Contains(strings.Split(string(raw), "\n"), "populated 0")
	})
	if !empty {
		t.Fatalf("did not observe an empty or removed lease unit within %s", within)
	}
}

func (l liveRun) awaitContainerRemoved(t *testing.T) {
	t.Helper()
	livewait.Until(t, "removal of the stopped container record", func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), livewait.Bound(t))
		defer cancel()
		err := exec.CommandContext(ctx, "podman", "container", "exists", runName(l.run)).Run()
		if err == nil {
			return false
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return true
		}
		t.Fatalf("check container record: %v", err)
		return false
	})
}

func (l liveRun) settled(t *testing.T, state contract.StageRunState) contract.StageRunRecord {
	t.Helper()
	var record contract.StageRunRecord
	livewait.Until(t, "a terminal run with settled capacity", func() bool {
		l.fixture.request(t, http.MethodGet, "/v1/stage-runs/"+string(l.run), nil, http.StatusOK, &record)
		return record.State == state && record.Capacity != nil && record.Capacity.Settled &&
			record.Capacity.Status != contract.BrokerStatusHeld && record.EndedAt != nil
	})
	return record
}

func (l liveRun) cancel(t *testing.T) {
	t.Helper()
	var response json.RawMessage
	l.fixture.request(t, http.MethodPost, "/v1/tasks/"+string(l.task)+"/cancel", cancelRequest(l.task), http.StatusOK, &response)
}

func cancelRequest(id contract.UUID) contract.CancelRequest {
	return contract.CancelRequest{Schema: "faro.task-cancel.v1", IdempotencyKey: contract.IdempotencyKey("step10-stop:" + string(id)), Reason: "Stop synthetic realproc probe"}
}

func (l liveRun) detail(t *testing.T) contract.TaskDetail {
	t.Helper()
	var detail contract.TaskDetail
	l.fixture.request(t, http.MethodGet, "/v1/tasks/"+string(l.task), nil, http.StatusOK, &detail)
	return detail
}

func commandOutput(t *testing.T, binary string, args ...string) string {
	t.Helper()
	raw, err := exec.CommandContext(livewait.Context(t), binary, args...).Output()
	if err != nil {
		t.Fatalf("%s %s: %v", binary, args[0], err)
	}
	return strings.TrimSpace(string(raw))
}

func (l liveRun) cleanup(t *testing.T) {
	ctx, cancel := livewait.Detached(t)
	defer cancel()
	res, err := l.fixture.exchange(ctx, http.MethodPost, "/v1/tasks/"+string(l.task)+"/cancel", cancelRequest(l.task))
	if err == nil {
		_ = res.Body.Close()
	}
	res, err = l.fixture.exchange(ctx, http.MethodGet, "/v1/tasks/"+string(l.task), nil)
	if err != nil {
		l.removeProbeContainer(ctx, l.run)
		return
	}
	defer func() { _ = res.Body.Close() }()
	var detail contract.TaskDetail
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&detail); err != nil {
		l.removeProbeContainer(ctx, l.run)
		return
	}
	for _, run := range detail.StageRuns {
		l.removeProbeContainer(ctx, run.ID)
	}
}

func (l liveRun) removeProbeContainer(ctx context.Context, run contract.UUID) {
	if run == "" {
		return
	}
	// Cleanup is scoped to run IDs returned for this disposable task.
	_ = exec.CommandContext(ctx, "podman", "rm", "-f", "--ignore", runName(run)).Run()
}

func (f *liveFixture) request(t *testing.T, method, path string, body any, status int, out any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), livewait.Bound(t))
	defer cancel()
	res, err := f.exchange(ctx, method, path, body)
	must(t, err)
	defer func() { must(t, res.Body.Close()) }()
	if res.StatusCode != status {
		t.Fatalf("%s %s returned HTTP %d, expected %d", method, path, res.StatusCode, status)
	}
	must(t, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out))
}
