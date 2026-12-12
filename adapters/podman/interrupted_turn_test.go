package podman

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// turnEndedByItsContext is a planned turn whose exec client ends with the turn's own context, as a cancelled one does.
type turnEndedByItsContext struct{}

func (turnEndedByItsContext) Command() []string { return []string{"claude"} }
func (turnEndedByItsContext) Env() []string     { return nil }
func (turnEndedByItsContext) Inherit() []string { return nil }
func (turnEndedByItsContext) Workspace() string { return "/workspace" }
func (turnEndedByItsContext) Mounts() []string  { return nil }
func (turnEndedByItsContext) Run(ctx context.Context, _ *exec.Cmd) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, ctx.Err()
}

// A cancelled turn removes its run's container and marks it ended for every later turn. Only a confirmed removal
// returns the context's own error, which the worker reads as a clean interruption; a refused removal returns that
// refusal alone, never joined onto the cancellation, so an in-container process that may still run is never taken
// for a clean stop (INV-3).
func TestACancelledTurnIsCleanOnlyOnceItsContainerRemovalIsConfirmed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		podman  string
		removed bool
	}{
		{"removal confirmed", "/bin/true", true},
		{"removal refused", "/bin/false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := contract.Job{StageRunID: "0193a1b2-c3d4-7e5f-8a9b-0000000000c1"}
			r := New(Settings{Executable: tc.podman, Environ: []string{}})
			r.containers[job.StageRunID] = &container{name: runName(job.StageRunID)}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := r.runTurn(ctx, runName(job.StageRunID), job, turnEndedByItsContext{}, nil)
			if got := errors.Is(err, context.Canceled); got != tc.removed {
				t.Errorf("turn error %v reads as a clean cancellation: %t, want %t", err, got, tc.removed)
			}
			var exitErr *exec.ExitError
			if !tc.removed && !errors.As(err, &exitErr) {
				t.Errorf("turn error %v lacks the refused removal", err)
			}
			if _, err := r.ensure(t.Context(), job, nil); !errors.Is(err, worker.ErrRefused) {
				t.Errorf("a later turn reaches the interrupted run's container: %v, want %v", err, worker.ErrRefused)
			}
		})
	}
}
