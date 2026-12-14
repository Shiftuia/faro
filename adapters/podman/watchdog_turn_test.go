package podman

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// turnEndedByAWatchdog is a planned turn a watchdog ended, its context still live, with whatever outcome got carries.
type turnEndedByAWatchdog struct {
	fakeTurn
	got worker.InvocationResult
}

func (f turnEndedByAWatchdog) Run(context.Context, *exec.Cmd) (worker.InvocationResult, error) {
	return f.got, nil
}

// terminalResult is a turn that reached its terminal event with a valid result, then outlived its exit grace.
func terminalResult() worker.InvocationResult {
	return worker.InvocationResult{
		Watchdog:      worker.WatchdogExitGrace,
		TerminalEvent: true,
		Result:        &contract.EventPayloadStageRunEndedResult{RoutingKey: "done"},
	}
}

// killedPodman is a podman whose every command is killed before it can answer, as one starved under IO load is.
func killedPodman(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "podman")
	if err := fakebin.Write(path, []byte("#!/bin/sh\nkill -KILL $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// captureWarnings sends the default logger's warnings to a buffer until the test ends.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &out
}

// A turn that came to its terminal result keeps it whatever its container's removal answers: the result is the
// turn's outcome and the removal the adapter's own housekeeping, so a removal that fails or is killed is a logged
// warning and the container is left to the sweep, never a turn error the worker would class spawn_error.
func TestATerminalResultSurvivesAFailedContainerRemoval(t *testing.T) {
	for _, tc := range []struct {
		name   string
		podman func(*testing.T) string
		warned bool
	}{
		{"removal confirmed", func(*testing.T) string { return "/bin/true" }, false},
		{"removal refused", func(*testing.T) string { return "/bin/false" }, true},
		{"removal killed", killedPodman, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureWarnings(t)
			job := contract.Job{StageRunID: "0193a1b2-c3d4-7e5f-8a9b-0000000000c3"}
			name := runName(job.StageRunID)
			r := New(Settings{Executable: tc.podman(t), Environ: []string{}})
			r.containers[job.StageRunID] = &container{name: name}
			want := terminalResult()

			got, err := r.runTurn(t.Context(), name, job, turnEndedByAWatchdog{got: want}, nil)
			if err != nil {
				t.Fatalf("turn error %v, want the terminal result kept", err)
			}
			if got.Result != want.Result || !got.TerminalEvent || got.Watchdog != worker.WatchdogExitGrace {
				t.Errorf("turn = %+v, want its own terminal result %+v", got, want)
			}
			logged := logs.String()
			warned := strings.Contains(logged, "level=WARN") &&
				(strings.Contains(logged, name) || strings.Contains(logged, string(job.StageRunID)))
			if warned != tc.warned {
				t.Errorf("a warning naming the run logged: %t, want %t; logs:\n%s", warned, tc.warned, logged)
			}
			if _, err := r.ensure(t.Context(), job, nil); !errors.Is(err, worker.ErrRefused) {
				t.Errorf("a later turn reaches the interrupted run's container: %v, want %v", err, worker.ErrRefused)
			}
		})
	}
}

// A watchdog-ended turn with no terminal result still removes its run's container, since what it started inside
// may outlive the exec client. A confirmed removal keeps the turn's own outcome; a refused one is returned with it,
// the one evidence that the in-container process may still run (INV-3). Either way no later turn reuses or
// recreates the container.
func TestAWatchdogEndedTurnWithoutAResultSurfacesARefusedContainerRemoval(t *testing.T) {
	for _, tc := range []struct {
		name    string
		podman  string
		refused bool
	}{
		{"removal confirmed", "/bin/true", false},
		{"removal refused", "/bin/false", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := contract.Job{StageRunID: "0193a1b2-c3d4-7e5f-8a9b-0000000000c2"}
			r := New(Settings{Executable: tc.podman, Environ: []string{}})
			r.containers[job.StageRunID] = &container{name: runName(job.StageRunID)}
			stalled := worker.InvocationResult{Watchdog: worker.WatchdogStall}

			got, err := r.runTurn(t.Context(), runName(job.StageRunID), job, turnEndedByAWatchdog{got: stalled}, nil)
			var exitErr *exec.ExitError
			if tc.refused && !errors.As(err, &exitErr) {
				t.Errorf("turn error %v lacks the refused removal", err)
			}
			if !tc.refused && (err != nil || got.Watchdog != worker.WatchdogStall || got.TerminalEvent) {
				t.Errorf("turn = (%+v, %v), want its own stall outcome", got, err)
			}
			if _, err := r.ensure(t.Context(), job, nil); !errors.Is(err, worker.ErrRefused) {
				t.Errorf("a later turn reaches the interrupted run's container: %v, want %v", err, worker.ErrRefused)
			}
		})
	}
}
