package podman

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// scratchJob is a minimal rw-main job declaring no scratch; withScratch sets job.Dev.ScratchMiB.
// Its argv-building functions never check the image's digest pin, so a plain fake ref does.
func scratchJob() contract.Job {
	return contract.Job{
		WorkspaceKind: contract.WorkspaceKindRwMain,
		Paths: contract.JobPaths{
			Workspace: "/workspaces/run",
			RunDir:    "/runs/run",
		},
		Spec: contract.JobSpec{
			Agent: &contract.AgentSpec{Image: "agent-image"},
			Check: &contract.CheckSpec{Image: "toolchain-image"},
		},
		Dev: &contract.DevSpec{CheckArgv: []string{"make", "check"}},
	}
}

func withScratch(job contract.Job, mib int) contract.Job {
	job.Dev.ScratchMiB = &mib
	return job
}

func TestDevTMPDIRPointsAtScratchOnlyWhenDeclared(t *testing.T) {
	job := scratchJob()
	if got := checkTMPDIR(job); got != "/tmp" {
		t.Errorf("checkTMPDIR with no scratch declared = %q, want /tmp", got)
	}
	if got := agentTMPDIR(job); got != "/tmp" {
		t.Errorf("agentTMPDIR with no scratch declared = %q, want /tmp", got)
	}
	scratch := withScratch(job, 1024)
	if got := checkTMPDIR(scratch); got != "/scratch" {
		t.Errorf("checkTMPDIR with scratch declared = %q, want /scratch", got)
	}
	if got := agentTMPDIR(scratch); got != "/scratch" {
		t.Errorf("agentTMPDIR with scratch declared = %q, want /scratch", got)
	}
	// agentTMPDIR only applies to an rw-main run: a read-only run never mounts /scratch, even if
	// its job somehow carried a Dev block with ScratchMiB set.
	ro := scratch
	ro.WorkspaceKind = contract.WorkspaceKindRoMain
	if got := agentTMPDIR(ro); got != "/tmp" {
		t.Errorf("agentTMPDIR of a non rw-main job = %q, want /tmp", got)
	}
}

func TestCheckArgsPointTMPDIRAtScratchWhenDeclared(t *testing.T) {
	job := withScratch(scratchJob(), 1024)
	create := checkCreateArgs("faro-check", job, localPlan(job))
	if !hasOption(create, "--tmpfs", "/scratch:size=1024m,mode=1777") {
		t.Errorf("create args %q, want a 1024m /scratch tmpfs", create)
	}
	exec := checkExecArgs("faro-check", job)
	if !hasOption(exec, "--env", "TMPDIR=/scratch") {
		t.Errorf("exec args %q, want TMPDIR=/scratch", exec)
	}
}

func TestCheckArgsKeepTMPDIRAtTmpWithoutScratch(t *testing.T) {
	job := scratchJob()
	create := checkCreateArgs("faro-check", job, localPlan(job))
	if hasTmpfsPrefix(create, "/scratch:") {
		t.Errorf("create args %q, want no /scratch tmpfs", create)
	}
	exec := checkExecArgs("faro-check", job)
	if !hasOption(exec, "--env", "TMPDIR=/tmp") {
		t.Errorf("exec args %q, want TMPDIR=/tmp", exec)
	}
}

func TestCreateArgsPointTMPDIRAndGOTMPDIRAtScratchWhenDeclared(t *testing.T) {
	job := withScratch(scratchJob(), 2048)
	args := createArgs("faro-run", job)
	if !hasOption(args, "--tmpfs", "/scratch:size=2048m,mode=1777") {
		t.Errorf("create args %q, want a 2048m /scratch tmpfs", args)
	}
	if !hasOption(args, "--env", "TMPDIR=/scratch") || !hasOption(args, "--env", "GOTMPDIR=/scratch") {
		t.Errorf("create args %q, want TMPDIR and GOTMPDIR at /scratch", args)
	}
}

func TestCreateArgsKeepTMPDIRAndGOTMPDIRAtTmpWithoutScratch(t *testing.T) {
	job := scratchJob()
	args := createArgs("faro-run", job)
	if !hasOption(args, "--env", "TMPDIR=/tmp") || !hasOption(args, "--env", "GOTMPDIR=/tmp") {
		t.Errorf("create args %q, want TMPDIR and GOTMPDIR at /tmp", args)
	}
	if hasTmpfsPrefix(args, "/scratch:") {
		t.Errorf("create args %q, want no /scratch tmpfs", args)
	}
}

// fakeTurn is the minimal worker.Turn turnExecArgs needs: its own workdir, env and command.
type fakeTurn struct{ workspace string }

func (f fakeTurn) Command() []string { return []string{"claude", "--print"} }
func (f fakeTurn) Env() []string     { return []string{"CLAUDE_CONFIG_DIR=/runs/run/cli"} }
func (f fakeTurn) Inherit() []string { return nil }
func (f fakeTurn) Workspace() string { return f.workspace }
func (f fakeTurn) Mounts() []string  { return nil }
func (f fakeTurn) Run(context.Context, *exec.Cmd) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, nil
}

func TestTurnExecArgsPointTMPDIRAtScratchWhenDeclared(t *testing.T) {
	job := withScratch(scratchJob(), 4096)
	secrets := []worker.Secret{{Name: "CLAUDE_CODE_OAUTH_TOKEN", Value: "x"}}
	args := turnExecArgs("faro-run", job, fakeTurn{workspace: "/workspaces/run"}, secrets)
	if !hasOption(args, "--env", "TMPDIR=/scratch") {
		t.Errorf("exec args %q, want TMPDIR=/scratch", args)
	}
	if !slices.Contains(args, "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Errorf("exec args %q, want the secret's bare name", args)
	}
	if slices.Contains(args, "CLAUDE_CODE_OAUTH_TOKEN=x") {
		t.Errorf("exec args %q carry the secret's value", args)
	}
}

func TestTurnExecArgsKeepTMPDIRAtTmpWithoutScratch(t *testing.T) {
	job := scratchJob()
	args := turnExecArgs("faro-run", job, fakeTurn{workspace: "/workspaces/run"}, nil)
	if !hasOption(args, "--env", "TMPDIR=/tmp") {
		t.Errorf("exec args %q, want TMPDIR=/tmp", args)
	}
}

// hasOption reports whether args holds flag immediately followed by value.
func hasOption(args []string, flag, value string) bool {
	for i, a := range args {
		if a == flag && i+1 < len(args) && args[i+1] == value {
			return true
		}
	}
	return false
}

// hasTmpfsPrefix reports whether args holds a --tmpfs value starting with prefix.
func hasTmpfsPrefix(args []string, prefix string) bool {
	for i, a := range args {
		if a == "--tmpfs" && i+1 < len(args) && strings.HasPrefix(args[i+1], prefix) {
			return true
		}
	}
	return false
}
