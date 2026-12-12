package worker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// streamCaptureCLI writes to the streams a turn is handed and, while it is still running, reads
// back what its run files hold.
type streamCaptureCLI struct {
	runDir         string
	stdout, stderr []byte
	seen           map[string]string
	modes          map[string]os.FileMode
}

func (c *streamCaptureCLI) Run(_ context.Context, in Invocation) (InvocationResult, error) {
	_, _ = in.Stdout.Write(c.stdout)
	_, _ = in.Stderr.Write(c.stderr)
	c.seen, c.modes = map[string]string{}, map[string]os.FileMode{}
	for _, name := range []string{"inv-1.stdout", "inv-1.stderr"} {
		path := filepath.Join(c.runDir, name)
		raw, _ := os.ReadFile(path)
		c.seen[name] = string(raw)
		if info, err := os.Stat(path); err == nil {
			c.modes[name] = info.Mode().Perm()
		}
	}
	return InvocationResult{Failure: &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassProtocolError}}, nil
}

// A CLI process's streams reach their owner-only run files as they arrive, not when it ends, so a
// payload killed while the process runs still leaves every byte read so far.
func TestTurnStreamsReachTheRunFilesAsTheyArrive(t *testing.T) {
	runDir := t.TempDir()
	cli := &streamCaptureCLI{
		runDir: runDir,
		stdout: []byte("{\"type\":\"future_event\"}\n{unfinished"),
		stderr: []byte("stderr before kill\x00\n"),
	}
	w := New(Dependencies{Now: func() time.Time { return time.Unix(1_800_000_000, 0) }})
	job := contract.Job{
		Paths:    contract.JobPaths{RunDir: contract.AbsPath(runDir)},
		Timeouts: contract.JobTimeouts{WallS: 60},
	}
	if _, err := w.turns(t.Context(), cli, Invocation{Job: job}, contract.Invocation{N: 1}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{"inv-1.stdout": cli.stdout, "inv-1.stderr": cli.stderr} {
		if cli.seen[name] != string(want) {
			t.Errorf("%s held %q while the process ran, want %q", name, cli.seen[name], want)
		}
		if cli.modes[name] != 0o600 {
			t.Errorf("%s mode %v, want 0600", name, cli.modes[name])
		}
	}
}
