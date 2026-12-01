package claudecli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/worker"
)

// Limits are the watchdogs of one CLI process.
type Limits struct {
	// Wall bounds the process from its start, Stall the silence between two
	// events before the terminal one, ExitGrace its life after that one, and
	// StopGrace how long it may take to go once told to.
	Wall, Stall, ExitGrace, StopGrace time.Duration
}

// Supervise runs cmd to its end and ends it, with everything in its process
// group, when a watchdog fires or ctx ends. It returns the watchdog that did. An
// error means there is no finished process to report on: none was started, or it
// could not be waited for. A process that was started is reaped either way.
func Supervise(ctx context.Context, cmd *exec.Cmd, events *Stream, bounds Limits) (worker.Watchdog, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	events.Start(time.Now())
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	group := cmd.Process.Pid
	for {
		at, cause := events.Deadline(bounds)
		if !time.Now().Before(at) {
			select {
			case err := <-done:
				return "", ended(group, err)
			default:
				return cause, ended(group, stop(group, done, bounds.StopGrace))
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
			return "", ended(group, stop(group, done, bounds.StopGrace/2))
		case <-events.Activity():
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

// ExitCode is a process's status, 128 plus the signal's number for one a
// signal ended, as shells report it.
func ExitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}
