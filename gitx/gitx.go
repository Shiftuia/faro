// Package gitx runs git with none of the host's, the user's or the daemon's
// own configuration, ended when it stops making progress (ADR 0031): no hooks, no prompt,
// replacement refs and background maintenance off, so a caller's git calls
// read and write exactly what their arguments name. It depends on nothing but
// the standard library.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Options configures one call. Helper names git's only configured credential
// helper for the call, explicit and never combined with any other; empty
// supplies none. Env adds extra variables to the process environment, for
// example GIT_INDEX_FILE, never a GIT_* one already stripped from the
// ambient environment. Timeout is how long git may make no progress, never how
// long it may run, so a slow git on a loaded host is left alone; zero leaves
// only ctx.
type Options struct {
	Timeout time.Duration
	Helper  string
	Env     []string
}

// ErrKilled marks a git that a signal ended, that stalled or that outlived its
// caller's deadline: no verdict of git's own, so a caller may treat it as the
// host's trouble and run again. A git that exited with a status never carries it.
var ErrKilled = errors.New("gitx: git was killed or timed out")

// ErrStalled marks the ErrKilled of a git that made no progress for its whole window.
var ErrStalled = fmt.Errorf("%w: stalled", ErrKilled)

// Run runs git in dir and returns its stdout, populated whether or not git
// succeeds: a rejected push's --porcelain report matters on failure too.
func Run(ctx context.Context, opts Options, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// Replacement refs would substitute other bytes under a commit. The upkeep
	// a fetch starts would prune registrations of worktrees that are not the
	// run's. A new worktree's link is moved after git writes it, so it must be
	// absolute.
	full := []string{
		"--no-replace-objects", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "worktree.useRelativePaths=false",
	}
	if opts.Helper != "" {
		// Cleared first: the explicit helper is the only one git consults.
		full = append(full, "-c", "credential.helper=", "-c", "credential.helper="+opts.Helper)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	cmd.Env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	cmd.Env = append(cmd.Env, opts.Env...)
	// Asked to end, git removes its lock files. A killed one leaves them, and a
	// ref's lock stops every later fetch.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	// A git that does not end, or a child that outlives it, must not hold the call.
	cmd.WaitDelay = time.Second
	var written atomic.Int64
	stdout, stderr := counted{total: &written}, counted{total: &written}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Start()
	if err == nil {
		done := make(chan struct{})
		if opts.Timeout > 0 {
			stall := fmt.Errorf("%w: no progress for %s", ErrStalled, opts.Timeout)
			go watch(cmd.Process.Pid, opts.Timeout, &written, done, func() { cancel(stall) })
		}
		err = cmd.Wait()
		close(done)
	}
	if err != nil {
		switch cause := context.Cause(ctx); {
		case errors.Is(cause, ErrStalled):
			err = fmt.Errorf("%w: %w", cause, err)
		case killed(ctx, err):
			err = fmt.Errorf("%w: %w", ErrKilled, err)
		}
		return stdout.buf.Bytes(), fmt.Errorf("gitx: git %s: %w: %s", subcommand(args), err, strings.TrimSpace(stderr.buf.String()))
	}
	return stdout.buf.Bytes(), nil
}

// counted is one of git's output streams, its bytes added to total as they arrive. The buffer is a field, not
// embedded, so that no copy reaches it past Write.
type counted struct {
	buf   bytes.Buffer
	total *atomic.Int64
}

func (c *counted) Write(p []byte) (int, error) {
	c.total.Add(int64(len(p)))
	return c.buf.Write(p)
}

// watch calls stall once pid's tree has made no progress for window, unless done closes first.
func watch(pid int, window time.Duration, written *atomic.Int64, done <-chan struct{}, stall func()) {
	tick := time.NewTicker(max(window/samplesPerWindow, time.Millisecond))
	defer tick.Stop()
	p := progress{window: window, since: time.Now()}
	for {
		select {
		case <-done:
			return
		case now := <-tick.C:
			if p.stalled(now, sampleTree(pid, written.Load())) {
				stall()
				return
			}
		}
	}
}

// subcommand is the command args run, past git's own options before it.
func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c":
			i++
		case !strings.HasPrefix(args[i], "-"):
			return args[i]
		}
	}
	return ""
}

// killed reports an end by a signal or by the caller's deadline; the caller's cancel is neither.
func killed(ctx context.Context, err error) bool {
	// Run's cancel ends git by SIGTERM, which would otherwise read as a signal.
	if errors.Is(ctx.Err(), context.Canceled) {
		return false
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return true
		}
	}
	return errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, exec.ErrWaitDelay)
}
