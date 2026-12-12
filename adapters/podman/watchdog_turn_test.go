package podman

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// turnEndedByItsExitGrace is a planned turn its exit grace ended after its terminal event, its context still live.
type turnEndedByItsExitGrace struct{ fakeTurn }

func (turnEndedByItsExitGrace) Run(context.Context, *exec.Cmd) (worker.InvocationResult, error) {
	return worker.InvocationResult{Watchdog: worker.WatchdogExitGrace, TerminalEvent: true}, nil
}

// A turn a watchdog ended removes its run's container, since what it started inside may outlive the exec client.
// A confirmed removal keeps the turn's own outcome; a refused one is returned with it, the one evidence that the
// in-container process may still run (INV-3). Either way no later turn reuses or recreates the container.
func TestAWatchdogEndedTurnSurfacesARefusedContainerRemoval(t *testing.T) {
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

			got, err := r.runTurn(t.Context(), runName(job.StageRunID), job, turnEndedByItsExitGrace{}, nil)
			var exitErr *exec.ExitError
			if tc.refused && !errors.As(err, &exitErr) {
				t.Errorf("turn error %v lacks the refused removal", err)
			}
			if !tc.refused && (err != nil || got.Watchdog != worker.WatchdogExitGrace || !got.TerminalEvent) {
				t.Errorf("turn = (%+v, %v), want its own exit grace outcome", got, err)
			}
			if _, err := r.ensure(t.Context(), job, nil); !errors.Is(err, worker.ErrRefused) {
				t.Errorf("a later turn reaches the interrupted run's container: %v, want %v", err, worker.ErrRefused)
			}
		})
	}
}
