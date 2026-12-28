package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/internal/fakebin"
)

// fakeGit puts a git on PATH that runs script, so a test decides how git ends.
func fakeGit(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := fakebin.Write(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestARunEndedBySignalOrTimeoutIsKilledAndAnExitIsNot(t *testing.T) {
	fakeGit(t, `kill -KILL $$`)
	if _, err := Run(t.Context(), Options{}, t.TempDir(), "status"); !errors.Is(err, ErrKilled) || errors.Is(err, ErrStalled) {
		t.Fatalf("signaled git: %v, want ErrKilled alone", err)
	}
	fakeGit(t, `exec sleep 30`)
	const window = 100 * time.Millisecond
	_, err := Run(t.Context(), Options{Timeout: window}, t.TempDir(), "status")
	if !errors.Is(err, ErrStalled) || !errors.Is(err, ErrKilled) {
		t.Fatalf("silent git: %v, want ErrStalled and ErrKilled", err)
	}
	if !strings.Contains(err.Error(), "status") || !strings.Contains(err.Error(), window.String()) {
		t.Errorf("stall should name the subcommand and window: %v", err)
	}
	fakeGit(t, `exit 128`)
	_, err = Run(t.Context(), Options{Timeout: time.Minute}, t.TempDir(), "status")
	if err == nil || errors.Is(err, ErrKilled) || errors.Is(err, ErrStalled) {
		t.Fatalf("git exiting 128: %v, want an error that is not ErrKilled", err)
	}
}

func TestACancelledCallerIsNotKilled(t *testing.T) {
	fakeGit(t, `exec sleep 30`)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := Run(ctx, Options{Timeout: time.Minute}, t.TempDir(), "status")
	if err == nil || errors.Is(err, ErrKilled) || errors.Is(err, ErrStalled) {
		t.Fatalf("cancelled git: %v, want an error that is not ErrKilled", err)
	}
}
