package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Feed the fake git a line at a time. A silent parent's child does all
// its own I/O, so watching just the parent or its output misses its work.
func TestGitProgressRenewsTheTimeout(t *testing.T) {
	const window = time.Second
	for _, tc := range []struct{ name, script string }{
		{"stdout", "exec cat steps"},
		{"stderr", "exec cat steps >&2"},
		{"silent child", "cat steps > received & wait $!"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "silent child" {
				if _, err := os.ReadFile("/proc/self/io"); err != nil {
					t.Skip("process counters unavailable")
				}
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "steps")
			if err := syscall.Mkfifo(path, 0600); err != nil {
				t.Fatal(err)
			}
			// Keep a reader until the fake opens the FIFO, even on a slow start.
			pipe, err := os.OpenFile(path, os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			fakeGit(t, tc.script)
			ctx, cancel := context.WithTimeout(t.Context(), 30*window)
			defer cancel()
			type result struct {
				out []byte
				err error
			}
			done := make(chan result, 1)
			go func() {
				out, err := Run(ctx, Options{Timeout: window}, dir, "clone")
				done <- result{out, err}
			}()
			const steps = 40
			tick := time.NewTicker(2 * window / steps)
			defer tick.Stop()
			for range steps {
				<-tick.C
				if _, err := pipe.WriteString("step\n"); err != nil {
					t.Fatal(err)
				}
			}
			if err := pipe.Close(); err != nil {
				t.Fatal(err)
			}
			got := <-done
			if got.err != nil {
				t.Fatalf("git making progress across two windows: %v", got.err)
			}
			want := strings.Repeat("step\n", steps)
			if tc.name == "stdout" && string(got.out) != want {
				t.Errorf("stdout = %q, want all %d steps", got.out, steps)
			}
			if tc.name == "silent child" {
				if raw, err := os.ReadFile(filepath.Join(dir, "received")); err != nil || string(raw) != want {
					t.Errorf("child received %q, %v, want all %d steps", raw, err, steps)
				}
			}
		})
	}
}
