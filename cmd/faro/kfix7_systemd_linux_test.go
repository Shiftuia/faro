//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/adapters/systemd"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/godbus/dbus/v5"
)

// hostPorts must refuse timeouts.systemd_s values that overflow time.Duration.
// INV-3
func TestKfix7HostPortsRejectsSystemdTimeoutOverflow(t *testing.T) {
	maxSec := int(math.MaxInt64 / int64(time.Second))
	t.Setenv(agentImageEnv, testImage)

	for _, bad := range []int{maxSec + 1, math.MaxInt64} {
		cfg := contract.Config{Broker: contract.ConfigBrokerHostres}
		cfg.Server.DataDir = contract.AbsPath(t.TempDir())
		cfg.Timeouts.SystemdS = bad
		port, _, err := hostPorts(cfg)
		if err == nil {
			t.Errorf("hostPorts accepted overflowing timeouts.systemd_s=%d and returned %T", bad, port)
		}
	}
}

// timeouts.systemd_s and caller deadlines must bound initial and replacement
// D-Bus connection handshakes without holding the adapter mutex indefinitely.
func TestKfix7SystemdBusHandshakeBounded(t *testing.T) {
	t.Run("initial-handshake-timeout", func(t *testing.T) {
		socket := filepath.Join(round2ShortDir(t), "stalled-bus")
		stalled := startStalledBus(t, socket)
		defer stalled.close()

		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
		port := systemd.New(nil, 250*time.Millisecond)
		// The caller deadline is the behaviour bound: 20x timeouts.systemd_s,
		// so only a handshake the adapter does not bound reaches it.
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		done := make(chan error, 1)
		go func() {
			_, err := port.ListJobs(ctx)
			done <- err
		}()
		err := received(t, done, "ListJobs against a stalled bus handshake", nil)
		if err == nil {
			t.Fatal("ListJobs succeeded against a stalled bus handshake")
		}
		if ctx.Err() != nil {
			t.Errorf("initial D-Bus handshake blocked past timeouts.systemd_s (250ms) until the caller deadline: %v", err)
		}
	})

	t.Run("concurrent-caller-respects-caller-deadline", func(t *testing.T) {
		socket := filepath.Join(round2ShortDir(t), "stalled-bus")
		stalled := startStalledBus(t, socket)
		defer stalled.close()

		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
		port := systemd.New(nil, 3*time.Second)

		firstDone := make(chan error, 1)
		go func() {
			ctx1, cancel1 := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel1()
			_, err := port.ListJobs(ctx1)
			firstDone <- err
		}()
		// Wait until the first caller has connected to the stalled socket.
		received(t, stalled.accepted, "the first caller to connect to the stalled bus", nil)

		ctx2, cancel2 := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel2()
		secondDone := make(chan error, 1)
		go func() {
			secondDone <- port.StopUnit(ctx2, "faro-R0193a5d000017000800000000000fa22.service")
		}()
		// Order, not wall time, is the behaviour: the first caller holds the
		// stalled handshake for its 3s systemd timeout, 12x the second caller's
		// deadline, so a StopUnit queued behind that mutex ends after it.
		select {
		case err := <-secondDone:
			if err == nil {
				t.Error("StopUnit succeeded against a stalled bus")
			}
		case err1 := <-firstDone:
			stalled.close()
			t.Fatalf("concurrent StopUnit blocked past its 250ms caller deadline behind stalled handshake mutex (list=%v stop=%v)",
				err1, received(t, secondDone, "the blocked StopUnit", nil))
		case <-time.After(liveWait(t)):
			t.Fatal("neither caller returned from the stalled bus")
		}
		stalled.close()
		if err1 := received(t, firstDone, "the first caller to return", nil); err1 == nil {
			t.Error("first caller succeeded against a stalled bus")
		}
	})

	t.Run("replacement-handshake-timeout", func(t *testing.T) {
		socket := filepath.Join(round2ShortDir(t), "bus")
		stopBus := startFixtureBus(t, socket, &fakeUserManager{})
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
		port := systemd.New(nil, 250*time.Millisecond)

		// As in initial-handshake-timeout: 20x timeouts.systemd_s.
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := port.ListJobs(ctx); err != nil {
			t.Fatalf("initial ListJobs failed: %v", err)
		}
		stopBus()
		if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}

		stalled := startStalledBus(t, socket)
		defer stalled.close()

		done := make(chan error, 1)
		go func() {
			// First call after bus close may observe EOF on the cached connection
			// and then redial; at most two calls must hit the stalled replacement.
			var err error
			for range 2 {
				err = port.StopUnit(ctx, "faro-R0193a5d000017000800000000000fa22.service")
				if err != nil {
					break
				}
			}
			done <- err
		}()
		err := received(t, done, "StopUnit against a stalled replacement bus", nil)
		if err == nil {
			t.Fatal("StopUnit succeeded against a stalled replacement bus")
		}
		if ctx.Err() != nil {
			t.Errorf("replacement D-Bus handshake blocked past timeouts.systemd_s (250ms) until the caller deadline: %v", err)
		}
	})
}

