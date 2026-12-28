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

func turnEnvironmentJob(t *testing.T) contract.Job {
	t.Helper()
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
	return job
}

// A turn points the CLI at a config directory of the run's own, never the account's home, and starts it in the run's
// workspace; the account token and the temp directory are not the adapter's to set (the worker passes the process
// the one and the host the other).
func TestATurnRunsTheCLIInTheRunsOwnConfigDirectory(t *testing.T) {
	job := turnEnvironmentJob(t)
	run, workspace := string(job.Paths.RunDir), string(job.Paths.Workspace)
	planned, err := New().Turn(worker.Invocation{Job: job})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(run, "cli"), "PWD=" + workspace}
	if got := planned.Env(); !slices.Equal(got, want) || planned.Workspace() != workspace {
		t.Errorf("turn environment %v in %s, want %v in %s", got, planned.Workspace(), want, workspace)
	}
}

// A writable job outside a repository can still need background work, such as a long render.
func TestOnlyWritableRepoTurnsDisableBackgroundTasks(t *testing.T) {
	job := turnEnvironmentJob(t)
	job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRw}
	nonRepo := job
	nonRepo.WorkspaceKind, nonRepo.Repos = contract.WorkspaceKindDir, nil
	want := []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(string(job.Paths.RunDir), "cli"), "PWD=" + string(job.Paths.Workspace)}
	other, err := New().Turn(worker.Invocation{Job: nonRepo})
	if err != nil {
		t.Fatal(err)
	}
	if got := other.Env(); !slices.Equal(got, want) {
		t.Errorf("non-repo rw environment %v, want %v", got, want)
	}

	job.WorkspaceKind = contract.WorkspaceKindRwMain
	job.Dev = &contract.DevSpec{}
	repo, err := New().Turn(worker.Invocation{Job: job})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(repo.Env(), "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1") {
		t.Error("writable repo turn left background tasks enabled")
	}
}
