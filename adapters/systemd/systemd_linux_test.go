package systemd

import (
	"context"
	"errors"
	"math"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Shiftuia/faro/worker"
)

const fixtureUnit = "faro-R0193a5d000017000800000000000fa22.service"

// A transient unit carries its argv, slice, backstops and an explicit
// environment, the launch's own over the port's; a failed unit stays
// observable with its exit evidence; queued jobs and stops reach the manager.
func TestSystemdStartsObservesAndStopsATransientUnit(t *testing.T) {
	socket := busSocket(t)
	slice := "res-work-L0193a5d000017000800000000000fa21.slice"
	argv := []string{"/fixture/hostres", "exec", "--", "/fixture/faro", "worker", "exec", "/fixture/run"}
	manager := &fakeManager{
		state: "failed", result: "timeout", status: 69,
		jobs:    []busJob{{1, fixtureUnit, "start", "waiting", fakeJobPath, fakeUnitPath}},
		started: make(chan map[string]dbus.Variant, 1),
	}
	startBus(t, socket, manager)
	useBus(t, socket)
	port := New(map[string]string{"FARO_GIT_S": "30", "FARO_GIT_FETCH_S": "60"}, liveWait)
	ctx := liveContext(t)
	spec := worker.UnitSpec{Name: fixtureUnit, RuntimeMax: 7 * time.Second, StopGrace: 2 * time.Second}
	spec.Launch.Argv, spec.Launch.Slice = argv, &slice
	spec.Launch.Env = map[string]string{"HOSTRES_SLICE": slice, "FARO_GIT_S": "17"}
	mustDo(t, port.StartTransientUnit(ctx, spec))
	props := received(t, manager.started, "the transient unit's properties")
	checkTransientProperties(t, props, argv, slice)

	observed, err := port.GetUnit(ctx, fixtureUnit)
	mustDo(t, err)
	if observed.State != worker.UnitFailed || observed.ExitCode == nil || *observed.ExitCode != 69 || !observed.TimedOut {
		t.Errorf("CollectMode %v lost the failed unit's evidence or Result=timeout: %+v", props["CollectMode"].Value(), observed)
	}
	jobs, err := port.ListJobs(ctx)
	mustDo(t, err)
	if len(jobs) != 1 || jobs[0].ID != 1 || jobs[0].Unit != fixtureUnit || jobs[0].Kind != "start" {
		t.Fatalf("queued start job was not available to stop reconciliation: %+v", jobs)
	}
	mustDo(t, port.CancelJob(ctx, jobs[0].ID))
	mustDo(t, port.StopUnit(ctx, fixtureUnit))
	mustDo(t, port.StopUnit(ctx, "missing.service"))
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if !reflect.DeepEqual(manager.cancelled, []uint32{1}) ||
		!slices.Equal(manager.stopped, []string{fixtureUnit, "replace", "missing.service", "replace"}) {
		t.Errorf("unexpected stop reconciliation calls: %v %v", manager.cancelled, manager.stopped)
	}
}

