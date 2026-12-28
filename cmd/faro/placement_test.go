package main

import (
	"context"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// named is a sandbox that answers with the name it was built as, in the exit code's place.
type named string

func (n named) RunCommand(context.Context, worker.CommandSpec) (worker.CommandResult, error) {
	return worker.CommandResult{Signal: (*string)(&n)}, nil
}

func placed(t *testing.T, sandbox worker.Sandbox, placement *contract.Key) string {
	t.Helper()
	var job contract.Job
	job.Placement = placement
	got, err := sandbox.RunCommand(t.Context(), worker.CommandSpec{Job: job})
	if err != nil {
		return err.Error()
	}
	return *got.Signal
}

func TestACheckRunsInTheSandboxItsPlacementNames(t *testing.T) {
	host, mini, other := contract.Key("host"), contract.Key("mini"), contract.Key("gone")
	sandbox := placedSandbox{host: named("host sandbox"), nodes: map[string]string{"mini": "mini-lan"},
		node: func(alias string) worker.Sandbox { return named("node " + alias) }}
	for _, tc := range []struct {
		placement *contract.Key
		want      string
	}{
		{nil, "host sandbox"}, {&host, "host sandbox"}, {&mini, "node mini-lan"},
		{&other, `faro: placement "gone" names no configured node`},
	} {
		if got := placed(t, sandbox, tc.placement); got != tc.want {
			t.Errorf("placement %v ran in %q, want %q", tc.placement, got, tc.want)
		}
	}
}

// With no node configured a check still follows its placement: one admitted on a node since removed fails
// to spawn, never running on the host.
func TestWithoutNodesAHostCheckRunsOnTheHostAndANodeOneFailsToSpawn(t *testing.T) {
	sandbox := newPlacedSandbox(named("host sandbox"), nil, 0)
	gone := contract.Key("mini")
	if got := placed(t, sandbox, nil); got != "host sandbox" {
		t.Errorf("an unplaced check ran in %q, want the host's", got)
	}
	if got := placed(t, sandbox, &gone); got != `faro: placement "mini" names no configured node` {
		t.Errorf("a check placed on a removed node got %q, want a spawn failure", got)
	}
	if got := newPlacedSandbox(nil, nil, 0); got != nil {
		t.Errorf("sandbox %v, want none where the platform has none", got)
	}
}
