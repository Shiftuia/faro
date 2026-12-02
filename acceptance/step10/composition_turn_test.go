package step10_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// Step 10b AC-3. Each turn records the assigned session's byte range, and
// collection rereads it through the isolated runner with confinement intact.
func TestContainerTranscriptAtCollection(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		for _, mode := range []string{"append-after-exit", "symlink-after-exit"} {
			t.Run(mode, func(t *testing.T) { checkContainerTranscript(t, mode) })
		}
	})
}

func checkContainerTranscript(t *testing.T, mode string) {
	t.Helper()
	const before, turn, after = "{\"before\":true}\n", "{\"turn\":true}\n", "{\"after\":true}\n"
	f := preparedRun(t)
	var path string
	detail := runPreparedResearch(t, f, nil, nil, func(ctx context.Context, w *worker.Worker, job contract.Job) {
		project := strings.NewReplacer("/", "-", ".", "-").Replace(string(job.Paths.Workspace))
		path = filepath.Join(string(job.Paths.RunDir), "cli", "projects", project, job.Spec.Agent.Session.SessionID+".jsonl")
		must(t, os.MkdirAll(filepath.Dir(path), 0700))
		must(t, os.WriteFile(path, []byte(before), 0600))
		f.fake.put(t, "transcript-path", path)
		f.fake.put(t, "transcript-append", turn)
		f.fake.put(t, "turn-false", string(agentTurn(t, job, true)))
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))

		var exit struct{ Transcript *contract.TranscriptRef }
		must(t, json.Unmarshal(read(t, filepath.Join(string(job.Paths.RunDir), "exit.json")), &exit))
		checkTranscriptRef(t, exit.Transcript, path, before+turn, len(before), len(before+turn))
		if mode == "symlink-after-exit" {
			outside := filepath.Join(shortDir(t), "outside.jsonl")
			must(t, os.WriteFile(outside, []byte(before+turn+after), 0600))
			must(t, os.Remove(path))
			must(t, os.Symlink(outside, path))
		} else {
			must(t, os.WriteFile(path, []byte(before+turn+after), 0600))
		}
	})
	if len(detail.StageRuns) == 0 || detail.StageRuns[0].State != contract.StageRunStateSucceeded {
		t.Fatalf("fixture did not commit a successful execute run: %+v", detail.StageRuns)
	}
	got := detail.StageRuns[0].Transcript
	if mode == "symlink-after-exit" {
		if got != nil {
			t.Errorf("collection trusted a transcript replaced by a symlink: %+v", got)
		}
		return
	}
	checkTranscriptRef(t, got, path, before+turn+after, len(before), len(before+turn))
}

func checkTranscriptRef(t *testing.T, got *contract.TranscriptRef, path, body string, start, end int) {
	t.Helper()
	want := contract.TranscriptRef{
		Path: contract.AbsPath(path), SHA256: contract.SHA256(fmt.Sprintf("%x", sha256.Sum256([]byte(body)))),
		Bytes: len(body), OffsetStart: start, OffsetEnd: end,
	}
	if got == nil || *got != want {
		t.Errorf("transcript = %+v, want %+v", got, want)
	}
}

// Step 10b AC-5. Killing the local exec client leaves independently modelled
// in-container work alive. The run must end that work before returning.
func TestContainerInterruptedTurnStopsInside(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		for _, mode := range []string{"stop", string(worker.WatchdogStall), string(worker.WatchdogWall), string(worker.WatchdogExitGrace)} {
			t.Run(mode, func(t *testing.T) { checkInterruptedContainerTurn(t, mode) })
		}
	})
}

