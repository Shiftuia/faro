package worker

import (
	"context"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/worker/prepare"
)

// hostEnvironmentTurn plans a turn that inherits RuntimeEnv and records the command the host
// built for it instead of starting it.
type hostEnvironmentTurn struct {
	Runner
	env []string
}

func (r *hostEnvironmentTurn) Turn(Invocation) (Turn, error) { return r, nil }
func (r *hostEnvironmentTurn) Command() []string             { return []string{"claude", "-p"} }
func (r *hostEnvironmentTurn) Env() []string                 { return []string{"CLAUDE_CONFIG_DIR=/run/cli"} }
func (r *hostEnvironmentTurn) Inherit() []string             { return RuntimeEnv }
func (r *hostEnvironmentTurn) Workspace() string             { return "/work" }
func (r *hostEnvironmentTurn) Mounts() []string              { return nil }

func (r *hostEnvironmentTurn) Run(_ context.Context, cmd *exec.Cmd) (InvocationResult, error) {
	r.env = cmd.Env
	return InvocationResult{}, nil
}

// A host turn's CLI gets the environment its turn sets and, of the payload's own, only the names
// the turn inherits: a credential under any other name never reaches the CLI, so the CLI cannot
// echo it into the run's files.
func TestAHostTurnInheritsOnlyTheNamesItsTurnLists(t *testing.T) {
	const canary = "synthetic-worker-credential-canary"
	t.Setenv("FARO_WORKER_CANARY_CREDENTIAL", canary)
	t.Setenv("LANG", "C.UTF-8")
	turn := &hostEnvironmentTurn{}
	in := Invocation{Runner: turn, Env: map[string]string{"TMPDIR": "/run/tmp"}}
	if _, err := (HostProcess{}).Run(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	for _, entry := range turn.env {
		if strings.Contains(entry, canary) {
			t.Errorf("the CLI inherits %s", entry)
		}
	}
	for _, want := range []string{"CLAUDE_CONFIG_DIR=/run/cli", "LANG=C.UTF-8", "TMPDIR=/run/tmp"} {
		if !slices.Contains(turn.env, want) {
			t.Errorf("environment %q lacks %s", turn.env, want)
		}
	}
}

// The invocation the worker hands the process port carries the job as it was (its account token file included), the
// prompt, and one environment name of its own, the run's temp directory under the temp root; every CLI-specific
// name is the runner's to set, never the worker's.
func TestAnInvocationCarriesOnlyTheRunsTempEnvironment(t *testing.T) {
	job := closeTestJob(t, t.TempDir())
	// The run's directory as recorded for it, which a sibling run's or a shared one is not.
	temp, err := prepare.TempDir(job)
	if err != nil {
		t.Fatal(err)
	}
	in, err := invocationOf(job)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(in.Env, map[string]string{"TMPDIR": temp}) || filepath.Dir(temp) != string(job.Paths.TempRoot) {
		t.Errorf("environment %v, want TMPDIR alone, the run's own directory %s under the temp root %s", in.Env, temp, job.Paths.TempRoot)
	}
	if in.Job.Spec.Agent.TokenFile != job.Spec.Agent.TokenFile || string(in.Stdin) != "prompt\n" {
		t.Errorf("invocation token file %q and stdin %q, want the job's own and the prompt", in.Job.Spec.Agent.TokenFile, in.Stdin)
	}
}
