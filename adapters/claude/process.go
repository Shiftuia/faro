package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// limits are the watchdogs of one CLI process.
type limits struct {
	// wall bounds the process from its start, stall the silence between two events
	// before the terminal one, exitGrace its life after that one, and stopGrace how
	// long it may take to go once told to.
	wall, stall, exitGrace, stopGrace time.Duration
}

// supervise runs cmd to its end and ends it, with everything in its process
// group, when a watchdog fires or ctx ends. It returns the watchdog that did. An
// error means there is no finished process to report on: none was started, or it
// could not be waited for. A process that was started is reaped either way.
func supervise(ctx context.Context, cmd *exec.Cmd, events *stream, bounds limits) (worker.Watchdog, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	events.start(time.Now())
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	group := cmd.Process.Pid
	for {
		at, cause := events.deadline(bounds)
		if !time.Now().Before(at) {
			select {
			case err := <-done:
				return "", ended(group, err)
			default:
				return cause, ended(group, stop(group, done, bounds.stopGrace))
			}
		}
		timer := time.NewTimer(time.Until(at))
		select {
		case err := <-done:
			timer.Stop()
			return "", ended(group, err)
		case <-ctx.Done():
			// The unit is being stopped, and kills the payload after the same grace:
			// half of it is kept for writing down what the process left.
			timer.Stop()
			return "", ended(group, stop(group, done, bounds.stopGrace/2))
		case <-events.activity:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// stop asks the process group to end and kills it after grace. It returns what
// waiting for the process returned.
func stop(group int, done <-chan error, grace time.Duration) error {
	_ = syscall.Kill(-group, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
	}
	_ = syscall.Kill(-group, syscall.SIGKILL)
	return <-done
}

// ended kills what a reaped process left behind in its group, and keeps of the
// error of waiting for it only what makes its report incomplete: its own status
// does not, and neither do streams something else held open.
func ended(group int, err error) error {
	// The group is usually empty by now, which is no error.
	_ = syscall.Kill(-group, syscall.SIGKILL)
	var status *exec.ExitError
	if errors.As(err, &status) || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

// exitCode is a process's status, 128 plus the signal's number for one a signal
// ended, as shells report it.
func exitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}

// Identity names the calling process: its pid, its start time in clock ticks
// since boot, and the boot.
func (r *Runner) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	var out contract.EventPayloadStageRunStartedProcess
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return out, fmt.Errorf("claude: process identity: %w", err)
	}
	// The command name, in parentheses, may hold spaces: the fields are counted
	// from behind it, where the third one starts; the start time is the 22nd.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 20 {
		return out, errors.New("claude: process identity: unreadable /proc/self/stat")
	}
	start, err := strconv.Atoi(fields[19])
	if err != nil {
		return out, fmt.Errorf("claude: process identity: %w", err)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return out, fmt.Errorf("claude: process identity: %w", err)
	}
	return contract.EventPayloadStageRunStartedProcess{
		Pid: os.Getpid(), PidStartTime: start, BootID: strings.TrimSpace(string(boot)),
	}, nil
}

func compact(raw []byte) (string, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return "", err
	}
	return out.String(), nil
}
