package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	if _, err := Run(context.Background(), Options{}, t.TempDir(), "status"); !errors.Is(err, ErrKilled) {
		t.Fatalf("signaled git: %v, want ErrKilled", err)
	}
	fakeGit(t, `exec sleep 30`)
	if _, err := Run(context.Background(), Options{Timeout: 100 * time.Millisecond}, t.TempDir(), "status"); !errors.Is(err, ErrKilled) {
		t.Fatalf("timed-out git: %v, want ErrKilled", err)
	}
	fakeGit(t, `exit 128`)
	if _, err := Run(context.Background(), Options{}, t.TempDir(), "status"); err == nil || errors.Is(err, ErrKilled) {
		t.Fatalf("git exiting 128: %v, want an error that is not ErrKilled", err)
	}
}

func TestACancelledCallerIsNotKilled(t *testing.T) {
	fakeGit(t, `exec sleep 30`)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := Run(ctx, Options{Timeout: time.Minute}, t.TempDir(), "status"); err == nil || errors.Is(err, ErrKilled) {
		t.Fatalf("cancelled git: %v, want an error that is not ErrKilled", err)
	}
}
