// Package systemd is the worker's production Systemd port on Linux: the
// user service manager over D-Bus, behind the portable runtime contract
// keyed by run id (ADR 0025; step 10b owns this adapter). It connects to the
// session bus lazily, on the first call that actually needs it, never at
// construction: a daemon that never schedules a unit must not depend on the
// bus being up (step 10b AC-4).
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
	// payload needs explicitly, its agent image and model proxy socket, and
	// the daemon and deployment IDs (step 10b AC-3). Never left to
	// inheritance.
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
// after a restart is reached the same way the first one was.
func (s *Systemd) bus() (*dbus.Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil && s.conn.Connected() {
		return s.conn, nil
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("adapters/systemd: connect session bus: %w", err)
	}
	s.conn = conn
	return conn, nil
}

func (s *Systemd) manager() (dbus.BusObject, error) {
	conn, err := s.bus()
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
	manager, err := s.manager()
	if err != nil {
		return err
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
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
	manager, err := s.manager()
	if err != nil {
		return nil, err
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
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
	manager, err := s.manager()
	if err != nil {
		return worker.Unit{}, err
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
	var unitPath dbus.ObjectPath
	call := manager.CallWithContext(ctx, managerIface+".GetUnit", 0, name)
	if absent(call.Err) {
		return worker.Unit{State: worker.UnitAbsent}, nil
	}
	if err := call.Store(&unitPath); err != nil {
		return worker.Unit{}, fmt.Errorf("adapters/systemd: get unit %s: %w", name, err)
	}
	conn, err := s.bus()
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
	manager, err := s.manager()
	if err != nil {
		return err
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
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
	manager, err := s.manager()
	if err != nil {
		return err
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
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
