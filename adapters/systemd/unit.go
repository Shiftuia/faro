package systemd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const propertiesIface = "org.freedesktop.DBus.Properties"

// observeUnit reads what the worker needs from a unit object: its active
// state, its main process's identity while it is active, its exit status
// once it has one, and whether its own backstop ended it.
func observeUnit(ctx context.Context, obj dbus.BusObject) (worker.Unit, error) {
	active, err := getStringProperty(ctx, obj, unitIface, "ActiveState")
	if err != nil {
		return worker.Unit{}, err
	}
	var out worker.Unit
	switch active {
	case "active", "activating", "reloading", "deactivating":
		out.State = worker.UnitActive
	case "inactive":
		out.State = worker.UnitInactive
	case "failed":
		out.State = worker.UnitFailed
	default:
		return worker.Unit{}, fmt.Errorf("unknown ActiveState %q", active)
	}
	switch out.State {
	case worker.UnitActive:
		if pid, err := getUint32Property(ctx, obj, serviceIface, "MainPID"); err == nil && pid > 0 {
			if process, err := processIdentity(int(pid)); err == nil {
				out.Process = &process
			}
		}
	case worker.UnitFailed:
		// A failed unit's own exit evidence decides its launcher or timeout
		// classification; a transient D-Bus error reading it must fail this
		// observation closed, never stand in as a failure that carries none
		// of it, so the caller reads it again instead of losing it (K-95).
		code, err := getInt32Property(ctx, obj, serviceIface, "ExecMainStatus")
		if err != nil {
			return worker.Unit{}, fmt.Errorf("failed unit exec main status: %w", err)
		}
		c := int(code)
		out.ExitCode = &c
		result, err := getStringProperty(ctx, obj, serviceIface, "Result")
		if err != nil {
			return worker.Unit{}, fmt.Errorf("failed unit result: %w", err)
		}
		out.TimedOut = result == "exceed-runtime-max" || result == "watchdog" || result == "timeout"
	default:
		if code, err := getInt32Property(ctx, obj, serviceIface, "ExecMainStatus"); err == nil {
			c := int(code)
			out.ExitCode = &c
		}
		if result, err := getStringProperty(ctx, obj, serviceIface, "Result"); err == nil {
			out.TimedOut = result == "exceed-runtime-max" || result == "watchdog" || result == "timeout"
		}
	}
	return out, nil
}

func getProperty(ctx context.Context, obj dbus.BusObject, iface, name string) (dbus.Variant, error) {
	var v dbus.Variant
	call := obj.CallWithContext(ctx, propertiesIface+".Get", 0, iface, name)
	if err := call.Store(&v); err != nil {
		return dbus.Variant{}, fmt.Errorf("get %s.%s: %w", iface, name, err)
	}
	return v, nil
}

func getStringProperty(ctx context.Context, obj dbus.BusObject, iface, name string) (string, error) {
	v, err := getProperty(ctx, obj, iface, name)
	if err != nil {
		return "", err
	}
	s, ok := v.Value().(string)
	if !ok {
		return "", fmt.Errorf("%s.%s is not a string", iface, name)
	}
	return s, nil
}

func getUint32Property(ctx context.Context, obj dbus.BusObject, iface, name string) (uint32, error) {
	v, err := getProperty(ctx, obj, iface, name)
	if err != nil {
		return 0, err
	}
	n, ok := v.Value().(uint32)
	if !ok {
		return 0, fmt.Errorf("%s.%s is not a uint32", iface, name)
	}
	return n, nil
}

func getInt32Property(ctx context.Context, obj dbus.BusObject, iface, name string) (int32, error) {
	v, err := getProperty(ctx, obj, iface, name)
	if err != nil {
		return 0, err
	}
	n, ok := v.Value().(int32)
	if !ok {
		return 0, fmt.Errorf("%s.%s is not an int32", iface, name)
	}
	return n, nil
}

// processIdentity names pid: its start time in clock ticks since boot, and
// the boot, read from the kernel exactly as adapters/claude reads them for
// the payload's own process, but for an arbitrary pid instead of self.
func processIdentity(pid int) (contract.EventPayloadStageRunStartedProcess, error) {
	var out contract.EventPayloadStageRunStartedProcess
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return out, fmt.Errorf("process identity: %w", err)
	}
	// The command name, in parentheses, may hold spaces: the fields are counted
	// from behind it, where the third one starts; the start time is the 22nd.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 20 {
		return out, errors.New("process identity: unreadable /proc/<pid>/stat")
	}
	start, err := strconv.Atoi(fields[19])
	if err != nil {
		return out, fmt.Errorf("process identity: %w", err)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return out, fmt.Errorf("process identity: %w", err)
	}
	return contract.EventPayloadStageRunStartedProcess{
		Pid: pid, PidStartTime: start, BootID: strings.TrimSpace(string(boot)),
	}, nil
}