func checkInterruptedContainerTurn(t *testing.T, mode string) {
	t.Helper()
	f := preparedRun(t)
	f.fake.put(t, "detach-turn", "")
	f.fake.put(t, "hold-turn", "30s")
	job := &f.job
	job.Timeouts.WallS, job.Timeouts.StallS, job.Timeouts.ExitGraceS = 8, 6, 1
	turnFile := "turn-" + fmt.Sprint(job.Spec.Agent.Session.Mode == contract.AgentSpecSessionModeResume)
	switch mode {
	case string(worker.WatchdogStall):
		job.Timeouts.StallS = 1
		f.fake.put(t, turnFile, "")
	case string(worker.WatchdogWall):
		job.Timeouts.WallS = 1
		f.fake.put(t, turnFile, "")
	}

	ctx, cancel := context.WithCancel(withTimeout(t))
	defer cancel()
	runtime := containerRuntime(f)
	t.Cleanup(func() {
		cleanup, end := livewait.Detached(t)
		defer end()
		must(t, runtime.Close(cleanup, f.job))
	})
	if mode == "stop" {
		go cancelWhenTurnStarts(ctx, cancel, filepath.Join(f.fake.root, "turn-started"))
	}
	got, err := runtime.Run(ctx, invocationFor(f.job))
	if err != nil && (mode != "stop" || !errors.Is(err, context.Canceled)) {
		t.Fatalf("synthetic turn returned before an interruption could be proved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.fake.root, "turn-started")); err != nil {
		t.Fatalf("the fake never started the in-container process: %v", err)
	}
	if mode != "stop" && string(got.Watchdog) != mode {
		t.Errorf("fired watchdog = %q, want %q", got.Watchdog, mode)
	}
	if _, err := os.Stat(filepath.Join(f.fake.root, "in-container-process")); !os.IsNotExist(err) {
		t.Errorf("%s left the in-container process alive when Run returned: %v", mode, err)
	}
}

func cancelWhenTurnStarts(ctx context.Context, cancel context.CancelFunc, marker string) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Step 10b AC-5. Exit grace fired while a malformed result was still eligible
// for repair. Closing the container must prevent a second turn.
func TestContainerExitGraceDoesNotResume(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		f.fake.put(t, "detach-turn", "")
		f.fake.put(t, "hold-turn", "30s")
		runPreparedResearch(t, f, nil, nil, func(ctx context.Context, w *worker.Worker, job contract.Job) {
			job.Timeouts.ExitGraceS = 1
			runDir := string(job.Paths.RunDir)
			writeJSON(t, filepath.Join(runDir, "job.json"), job)
			f.fake.put(t, "turn-false", string(agentTurn(t, job, false)))
			f.fake.put(t, "turn-true", string(agentTurn(t, job, true)))
			err := w.Exec(ctx, runDir)
			var exit struct {
				Watchdog    worker.Watchdog
				Invocations []contract.Invocation
			}
			must(t, json.Unmarshal(read(t, filepath.Join(runDir, "exit.json")), &exit))
			if exit.Watchdog != worker.WatchdogExitGrace || len(exit.Invocations) == 0 ||
				!exit.Invocations[0].TerminalEvent || optional(exit.Invocations[0].SessionID) != job.Spec.Agent.Session.SessionID {
				t.Fatalf("repair preconditions were not reached: %+v (payload: %v)", exit, err)
			}
		})
		var turns int
		for _, call := range f.fake.calls(t) {
			args := normalizeArgs(call)
			if args[0] == "exec" && (option(args, "--resume") != "" || option(args, "--session-id") != "") {
				turns++
			}
		}
		if turns != 1 {
			t.Errorf("exit grace began %d agent turns, want one", turns)
		}
	})
}

// Step 10b AC-2. Variable values chosen by the daemon's host stay out of the
// image's environment. The account, temp and proxy settings still reach it.
func TestContainerTurnEnvironmentIsExplicit(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		host := map[string]string{
			"HOME": "/unmounted-host-home", "USER": "host-identity", "SHELL": "/unmounted-host-shell",
			"LOGNAME": "host-login", "LANG": "host-locale", "TMPDIR": "/unmounted-host-temp",
			"ANTHROPIC_API_KEY": "synthetic-canary", "HTTPS_PROXY": "http://unexpected.invalid:4567",
		}
		for key, value := range host {
			t.Setenv(key, value)
		}
		host["PATH"] = f.fake.root
		got := runContainerTurn(t, f, invocationFor(f.job))
		if got.Result == nil {
			t.Fatalf("fixture turn did not produce a result: %+v", got.Failure)
		}
		checkContainerEnvironment(t, f, host)
	})
}

func checkContainerEnvironment(t *testing.T, f runFixture, host map[string]string) {
	t.Helper()
	for _, call := range f.fake.calls(t) {
		args := normalizeArgs(call)
		if args[0] != "exec" && args[0] != "create" && args[0] != "run" {
			continue
		}
		for _, env := range values(args, "--env") {
			key, value, literal := strings.Cut(env, "=")
			if inherited, present := host[key]; present && (!literal || value == inherited || key == "ANTHROPIC_API_KEY") {
				t.Errorf("forwarded host variable %s into %s", key, args[0])
			}
		}
		if args[0] == "exec" {
			cliDir := filepath.Join(string(f.job.Paths.RunDir), "cli")
			if !hasOption(args, "--env", "CLAUDE_CONFIG_DIR="+cliDir) || !hasOption(args, "--env", "TMPDIR=/tmp") {
				t.Error("container turn is missing its per-run CLI dir or bounded temp setting")
			}
			if !hasOption(args, "--env", "HTTPS_PROXY=http://127.0.0.1:8080") {
				t.Error("container turn is missing the image's loopback HTTPS proxy")
			}
			if !hasOption(args, "--env", "CLAUDE_CODE_OAUTH_TOKEN") {
				t.Error("container turn is missing bare --env CLAUDE_CODE_OAUTH_TOKEN passthrough")
			}
		}
	}
}

// Step 10b AC-2. A plan refusal must precede every container side effect.
// INV-3
func TestContainerRefusedInvocationStartsNothing(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		in := invocationFor(f.job)
		in.RunnerID = "unsupported"
		_, err := containerRuntime(f).Run(withTimeout(t), in)
		t.Cleanup(func() {
			if sawPodmanVerb(f.fake.calls(t), "create", "run", "start") {
				must(t, fakePodmanCall(f.fake.root, []string{"rm", "--ignore", runName(f.job.StageRunID)}))
			}
		})
		if !errors.Is(err, worker.ErrRefused) {
			t.Errorf("unsupported runner should cause a typed refusal, got %v", err)
		}
		if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
			t.Error("refused invocation started a container or an agent turn")
		}
	})
}
