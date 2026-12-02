//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/godbus/dbus/v5"
)

const (
	testManager                     = "org.freedesktop.systemd1.Manager"
	testService                     = "org.freedesktop.systemd1.Service"
	testUnit                        = "org.freedesktop.systemd1.Unit"
	testBusName                     = "org.freedesktop.systemd1"
	testManagerPath dbus.ObjectPath = "/org/freedesktop/systemd1"
	testJobPath     dbus.ObjectPath = "/org/freedesktop/systemd1/job/1"
	testUnitPath    dbus.ObjectPath = "/org/freedesktop/systemd1/unit/fixture"
	testSlice                       = "res-work-L0193a5d000017000800000000000fa21.slice"
	testImage                       = "localhost/faro-fixture@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

type busProperty struct {
	Name  string
	Value dbus.Variant
}

type busAuxiliary struct {
	Name  string
	Props []busProperty
}

type busJob struct {
	ID                uint32
	Unit, Kind, State string
	Path, Target      dbus.ObjectPath
}

type busCommand struct {
	Path          string
	Argv          []string
	IgnoreFailure bool
}

type fakeUserManager struct {
	mu                           sync.Mutex
	name, collect, state, result string
	pid                          uint32
	status                       int32
	holdList                     <-chan struct{}
	jobs                         []busJob
	stopped                      []string
	cancelled                    []uint32
	start                        func(string, map[string]dbus.Variant) *dbus.Error
}

func (m *fakeUserManager) StartTransientUnit(name, mode string, properties []busProperty, aux []busAuxiliary) (dbus.ObjectPath, *dbus.Error) {
	if mode != "fail" || len(aux) != 0 {
		return "/", dbus.MakeFailedError(errors.New("unexpected transient start options"))
	}
	props := make(map[string]dbus.Variant, len(properties))
	for _, p := range properties {
		props[p.Name] = p.Value
	}
	m.mu.Lock()
	m.name = name
	m.collect, _ = props["CollectMode"].Value().(string)
	m.mu.Unlock()
	if m.start != nil {
		if err := m.start(name, props); err != nil {
			return "/", err
		}
	}
	return testJobPath, nil
}

func (m *fakeUserManager) ListJobs() ([]busJob, *dbus.Error) {
	m.mu.Lock()
	hold := m.holdList
	jobs := slices.Clone(m.jobs)
	m.mu.Unlock()
	if hold != nil {
		<-hold
	}
	return jobs, nil
}

func (m *fakeUserManager) GetUnit(name string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != m.name || m.state == "" || (m.state == "failed" && m.collect == "inactive-or-failed") {
		return "/", dbus.NewError(testBusName+".NoSuchUnit", nil)
	}
	return testUnitPath, nil
}

func (m *fakeUserManager) Get(iface, property string) (dbus.Variant, *dbus.Error) {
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

func (m *fakeUserManager) StopUnit(name, mode string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = append(m.stopped, name, mode)
	if name != m.name {
		return "/", dbus.NewError(testBusName+".NoSuchUnit", nil)
	}
	return testJobPath, nil
}

func (m *fakeUserManager) CancelJob(id uint32) *dbus.Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancelled = append(m.cancelled, id)
	return dbus.NewError(testBusName+".NoSuchJob", nil)
}

func startFixtureBus(t *testing.T, socket string, manager *fakeUserManager) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	busAddress := "unix:path=" + socket
	config := filepath.Join(filepath.Dir(socket), "private-bus.conf")
	round2Write(t, config, []byte(`<busconfig>
	  <type>session</type><apparmor mode="disabled"/><auth>EXTERNAL</auth>
	  <listen>unix:tmpdir=/tmp</listen>
	  <policy context="default">
	    <allow send_destination="*"/><allow receive_sender="*"/><allow own="*"/>
	  </policy>
	</busconfig>`))
	cmd := exec.CommandContext(ctx, "dbus-daemon", "--config-file="+config, "--nofork", "--address="+busAddress, "--print-address=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	round2Must(t, err)
	round2Must(t, cmd.Start())
	var closeOnce sync.Once
	stop := func() {
		closeOnce.Do(func() {
			cancel()
			_ = cmd.Wait()
		})
	}
	t.Cleanup(stop)
	if _, err = bufio.NewReader(stdout).ReadString('\n'); err != nil {
		stop()
		t.Fatalf("private dbus-daemon: %v %s", err, stderr.String())
	}
	conn, err := dbus.Connect(busAddress)
	round2Must(t, err)
	t.Cleanup(func() { round2Must(t, conn.Close()) })
	round2Must(t, conn.Export(manager, testManagerPath, testManager))
	round2Must(t, conn.Export(manager, testUnitPath, "org.freedesktop.DBus.Properties"))
	reply, err := conn.RequestName(testBusName, dbus.NameFlagDoNotQueue)
	round2Must(t, err)
	if reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("fake user manager did not own the private bus name: %v", reply)
	}
	return stop
}