func checkTransientProperties(t *testing.T, props map[string]dbus.Variant, argv []string, slice string) {
	t.Helper()
	var commands []busCommand
	start := props["ExecStart"]
	if start.Signature().String() != "a(sasb)" || dbus.Store([]any{start.Value()}, &commands) != nil ||
		len(commands) != 1 || commands[0].Path != argv[0] || !slices.Equal(commands[0].Argv, argv) || commands[0].IgnoreFailure {
		t.Errorf("ExecStart = %v, want exactly %q, not ignored", start, argv)
	}
	for key, want := range map[string]any{"Slice": slice, "RuntimeMaxUSec": uint64(7_000_000), "TimeoutStopUSec": uint64(2_000_000)} {
		if got := props[key].Value(); got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	env := map[string]string{}
	entries, _ := props["Environment"].Value().([]string)
	for _, entry := range entries {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	if !reflect.DeepEqual(env, map[string]string{"HOSTRES_SLICE": slice, "FARO_GIT_S": "17", "FARO_GIT_FETCH_S": "60"}) {
		t.Errorf("unit environment = %v, want the port's settings under the launch's own", env)
	}
}

// The port's timeout bounds a call on a live bus and both the first and a
// replacement handshake, and a caller's own deadline is never held behind
// another caller's stalled handshake.
func TestSystemdBoundsEveryCallByItsTimeout(t *testing.T) {
	// Each caller deadline below is 20x the port's timeout: only a call the
	// port does not bound reaches it.
	const timeout = 250 * time.Millisecond
	t.Run("held-call", func(t *testing.T) {
		socket := busSocket(t)
		hold := make(chan struct{})
		defer close(hold)
		startBus(t, socket, &fakeManager{holdList: hold})
		useBus(t, socket)
		// A live but unresponsive manager is a timeout the caller can tell apart, not any error.
		err := checkBounded(t, New(nil, timeout), "ListJobs held by the manager", func(ctx context.Context, port *Systemd) error {
			_, err := port.ListJobs(ctx)
			return err
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("ListJobs held by the manager = %v, want errors.Is context.DeadlineExceeded", err)
		}
	})
	t.Run("initial-handshake", func(t *testing.T) {
		socket := busSocket(t)
		startSilentBus(t, socket, false)
		useBus(t, socket)
		_ = checkBounded(t, New(nil, timeout), "ListJobs against a stalled handshake", func(ctx context.Context, port *Systemd) error {
			_, err := port.ListJobs(ctx)
			return err
		})
	})
	t.Run("replacement-handshake", func(t *testing.T) {
		socket := busSocket(t)
		stop := startBus(t, socket, &fakeManager{})
		useBus(t, socket)
		port := New(nil, timeout)
		if _, err := port.ListJobs(liveContext(t)); err != nil {
			t.Fatalf("initial ListJobs failed: %v", err)
		}
		stop()
		if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		stalled := startSilentBus(t, socket, false)
		_ = checkBounded(t, port, "StopUnit against a stalled replacement bus", func(ctx context.Context, port *Systemd) error {
			// A call may first only find the cached connection gone; the
			// result that counts is the one of a call that redialed.
			for {
				err := port.StopUnit(ctx, fixtureUnit)
				if err == nil || stalled.accepted.Load() > 0 || ctx.Err() != nil {
					return err
				}
			}
		})
	})
	t.Run("concurrent-caller", testConcurrentCallerKeepsItsDeadline)
}

// A port keeps working across a restart of the user bus: it redials the
// replacement the same way it dialed the first.
func TestSystemdRedialsAReplacementBus(t *testing.T) {
	socket := busSocket(t)
	stop := startBus(t, socket, &fakeManager{})
	useBus(t, socket)
	port := New(nil, liveWait)
	ctx := liveContext(t)
	_, err := port.ListJobs(ctx)
	mustDo(t, err)
	stop()
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	startBus(t, socket, &fakeManager{jobs: []busJob{{2, "reconnected.service", "start", "waiting", fakeJobPath, fakeUnitPath}}})
	var last error
	for range 2 {
		var got []worker.UnitJob
		if got, last = port.ListJobs(ctx); last == nil && len(got) == 1 && got[0].ID == 2 {
			return
		}
	}
	t.Errorf("the port did not redial the replacement user bus: %v", last)
}

func checkBounded(t *testing.T, port *Systemd, what string, call func(context.Context, *Systemd) error) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- call(ctx, port) }()
	err := received(t, done, what)
	if err == nil {
		t.Fatalf("%s succeeded", what)
	}
	if ctx.Err() != nil {
		t.Errorf("%s was not bound by the port's timeout before the caller deadline: %v", what, err)
	}
	return err
}

// Order, not wall time, is the behaviour: the first caller holds a stalled
// handshake for its 3s timeout, 12x the second caller's deadline, so a
// second call queued behind it ends after the first.
func testConcurrentCallerKeepsItsDeadline(t *testing.T) {
	socket := busSocket(t)
	stalled := startSilentBus(t, socket, false)
	useBus(t, socket)
	port := New(nil, 3*time.Second)
	firstDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		_, err := port.ListJobs(ctx)
		firstDone <- err
	}()
	received(t, stalled.acceptedOne, "the first caller to connect to the stalled bus")
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	secondDone := make(chan error, 1)
	go func() { secondDone <- port.StopUnit(ctx, fixtureUnit) }()
	select {
	case err := <-secondDone:
		if err == nil {
			t.Error("StopUnit succeeded against a stalled bus")
		}
	case err := <-firstDone:
		stalled.close()
		t.Fatalf("StopUnit was held past its own deadline behind the first caller's handshake (list=%v stop=%v)",
			err, received(t, secondDone, "the held StopUnit"))
	case <-liveContext(t).Done():
		t.Fatal("neither caller returned from the stalled bus")
	}
	stalled.close()
	if err := received(t, firstDone, "the first caller"); err == nil {
		t.Error("the first caller succeeded against a stalled bus")
	}
}

