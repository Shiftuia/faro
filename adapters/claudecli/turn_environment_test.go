package claudecli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// A turn points the CLI at a config directory of the run's own, never the account's home, and starts it in the run's
// workspace; the account token and the temp directory are not the adapter's to set (the worker passes the process
// the one and the host the other).
func TestATurnRunsTheCLIInTheRunsOwnConfigDirectory(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/examples/command.start-job.json")
	if err != nil {
		t.Fatal(err)
	}
	var example struct {
		Instance struct {
			Payload contract.CommandPayloadStartJob
		}
	}
	if err := json.Unmarshal(raw, &example); err != nil {
		t.Fatal(err)
	}
	job := example.Instance.Payload.Job
	run, workspace := t.TempDir(), t.TempDir()
	job.Paths.RunDir, job.Paths.Workspace = contract.AbsPath(run), contract.AbsPath(workspace)
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: strictStreamSession}

	planned, err := New().Turn(worker.Invocation{Job: job})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(run, "cli"), "PWD=" + workspace}
	if got := planned.Env(); !slices.Equal(got, want) || planned.Workspace() != workspace {
		t.Errorf("turn environment %v in %s, want %v in %s", got, planned.Workspace(), want, workspace)
	}
}
