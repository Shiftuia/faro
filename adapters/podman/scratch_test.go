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

// TestAgentAndCheckContainersShareOneTMPDIRRule pins that an agent turn's container and a check
// container decide TMPDIR by one rule: for every workspace kind, with and without a declared
// scratch_mib, the check's exec, the agent container's create and a turn's exec carry the same
// TMPDIR, and each container mounts /scratch exactly when that TMPDIR is /scratch. So `make check`
// inside a turn sees the scratch the check stage's own run sees.
func TestAgentAndCheckContainersShareOneTMPDIRRule(t *testing.T) {
	kinds := []contract.WorkspaceKind{
		contract.WorkspaceKindRwMain, contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet,
		contract.WorkspaceKindDir, contract.WorkspaceKindWorkdir,
	}
	for _, kind := range kinds {
		for _, declared := range []bool{false, true} {
			job := scratchJob()
			if declared {
				job = withScratch(job, 2048)
			}
			job.WorkspaceKind = kind
			checkCreate := checkCreateArgs("faro-check", job, localPlan(job))
			check := envValue(checkExecArgs("faro-check", job), "TMPDIR")
			create := createArgs("faro-run", job)
			agent := envValue(create, "TMPDIR")
			turn := envValue(turnExecArgs("faro-run", job, fakeTurn{workspace: "/workspaces/run"}, nil), "TMPDIR")
			if check != agent || agent != turn {
				t.Errorf("%s scratch=%v: TMPDIR check %q, agent create %q, turn exec %q, want one value", kind, declared, check, agent, turn)
			}
			if got, want := hasTmpfsPrefix(checkCreate, "/scratch:"), check == "/scratch"; got != want {
				t.Errorf("%s scratch=%v: check mounts /scratch %v with TMPDIR %q", kind, declared, got, check)
			}
			if got, want := hasTmpfsPrefix(create, "/scratch:"), agent == "/scratch"; got != want {
				t.Errorf("%s scratch=%v: agent container mounts /scratch %v with TMPDIR %q", kind, declared, got, agent)
			}
			if kind == contract.WorkspaceKindRwMain {
				want := "/tmp"
				if declared {
					want = "/scratch"
				}
				if agent != want {
					t.Errorf("rw-main scratch=%v: agent TMPDIR %q, want %q", declared, agent, want)
				}
			}
		}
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

// envValue is the value of the last --env name=value args sets for name, "" when none does: the
// last one is the one podman gives the process.
func envValue(args []string, name string) string {
	value := ""
	for i, a := range args {
		if a == "--env" && i+1 < len(args) {
			if n, v, ok := strings.Cut(args[i+1], "="); ok && n == name {
				value = v
			}
		}
	}
	return value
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
