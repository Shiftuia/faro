// Package livewait bounds the acceptance suites' waits for "eventually X
// happens". Real time only bounds liveness there: a wait polls state or a
// signal and returns as soon as X happens, so a generous bound costs nothing
// when green and keeps a busy shared host from turning a slow success into a
// failure. Timing that is itself the behaviour under test does not use it.
package livewait

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// DefaultSeconds is the bound when Env is unset.
const DefaultSeconds = 90

// Env overrides DefaultSeconds in whole seconds.
const Env = "FARO_TEST_WAIT_S"

// Interval is the polling period of Until.
const Interval = 15 * time.Millisecond

// Bound is the give-up limit for one wait.
func Bound(t testing.TB) time.Duration {
	t.Helper()
	bound, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return bound
}

// FromEnv is Bound for code that runs before any test, such as TestMain.
func FromEnv() (time.Duration, error) {
	raw := os.Getenv(Env)
	if raw == "" {
		return DefaultSeconds * time.Second, nil
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return 0, fmt.Errorf("%s=%q: want a positive whole number of seconds", Env, raw)
	}
	return time.Duration(seconds) * time.Second, nil
}

// Context bounds a real child process or call the test only needs to end. It
// is cancelled when the test ends.
func Context(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), Bound(t))
	t.Cleanup(cancel)
	return ctx
}

// Detached is Context for cleanups, which run after the test's own context
// has ended.
func Detached(t testing.TB) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), Bound(t))
}

// Until polls probe until it holds and fails the test naming what it waited
// for.
func Until(t testing.TB, what string, probe func() bool) {
	t.Helper()
	if !Poll(t.Context(), Bound(t), probe) {
		t.Fatalf("timed out after %s waiting for %s", Bound(t), what)
	}
}

// Poll polls probe until it holds, ctx ends or limit passes, and reports
// whether it held. It suits waits whose failure the caller reports itself.
func Poll(ctx context.Context, limit time.Duration, probe func() bool) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for !probe() {
		select {
		case <-ctx.Done():
			return probe()
		case <-ticker.C:
		}
	}
	return true
}

// Recv waits for one value on ch; detail, when set, runs only on failure.
func Recv[T any](t testing.TB, ch <-chan T, what string, detail func() string) T {
	t.Helper()
	bound := Bound(t)
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		extra := ""
		if detail != nil {
			extra = "\n" + detail()
		}
		t.Fatalf("timed out after %s waiting for %s%s", bound, what, extra)
	}
	var zero T
	return zero
}
