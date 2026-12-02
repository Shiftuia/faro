package main

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"
)

// defaultLiveWaitS bounds every wait for "eventually X happens" in this
// package. Real time only bounds liveness: the waits poll state or signals and
// return as soon as X happens, so a generous bound costs nothing when green and
// keeps a busy shared host from turning a slow success into a failure.
const defaultLiveWaitS = 90

// liveWaitEnv overrides defaultLiveWaitS in whole seconds.
const liveWaitEnv = "FARO_TEST_WAIT_S"

func liveWait(t testing.TB) time.Duration {
	t.Helper()
	raw := os.Getenv(liveWaitEnv)
	if raw == "" {
		return defaultLiveWaitS * time.Second
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		t.Fatalf("%s=%q: want a positive whole number of seconds", liveWaitEnv, raw)
	}
	return time.Duration(seconds) * time.Second
}

// liveContext bounds a real child process or call the test only needs to end.
func liveContext(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), liveWait(t))
	t.Cleanup(cancel)
	return ctx
}

// eventually polls probe until it holds and fails with what it waited for.
func eventually(t testing.TB, what string, probe func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), liveWait(t))
	defer cancel()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for !probe() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out after %s waiting for %s", liveWait(t), what)
		case <-ticker.C:
		}
	}
}

// received waits for one value on ch; detail runs only on failure.
func received[T any](t testing.TB, ch <-chan T, what string, detail func() string) T {
	t.Helper()
	timer := time.NewTimer(liveWait(t))
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		extra := ""
		if detail != nil {
			extra = "\n" + detail()
		}
		t.Fatalf("timed out after %s waiting for %s%s", liveWait(t), what, extra)
	}
	var zero T
	return zero
}
