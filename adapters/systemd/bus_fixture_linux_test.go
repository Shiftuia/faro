package systemd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// The manager's own D-Bus names, spelled out here rather than taken from the
// adapter, so a wrong name in the adapter fails against this fake.
const (
	fakeManagerIface                 = "org.freedesktop.systemd1.Manager"
	fakeServiceIface                 = "org.freedesktop.systemd1.Service"
	fakeUnitIface                    = "org.freedesktop.systemd1.Unit"
	fakeBusName                      = "org.freedesktop.systemd1"
	fakeManagerPath  dbus.ObjectPath = "/org/freedesktop/systemd1"
	fakeJobPath      dbus.ObjectPath = "/org/freedesktop/systemd1/job/1"
	fakeUnitPath     dbus.ObjectPath = "/org/freedesktop/systemd1/unit/fixture"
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

// fakeManager is the user service manager on a private bus. A failed unit is
// hidden from GetUnit once its CollectMode collects failed units, the way
// systemd garbage-collects it; failStatusReads and failResultReads fail that
// many reads of the property with a transient D-Bus error.
type fakeManager struct {
	mu                               sync.Mutex
	name, collect, state, result     string
	status                           int32
	jobs                             []busJob
	holdList                         <-chan struct{}
	started                          chan map[string]dbus.Variant
	stopped                          []string
	cancelled                        []uint32
	failStatusReads, failResultReads int
}

func (m *fakeManager) StartTransientUnit(name, mode string, properties []busProperty, aux []busAuxiliary) (dbus.ObjectPath, *dbus.Error) {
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
	if m.started != nil {
		m.started <- props
	}
	return fakeJobPath, nil
}

func (m *fakeManager) ListJobs() ([]busJob, *dbus.Error) {
	m.mu.Lock()
	hold, jobs := m.holdList, slices.Clone(m.jobs)
	m.mu.Unlock()
	if hold != nil {
		<-hold
	}
	return jobs, nil
}

func (m *fakeManager) GetUnit(name string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != m.name || m.state == "" || (m.state == "failed" && m.collect == "inactive-or-failed") {
		return "/", dbus.NewError(fakeBusName+".NoSuchUnit", nil)
	}
	return fakeUnitPath, nil
}

func (m *fakeManager) Get(iface, property string) (dbus.Variant, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	transient := dbus.NewError("org.freedesktop.DBus.Error.NoReply", []any{"transient " + property + " failure"})
	switch {
	case iface == fakeUnitIface && property == "ActiveState":
		return dbus.MakeVariant(m.state), nil
	case iface == fakeServiceIface && property == "MainPID":
		return dbus.MakeVariant(uint32(0)), nil
	case iface == fakeServiceIface && property == "Result":
		if m.failResultReads > 0 {
			m.failResultReads--
			return dbus.Variant{}, transient
		}
		return dbus.MakeVariant(m.result), nil
	case iface == fakeServiceIface && property == "ExecMainStatus":
		if m.failStatusReads > 0 {
			m.failStatusReads--
			return dbus.Variant{}, transient
		}
		return dbus.MakeVariant(m.status), nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", nil)
}

func (m *fakeManager) StopUnit(name, mode string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = append(m.stopped, name, mode)
	if name != m.name {
		return "/", dbus.NewError(fakeBusName+".NoSuchUnit", nil)
	}
	return fakeJobPath, nil
}

func (m *fakeManager) CancelJob(id uint32) *dbus.Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancelled = append(m.cancelled, id)
	return dbus.NewError(fakeBusName+".NoSuchJob", nil)
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// busSocket is a socket path short enough for a Unix address, in a directory
// the test removes.
func busSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "faro-sd-")
	mustDo(t, err)
	t.Cleanup(func() { mustDo(t, os.RemoveAll(dir)) })
	return filepath.Join(dir, "bus")
}

// useBus points the adapter's session bus at socket.
func useBus(t *testing.T, socket string) {
	t.Helper()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
}

