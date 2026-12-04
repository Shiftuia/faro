package step10_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// otherRunner is a Runner of a CLI the container runtime has never heard of:
// its own binary, flags, environment and secret.
type otherRunner struct{}

const (
	otherSecretName  = "OTHER_CLI_ACCOUNT_KEY"
	otherSecretValue = "step10-other-cli-secret-value"
)

func (otherRunner) Secrets(string) ([]worker.Secret, error) {
	return []worker.Secret{{Name: otherSecretName, Value: otherSecretValue}}, nil
}

func (otherRunner) Turn(in worker.Invocation) (worker.Turn, error) {
	return otherTurn{workspace: filepath.Clean(string(in.Job.Paths.Workspace))}, nil
}

func (otherRunner) Transcript(contract.Job, contract.TranscriptRef, string) *contract.TranscriptRef {
	return nil
}

// ProtectedPaths is the other CLI's own per-repo settings a writable checkout protects.
func (otherRunner) ProtectedPaths() []contract.RelPath { return []contract.RelPath{".other-cli/"} }

type otherTurn struct{ workspace string }

func (otherTurn) Command() []string   { return []string{"other-cli", "--answer-format", "faro-lines"} }
func (otherTurn) Env() []string       { return []string{"OTHER_CLI_STATE=/run/other-cli"} }
func (otherTurn) Inherit() []string   { return []string{"HOME", "LANG"} }
func (t otherTurn) Workspace() string { return t.workspace }

func (otherTurn) Run(_ context.Context, cmd *exec.Cmd) (worker.InvocationResult, error) {
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Run(); err != nil {
		return worker.InvocationResult{}, err
	}
	return worker.InvocationResult{}, nil
}

// refusingRunner refuses every invocation before any process.
type refusingRunner struct{ otherRunner }

func (refusingRunner) Turn(worker.Invocation) (worker.Turn, error) {
	return nil, fmt.Errorf("step10 refusing runner: %w", worker.ErrRefused)
}

// The container runtime frames whatever command, environment and secret the
// invocation's runner plans: it names no CLI of its own and adds only the
// container's temp dir and the model proxy bridge.
func TestContainerRunsTheRunnersOwnCommand(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		f.fake.put(t, "turn-false", "")
		t.Setenv("HOME", "/unmounted-host-home")
		in := invocationFor(f.job)
		in.Runner = otherRunner{}
		runContainerTurn(t, f, in)
		var execs [][]string
		for _, call := range f.fake.calls(t) {
			if args := normalizeArgs(call); args[0] == "exec" {
				execs = append(execs, args)
			}
		}
		if len(execs) != 1 {
			t.Fatalf("%d agent turns, want 1", len(execs))
		}
		args := execs[0]
		at := slices.Index(args, runName(f.job.StageRunID))
		if at < 0 || !slices.Equal(args[at+1:], otherTurn{}.Command()) {
			t.Fatalf("exec argv %q, want the runner's own command after the container name", args)
		}
		if option(args, "--workdir") != filepath.Clean(string(f.job.Paths.Workspace)) {
			t.Errorf("exec workdir %q, want the turn's workspace", option(args, "--workdir"))
		}
		env := values(args, "--env")
		for _, want := range []string{"OTHER_CLI_STATE=/run/other-cli", "TMPDIR=/tmp", "HTTPS_PROXY=http://127.0.0.1:8080", otherSecretName} {
			if !slices.Contains(env, want) {
				t.Errorf("exec env %q lacks %s", env, want)
			}
		}
		for _, kv := range env {
			name, _, _ := strings.Cut(kv, "=")
			if name == "HOME" || name == "LANG" || strings.Contains(kv, otherSecretValue) {
				t.Errorf("exec env carries %s from the host or the secret's value", name)
			}
		}
		if strings.Contains(strings.ToLower(strings.Join(args, " ")), "claude") {
			t.Errorf("a turn of another runner named the Claude CLI: %q", args)
		}
	})
}

// A runner's refusal precedes every container side effect, and so does an
// invocation that names no runner.
// INV-3
func TestContainerRefusedInvocationStartsNothing(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		for name, runner := range map[string]worker.Runner{"refusing-runner": refusingRunner{}, "no-runner": nil} {
			t.Run(name, func(t *testing.T) {
				f := preparedRun(t)
				in := invocationFor(f.job)
				in.Runner = runner
				_, err := containerRuntime(f).Run(withTimeout(t), in)
				t.Cleanup(func() {
					if sawPodmanVerb(f.fake.calls(t), "create", "run", "start") {
						must(t, fakePodmanCall(f.fake.root, []string{"rm", "--ignore", runName(f.job.StageRunID)}))
					}
				})
				if !errors.Is(err, worker.ErrRefused) {
					t.Errorf("a refused invocation should cause a typed refusal, got %v", err)
				}
				if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
					t.Error("refused invocation started a container or an agent turn")
				}
			})
		}
	})
}