func fixtureCommand(props map[string]dbus.Variant) (busCommand, error) {
	v := props["ExecStart"]
	if v.Signature().String() != "a(sasb)" {
		return busCommand{}, errors.New("ExecStart must have signature a(sasb)")
	}
	var commands []busCommand
	if err := dbus.Store([]any{v.Value()}, &commands); err != nil {
		return busCommand{}, err
	}
	if len(commands) != 1 || len(commands[0].Argv) == 0 || commands[0].Path != commands[0].Argv[0] || commands[0].IgnoreFailure {
		return busCommand{}, errors.New("ExecStart must contain exactly one non-ignored command")
	}
	return commands[0], nil
}

func fixtureEnvironment(props map[string]dbus.Variant) map[string]string {
	env := map[string]string{}
	entries, _ := props["Environment"].Value().([]string)
	for _, entry := range entries {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	return env
}

func TestStep10bSystemdBusLifecycle(t *testing.T) {
	t.Run("properties-terminal-and-stop", testBusTerminal)
	t.Run("configured-timeout", testBusTimeout)
	t.Run("reconnect", testBusReconnect)
}

// fixtureSystemd composes the shipped adapter with timeouts.systemd_s; only a
// test of that timeout passes a short one.
func fixtureSystemd(t *testing.T, socket string, systemdS int) worker.Systemd {
	t.Helper()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
	t.Setenv(agentImageEnv, testImage)
	cfg := contract.Config{Broker: contract.ConfigBrokerHostres}
	cfg.Server.DataDir = contract.AbsPath(t.TempDir())
	cfg.Timeouts.SystemdS = systemdS
	port, _, err := hostPorts(cfg)
	round2Must(t, err)
	return port
}

func testBusTerminal(t *testing.T) {
	socket := filepath.Join(round2ShortDir(t), "bus")
	const unit = "faro-R0193a5d000017000800000000000fa22.service"
	const launcher = "/fixture/hostres"
	var slice = testSlice
	argv := []string{launcher, "exec", "--", "/fixture/faro", "worker", "exec", "/fixture/run"}
	props := make(chan map[string]dbus.Variant, 1)
	manager := &fakeUserManager{
		state: "failed", result: "timeout", status: 69,
		jobs:  []busJob{{1, unit, "start", "waiting", testJobPath, testUnitPath}},
		start: func(_ string, p map[string]dbus.Variant) *dbus.Error { props <- p; return nil },
	}
	startFixtureBus(t, socket, manager)
	port := fixtureSystemd(t, socket, int(liveWait(t)/time.Second))
	ctx := liveContext(t)
	round2Must(t, port.StartTransientUnit(ctx, worker.UnitSpec{
		Name: unit, Launch: broker.Launch{Argv: argv, Slice: &slice, Env: map[string]string{
			"HOSTRES_SLICE": slice, agentImageEnv: testImage + "-override",
		}},
		RuntimeMax: 7 * time.Second, StopGrace: 2 * time.Second,
	}))
	p := <-props
	cmd, err := fixtureCommand(p)
	if err != nil || !slices.Equal(cmd.Argv, argv) {
		t.Errorf("wrong ExecStart: %+v, %v", cmd, err)
	}
	for key, want := range map[string]any{"Slice": slice, "RuntimeMaxUSec": uint64(7_000_000), "TimeoutStopUSec": uint64(2_000_000)} {
		if got := p[key].Value(); got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	env := fixtureEnvironment(p)
	if env["HOSTRES_SLICE"] != slice || env[agentImageEnv] != testImage+"-override" ||
		env["FARO_MODEL_PROXY_SOCKET"] != "" || env[daemonInstanceEnv] == "" || env[deploymentIDEnv] == "" {
		t.Error("unit environment is missing trusted settings or did not honor the launch override")
	}
	observed, err := port.GetUnit(ctx, unit)
	round2Must(t, err)
	if observed.State != worker.UnitFailed || observed.ExitCode == nil || *observed.ExitCode != 69 {
		t.Errorf("CollectMode %v lost failed launcher evidence: %+v", p["CollectMode"].Value(), observed)
	}
	// A second unit observation isolates the Result decoder from the collection mode.
	manager.mu.Lock()
	manager.collect = "inactive"
	manager.mu.Unlock()
	observed, err = port.GetUnit(ctx, unit)
	round2Must(t, err)
	if !observed.TimedOut {
		t.Errorf("systemd Result=timeout did not become TimedOut: %+v", observed)
	}
	jobs, err := port.ListJobs(ctx)
	round2Must(t, err)
	if len(jobs) != 1 || jobs[0].ID != 1 || jobs[0].Unit != unit || jobs[0].Kind != "start" {
		t.Fatalf("queued start job was not available to stop reconciliation: %+v", jobs)
	}
	round2Must(t, port.CancelJob(ctx, jobs[0].ID))
	round2Must(t, port.StopUnit(ctx, unit))
	round2Must(t, port.StopUnit(ctx, "missing.service"))
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if !reflect.DeepEqual(manager.cancelled, []uint32{1}) || !slices.Equal(manager.stopped, []string{unit, "replace", "missing.service", "replace"}) {
		t.Errorf("unexpected stop reconciliation calls: %v %v", manager.cancelled, manager.stopped)
	}
}

func testBusTimeout(t *testing.T) {
	socket := filepath.Join(round2ShortDir(t), "bus")
	hold := make(chan struct{})
	defer close(hold)
	startFixtureBus(t, socket, &fakeUserManager{holdList: hold})
	port := fixtureSystemd(t, socket, 1)
	// The caller deadline is the behaviour bound: 5x timeouts.systemd_s, so
	// only an adapter that ignores its own timeout reaches it.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := port.ListJobs(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Errorf("timeouts.systemd_s=1 did not bound ListJobs before its caller deadline: adapter=%v caller=%v", err, ctx.Err())
	}
}

func testBusReconnect(t *testing.T) {
	socket := filepath.Join(round2ShortDir(t), "bus")
	stop := startFixtureBus(t, socket, &fakeUserManager{})
	port := fixtureSystemd(t, socket, int(liveWait(t)/time.Second))
	ctx := liveContext(t)
	_, err := port.ListJobs(ctx)
	round2Must(t, err)
	stop()
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	startFixtureBus(t, socket, &fakeUserManager{jobs: []busJob{{2, "reconnected.service", "start", "waiting", testJobPath, testUnitPath}}})
	var last error
	for range 2 {
		var got []worker.UnitJob
		got, last = port.ListJobs(ctx)
		if last == nil && len(got) == 1 && got[0].ID == 2 {
			return
		}
	}
	t.Errorf("existing port did not reconnect to replacement user bus: %v", last)
}