// startBus runs a private dbus-daemon at socket with manager owning the
// systemd name, and returns the stop that ends it.
func startBus(t *testing.T, socket string, manager *fakeManager) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	address := "unix:path=" + socket
	config := filepath.Join(filepath.Dir(socket), "private-bus.conf")
	mustDo(t, os.WriteFile(config, []byte(`<busconfig>
	  <type>session</type><apparmor mode="disabled"/><auth>EXTERNAL</auth>
	  <listen>unix:tmpdir=/tmp</listen>
	  <policy context="default">
	    <allow send_destination="*"/><allow receive_sender="*"/><allow own="*"/>
	  </policy>
	</busconfig>`), 0o600))
	cmd := exec.CommandContext(ctx, "dbus-daemon", "--config-file="+config, "--nofork", "--address="+address, "--print-address=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	mustDo(t, err)
	mustDo(t, cmd.Start())
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			_ = cmd.Wait()
		})
	}
	t.Cleanup(stop)
	if _, err = bufio.NewReader(stdout).ReadString('\n'); err != nil {
		stop()
		t.Fatalf("private dbus-daemon: %v %s", err, stderr.String())
	}
	conn, err := dbus.Connect(address)
	mustDo(t, err)
	t.Cleanup(func() { mustDo(t, conn.Close()) })
	mustDo(t, conn.Export(manager, fakeManagerPath, fakeManagerIface))
	mustDo(t, conn.Export(manager, fakeUnitPath, "org.freedesktop.DBus.Properties"))
	reply, err := conn.RequestName(fakeBusName, dbus.NameFlagDoNotQueue)
	mustDo(t, err)
	if reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("fake user manager did not own the private bus name: %v", reply)
	}
	return stop
}

// silentBus accepts connections and never answers: a bus wedged before
// authentication. With completeSASL it answers the SASL exchange and then
// stays silent, wedged in Hello.
type silentBus struct {
	ln                             net.Listener
	accepted, reachedHello, closed atomic.Int64
	acceptedOne                    chan struct{}
	once                           sync.Once
	mu                             sync.Mutex
	conns                          []net.Conn
}

func startSilentBus(t *testing.T, socket string, completeSASL bool) *silentBus {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	mustDo(t, err)
	b := &silentBus{ln: ln, acceptedOne: make(chan struct{}, 4)}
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
			select {
			case b.acceptedOne <- struct{}{}:
			default:
			}
			go b.serve(c, completeSASL)
		}
	}()
	t.Cleanup(b.close)
	return b
}

func (b *silentBus) serve(conn net.Conn, completeSASL bool) {
	defer func() {
		_ = conn.Close()
		b.closed.Add(1)
	}()
	r := bufio.NewReader(conn)
	if completeSASL && !b.answerSASL(conn, r) {
		return
	}
	buf := make([]byte, 256)
	for {
		if _, err := r.Read(buf); err != nil {
			return
		}
	}
}

// answerSASL completes the client's EXTERNAL authentication and reports
// whether it reached BEGIN.
func (b *silentBus) answerSASL(conn net.Conn, r *bufio.Reader) bool {
	if _, err := r.ReadByte(); err != nil {
		return false
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return false
		}
		var reply string
		switch cmd := strings.TrimSpace(line); {
		case cmd == "AUTH":
			reply = "REJECTED EXTERNAL\r\n"
		case strings.HasPrefix(cmd, "AUTH EXTERNAL"):
			reply = "OK 0123456789abcdef0123456789abcdef\r\n"
		case strings.HasPrefix(cmd, "NEGOTIATE_UNIX_FD"):
			reply = "ERROR\r\n"
		case cmd == "BEGIN":
			b.reachedHello.Add(1)
			return true
		}
		if _, err := conn.Write([]byte(reply)); err != nil {
			return false
		}
	}
}

func (b *silentBus) close() {
	b.once.Do(func() {
		_ = b.ln.Close()
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, c := range b.conns {
			_ = c.Close()
		}
	})
}

// liveWait bounds a wait for something that happens as soon as the code under
// test lets it; only liveness depends on it.
const liveWait = 90 * time.Second

func liveContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), liveWait)
	t.Cleanup(cancel)
	return ctx
}

func eventually(t *testing.T, what string, probe func() bool) {
	t.Helper()
	ctx := liveContext(t)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !probe() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		case <-ticker.C:
		}
	}
}

func received[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-liveContext(t).Done():
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}
