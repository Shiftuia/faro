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
	"strings"
	"sync"
	"syscall"
	"testing"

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

// fakeUserManager is the user service manager on a private bus; start, when
// set, runs the unit's payload, and a stop of the unit signals that payload the
// way systemd's own stop does.
type fakeUserManager struct {
	mu                           sync.Mutex
	name, collect, state, result string
	pid                          uint32
	status                       int32
	payload                      *os.Process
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
	return nil, nil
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

func (m *fakeUserManager) StopUnit(name, _ string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != m.name {
		return "/", dbus.NewError(testBusName+".NoSuchUnit", nil)
	}
	if m.payload != nil {
		_ = m.payload.Signal(syscall.SIGTERM)
	}
	return testJobPath, nil
}

func (m *fakeUserManager) CancelJob(uint32) *dbus.Error {
	return dbus.NewError(testBusName+".NoSuchJob", nil)
}

func startFixtureBus(t *testing.T, socket string, manager *fakeUserManager) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	busAddress := "unix:path=" + socket
	config := filepath.Join(filepath.Dir(socket), "private-bus.conf")
	writeFixtureFile(t, config, []byte(`<busconfig>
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
	fixtureMust(t, err)
	fixtureMust(t, cmd.Start())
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
	fixtureMust(t, err)
	t.Cleanup(func() { fixtureMust(t, conn.Close()) })
	fixtureMust(t, conn.Export(manager, testManagerPath, testManager))
	fixtureMust(t, conn.Export(manager, testUnitPath, "org.freedesktop.DBus.Properties"))
	reply, err := conn.RequestName(testBusName, dbus.NameFlagDoNotQueue)
	fixtureMust(t, err)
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