// A handshake abandoned at its deadline closes its socket: retries against a
// bus wedged in authentication or in Hello grow neither goroutines nor open
// files.
func TestSystemdAbandonedHandshakesLeakNothing(t *testing.T) {
	for _, mode := range []struct {
		name         string
		completeSASL bool
	}{{"wedged-in-auth", false}, {"wedged-in-hello", true}} {
		t.Run(mode.name, func(t *testing.T) {
			socket := busSocket(t)
			bus := startSilentBus(t, socket, mode.completeSASL)
			useBus(t, socket)
			port := New(nil, 40*time.Millisecond)
			callOnce := func() {
				ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancel()
				if _, err := port.ListJobs(ctx); err == nil {
					t.Fatal("ListJobs succeeded against a wedged bus")
				}
			}
			// One warm-up call creates whatever the runtime keeps for good.
			callOnce()
			eventually(t, "the warm-up connection's close", func() bool { return bus.closed.Load() >= 1 })
			baseGoroutines, baseFDs := runtime.NumGoroutine(), openFDs(t)
			const retries = 20
			for range retries {
				callOnce()
			}
			eventually(t, "every retry's connection to close", func() bool { return bus.closed.Load() >= 1+retries })
			// A leak never drains; a slow exit on a busy host does.
			eventually(t, "goroutines and open files to drain", func() bool {
				return runtime.NumGoroutine()-baseGoroutines <= 8 && openFDs(t)-baseFDs <= 6
			})
			if mode.completeSASL && bus.reachedHello.Load() < retries {
				t.Fatalf("the wedged bus reached Hello only %d times across %d retries", bus.reachedHello.Load(), retries)
			}
			if accepted, closed := bus.accepted.Load(), bus.closed.Load(); accepted < retries || closed < accepted {
				t.Errorf("the wedged bus accepted %d connections and saw %d closed across %d retries", accepted, closed, retries)
			}
		})
	}
}

func openFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	mustDo(t, err)
	return len(entries)
}

// A failed unit's exit evidence decides its classification: a transient error
// reading ExecMainStatus or Result fails the observation, and a later read
// recovers the whole of it.
func TestSystemdGetUnitFailsClosedOnAnIncompleteFailedUnit(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		statusFails, resFail int
		recovers             bool
	}{
		{"exec-main-status-unreadable", math.MaxInt, 0, false},
		{"result-unreadable", 0, math.MaxInt, false},
		{"transient-errors", 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket := busSocket(t)
			startBus(t, socket, &fakeManager{
				name: fixtureUnit, state: "failed", status: 69, result: "timeout",
				failStatusReads: tc.statusFails, failResultReads: tc.resFail,
			})
			useBus(t, socket)
			port := New(nil, liveWait)
			var got worker.Unit
			var err error
			for range 3 {
				if got, err = port.GetUnit(t.Context(), fixtureUnit); err == nil {
					break
				}
			}
			switch {
			case !tc.recovers && err == nil:
				t.Errorf("GetUnit returned a failed unit without its exit evidence: %+v", got)
			case tc.recovers && err != nil:
				t.Fatalf("GetUnit did not recover after transient property errors: %v", err)
			case tc.recovers && (got.State != worker.UnitFailed || got.ExitCode == nil || *got.ExitCode != 69 || !got.TimedOut):
				t.Errorf("transient property errors lost the failed unit's classification: %+v", got)
			}
		})
	}
}
