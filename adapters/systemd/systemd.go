// Package systemd is the worker's production Systemd port on Linux: the
// user service manager over D-Bus, behind the portable runtime contract
// keyed by run id. It connects to the
// session bus lazily, on the first call that actually needs it, never at
// construction: a daemon that never schedules a unit must not depend on the
// bus being up.
package systemd

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Shiftuia/faro/worker"
)

const (
	busName      = "org.freedesktop.systemd1"
	managerPath  = dbus.ObjectPath("/org/freedesktop/systemd1")
	managerIface = "org.freedesktop.systemd1.Manager"
	unitIface    = "org.freedesktop.systemd1.Unit"
	serviceIface = "org.freedesktop.systemd1.Service"
	noSuchUnit   = "org.freedesktop.systemd1.NoSuchUnit"
)

// Systemd is the worker's Systemd port over the user D-Bus session bus.
type Systemd struct {
	// Env is merged into every unit's own Environment, under what the unit's
	// own Launch.Env already names: settings the daemon holds and the unit's
	// payload needs explicitly, the git timeouts, its credential helper and
	// the gitleaks path. Never left to inheritance.
	Env map[string]string
	// Timeout bounds every D-Bus call this port makes, under whatever
	// deadline its caller's context already carries (timeouts.systemd_s).
	// Zero leaves a call bound by the caller's context alone.
	Timeout time.Duration

	mu   sync.Mutex
	conn *dbus.Conn
}

var _ worker.Systemd = (*Systemd)(nil)

// New returns the port over env, merged into every unit it starts, and
// timeout, bounding every D-Bus call. It dials no bus until first used.
func New(env map[string]string, timeout time.Duration) *Systemd {
	return &Systemd{Env: env, Timeout: timeout}
}

// bound derives a context from ctx, bounded by s.Timeout when positive, and
// its cancel func, which every call must defer.
func (s *Systemd) bound(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.Timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, s.Timeout)
}

