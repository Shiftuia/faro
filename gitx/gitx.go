// Package gitx runs git with none of the host's, the user's or the daemon's
// own configuration, under a bounded timeout (ADR 0031): no hooks, no prompt,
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
	"syscall"
	"time"
)

// Options configures one call. Helper names git's only configured credential
// helper for the call, explicit and never combined with any other; empty
// supplies none. Env adds extra variables to the process environment, for
// example GIT_INDEX_FILE, never a GIT_* one already stripped from the
// ambient environment. Timeout bounds the call; zero leaves only ctx.
type Options struct {
	Timeout time.Duration
	Helper  string
	Env     []string
}

// ErrKilled marks a git that a signal ended or that outlived its time limit: no
// verdict of git's own, so a caller may treat it as the host's trouble and run again.
// A git that exited with a status never carries it.
var ErrKilled = errors.New("gitx: git was killed or timed out")

// Run runs git in dir and returns its stdout, populated whether or not git
// succeeds: a rejected push's --porcelain report matters on failure too.
func Run(ctx context.Context, opts Options, dir string, args ...string) ([]byte, error) {
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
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
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if killed(ctx, err) {
			err = fmt.Errorf("%w: %w", ErrKilled, err)
		}
		return stdout.Bytes(), fmt.Errorf("gitx: git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// killed reports an end by a signal or by the call's own time limit; the caller's cancel is neither.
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