type stalledBus struct {
	ln       net.Listener
	accepted chan struct{}
	once     sync.Once
	mu       sync.Mutex
	conns    []net.Conn
}

func startStalledBus(t *testing.T, socket string) *stalledBus {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	round2Must(t, err)
	s := &stalledBus{ln: ln, accepted: make(chan struct{}, 4)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, c)
			s.mu.Unlock()
			select {
			case s.accepted <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(s.close)
	return s
}

func (s *stalledBus) close() {
	s.once.Do(func() {
		_ = s.ln.Close()
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range s.conns {
			_ = c.Close()
		}
	})
}

// GetUnit must not report a failed unit as collectable when reading
// ExecMainStatus or Result fails: transient D-Bus errors must fail the
// observation so the caller retries and preserves launcher/timeout evidence.
// INV-3
func TestKfix7SystemdGetUnitFailsOnIncompleteFailedObservation(t *testing.T) {
	const unit = "faro-R0193a5d000017000800000000000fa29.service"

	t.Run("exec-main-status-error", func(t *testing.T) {
		socket := filepath.Join(round2ShortDir(t), "bus")
		mgr := &flakyPropsManager{
			name: unit, state: "failed", status: 69, result: "exit-code",
			failStatusReads: math.MaxInt,
		}
		startCustomBus(t, socket, mgr)
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
		port := systemd.New(nil, liveWait(t))

		got, err := port.GetUnit(t.Context(), unit)
		if err == nil {
			t.Errorf("GetUnit returned collectable failed unit despite ExecMainStatus read error: %+v", got)
		}
	})

	t.Run("result-error", func(t *testing.T) {
		socket := filepath.Join(round2ShortDir(t), "bus")
		mgr := &flakyPropsManager{
			name: unit, state: "failed", status: 69, result: "timeout",
			failResultReads: math.MaxInt,
		}
		startCustomBus(t, socket, mgr)
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
		port := systemd.New(nil, liveWait(t))

		got, err := port.GetUnit(t.Context(), unit)
		if err == nil {
			t.Errorf("GetUnit returned collectable failed unit despite Result read error: %+v", got)
		}
	})

	t.Run("transient-errors-preserve-classification-on-retry", func(t *testing.T) {
		socket := filepath.Join(round2ShortDir(t), "bus")
		mgr := &flakyPropsManager{
			name: unit, state: "failed", status: 69, result: "timeout",
			failStatusReads: 1,
			failResultReads: 1,
		}
		startCustomBus(t, socket, mgr)
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+socket)
		port := systemd.New(nil, liveWait(t))

		var got worker.Unit
		var lastErr error
		for range 5 {
			got, lastErr = port.GetUnit(t.Context(), unit)
			if lastErr == nil {
				break
			}
		}
		if lastErr != nil {
			t.Fatalf("GetUnit did not recover after transient property errors: %v", lastErr)
		}
		if got.State != worker.UnitFailed || got.ExitCode == nil || *got.ExitCode != 69 || !got.TimedOut {
			t.Errorf("transient property errors lost failed-unit classification: got=%+v (want Failed, ExitCode=69, TimedOut=true)", got)
		}
	})
}

type flakyPropsManager struct {
	mu              sync.Mutex
	name            string
	state           string
	status          int32
	result          string
	failStatusReads int
	failResultReads int
}

func (m *flakyPropsManager) GetUnit(name string) (dbus.ObjectPath, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != m.name {
		return "/", dbus.NewError(testBusName+".NoSuchUnit", nil)
	}
	return testUnitPath, nil
}

func (m *flakyPropsManager) Get(iface, property string) (dbus.Variant, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case iface == testUnit && property == "ActiveState":
		return dbus.MakeVariant(m.state), nil
	case iface == testService && property == "ExecMainStatus":
		if m.failStatusReads > 0 {
			m.failStatusReads--
			return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.NoReply", []any{"transient ExecMainStatus failure"})
		}
		return dbus.MakeVariant(m.status), nil
	case iface == testService && property == "Result":
		if m.failResultReads > 0 {
			m.failResultReads--
			return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.NoReply", []any{"transient Result failure"})
		}
		return dbus.MakeVariant(m.result), nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", nil)
}

func startCustomBus(t *testing.T, socket string, manager any) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	busAddress := "unix:path=" + socket
	cfgPath := filepath.Join(filepath.Dir(socket), "private-bus.conf")
	round2Write(t, cfgPath, []byte(`<busconfig>
	  <type>session</type><apparmor mode="disabled"/><auth>EXTERNAL</auth>
	  <listen>unix:tmpdir=/tmp</listen>
	  <policy context="default">
	    <allow send_destination="*"/><allow receive_sender="*"/><allow own="*"/>
	  </policy>
	</busconfig>`))
	cmd := exec.CommandContext(ctx, "dbus-daemon", "--config-file="+cfgPath, "--nofork", "--address="+busAddress, "--print-address=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	round2Must(t, err)
	round2Must(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	if _, err = bufio.NewReader(stdout).ReadString('\n'); err != nil {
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
		t.Fatalf("custom manager did not own private bus name: %v", reply)
	}
}