// bus dials the session bus on first use, keeping the connection while it
// stays open, and redials once it is found closed: a replacement user bus
// after a restart is reached the same way the first one was. The dial itself
// holds the adapter mutex only long enough to read and, once it returns, to
// store the connection: a stalled handshake blocks neither another caller's
// own call nor this one past ctx, which bounds it.
//
// It dials a private connection and authenticates it itself, rather than
// dbus.ConnectSessionBus's single blocking call, so a wedged Auth or Hello
// can be aborted: Close unblocks their own blocking reads however long the
// peer stays silent, so a retry against a wedged bus leaks neither the
// dialing goroutine nor its socket. The close is disarmed once the handshake
// confirms, before the connection is cached, so a later call's own ctx ending
// does not close a connection still shared. The disarm's result is not
// checked: a deadline landing between Hello and the disarm can still close the
// connection just cached, which costs one transient error and leaks nothing.
func (s *Systemd) bus(ctx context.Context) (*dbus.Conn, error) {
	s.mu.Lock()
	if s.conn != nil && s.conn.Connected() {
		conn := s.conn
		s.mu.Unlock()
		return conn, nil
	}
	s.mu.Unlock()

	conn, err := dbus.SessionBusPrivate()
	if err != nil {
		return nil, fmt.Errorf("adapters/systemd: connect session bus: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	if err := conn.Auth(nil); err != nil {
		stop()
		_ = conn.Close()
		return nil, fmt.Errorf("adapters/systemd: connect session bus: authenticate: %w", err)
	}
	if err := conn.Hello(); err != nil {
		stop()
		_ = conn.Close()
		return nil, fmt.Errorf("adapters/systemd: connect session bus: hello: %w", err)
	}
	stop()

	s.mu.Lock()
	if s.conn != nil && s.conn.Connected() {
		// Another caller dialed and won while this one was also connecting.
		existing := s.conn
		s.mu.Unlock()
		_ = conn.Close()
		return existing, nil
	}
	s.conn = conn
	s.mu.Unlock()
	return conn, nil
}

func (s *Systemd) manager(ctx context.Context) (dbus.BusObject, error) {
	conn, err := s.bus(ctx)
	if err != nil {
		return nil, err
	}
	return conn.Object(busName, managerPath), nil
}

// property is one entry of StartTransientUnit's properties array, "a(sv)".
type property struct {
	Name  string
	Value dbus.Variant
}

// auxUnit is one entry of StartTransientUnit's aux array, "a(sa(sv))",
// always empty: faro starts no auxiliary unit alongside the run's own.
type auxUnit struct {
	Name  string
	Props []property
}

// execStartEntry is one ExecStart command, "a(sasb)": the absolute path,
// its argv with the path as argv[0], and whether its failure is ignored.
type execStartEntry struct {
	Path          string
	Argv          []string
	IgnoreFailure bool
}

// StartTransientUnit starts spec as a transient service unit: its argv as
// ExecStart, its environment explicit (Env merged under spec.Launch.Env),
// its cgroup slice when the broker named one, and systemd's own backstops
// for how long it may run and how long a stop may take, mirroring
// spec.RuntimeMax and spec.StopGrace. It refuses before any send a spec
// without an argv to start.
func (s *Systemd) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	if len(spec.Launch.Argv) == 0 {
		return errors.New("adapters/systemd: start transient unit: empty argv")
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
	manager, err := s.manager(ctx)
	if err != nil {
		return err
	}
	properties := []property{
		{"Description", dbus.MakeVariant("faro agent run " + spec.Name)},
		// Only an inactive unit is collected: a failed one stays queryable by
		// GetUnit until something else removes it, so its own exit evidence
		// (Result, ExecMainStatus) is never lost to garbage collection before
		// the worker has read it.
		{"CollectMode", dbus.MakeVariant("inactive")},
		{"ExecStart", dbus.MakeVariant([]execStartEntry{{
			Path: spec.Launch.Argv[0], Argv: spec.Launch.Argv, IgnoreFailure: false,
		}})},
		{"Environment", dbus.MakeVariant(mergedEnvironment(s.Env, spec.Launch.Env))},
	}
	if spec.Launch.Slice != nil {
		properties = append(properties, property{"Slice", dbus.MakeVariant(*spec.Launch.Slice)})
	}
	if spec.Launch.MemoryMaxBytes != nil {
		properties = append(properties, property{"MemoryMax", dbus.MakeVariant(*spec.Launch.MemoryMaxBytes)})
	}
	if spec.RuntimeMax > 0 {
		properties = append(properties, property{"RuntimeMaxUSec", dbus.MakeVariant(uint64(spec.RuntimeMax / time.Microsecond))})
	}
	if spec.StopGrace > 0 {
		properties = append(properties, property{"TimeoutStopUSec", dbus.MakeVariant(uint64(spec.StopGrace / time.Microsecond))})
	}
	var job dbus.ObjectPath
	call := manager.CallWithContext(ctx, managerIface+".StartTransientUnit", 0,
		spec.Name, "fail", properties, []auxUnit{})
	if err := call.Store(&job); err != nil {
		return fmt.Errorf("adapters/systemd: start transient unit %s: %w", spec.Name, err)
	}
	return nil
}

// mergedEnvironment is base, overridden by added, as "KEY=VALUE" strings.
func mergedEnvironment(base, added map[string]string) []string {
	env := make(map[string]string, len(base)+len(added))
	for k, v := range base {
		env[k] = v
	}
	for k, v := range added {
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// listedJob is one entry of ListJobs's reply.
type listedJob struct {
	ID     uint32
	Unit   string
	Type   string
	State  string
	Job    dbus.ObjectPath
	Target dbus.ObjectPath
}

// ListJobs lists every job the manager has not finished.
func (s *Systemd) ListJobs(ctx context.Context) ([]worker.UnitJob, error) {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	manager, err := s.manager(ctx)
	if err != nil {
		return nil, err
	}
	var jobs []listedJob
	if err := manager.CallWithContext(ctx, managerIface+".ListJobs", 0).Store(&jobs); err != nil {
		return nil, fmt.Errorf("adapters/systemd: list jobs: %w", err)
	}
	out := make([]worker.UnitJob, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, worker.UnitJob{ID: int(j.ID), Unit: j.Unit, Kind: j.Type})
	}
	return out, nil
}

// GetUnit is one view of name: worker.UnitAbsent, with nothing else set,
// when the manager does not know it.
func (s *Systemd) GetUnit(ctx context.Context, name string) (worker.Unit, error) {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	manager, err := s.manager(ctx)
	if err != nil {
		return worker.Unit{}, err
	}
	var unitPath dbus.ObjectPath
	call := manager.CallWithContext(ctx, managerIface+".GetUnit", 0, name)
	if absent(call.Err) {
		return worker.Unit{State: worker.UnitAbsent}, nil
	}
	if err := call.Store(&unitPath); err != nil {
		return worker.Unit{}, fmt.Errorf("adapters/systemd: get unit %s: %w", name, err)
	}
	conn, err := s.bus(ctx)
	if err != nil {
		return worker.Unit{}, err
	}
	unit, err := observeUnit(ctx, conn.Object(busName, unitPath))
	if err != nil {
		return worker.Unit{}, fmt.Errorf("adapters/systemd: unit %s: %w", name, err)
	}
	return unit, nil
}

// CancelJob cancels id. A job the manager no longer has is no error: the
// worker only ever cancels a job ListJobs itself just reported.
func (s *Systemd) CancelJob(ctx context.Context, id int) error {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	manager, err := s.manager(ctx)
	if err != nil {
		return err
	}
	call := manager.CallWithContext(ctx, managerIface+".CancelJob", 0, uint32(id))
	if absent(call.Err) {
		return nil
	}
	if call.Err != nil {
		return fmt.Errorf("adapters/systemd: cancel job %d: %w", id, call.Err)
	}
	return nil
}

// StopUnit stops name, replacing any job still queued for it. A unit the
// manager does not know is no error.
func (s *Systemd) StopUnit(ctx context.Context, name string) error {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	manager, err := s.manager(ctx)
	if err != nil {
		return err
	}
	var job dbus.ObjectPath
	call := manager.CallWithContext(ctx, managerIface+".StopUnit", 0, name, "replace")
	if absent(call.Err) {
		return nil
	}
	if err := call.Store(&job); err != nil {
		return fmt.Errorf("adapters/systemd: stop unit %s: %w", name, err)
	}
	return nil
}

// absent reports the manager's own answer that a unit or job it was asked
// about does not exist.
func absent(err error) bool {
	var dbusErr dbus.Error
	return errors.As(err, &dbusErr) && (dbusErr.Name == noSuchUnit || dbusErr.Name == "org.freedesktop.systemd1.NoSuchJob")
}
