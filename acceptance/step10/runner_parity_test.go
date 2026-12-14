package step10_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

func invocationFor(job contract.Job) worker.Invocation {
	return worker.Invocation{Job: job, Runner: claudecli.New(), Stdin: []byte("Offline synthetic fixture\n")}
}

func containerRuntime(f runFixture) worker.AgentRuntime {
	return configuredContainerRuntime(f.settings)
}

func runContainerTurn(t *testing.T, f runFixture, in worker.Invocation) worker.InvocationResult {
	t.Helper()
	run := containerRuntime(f)
	t.Cleanup(func() {
		ctx, cancel := livewait.Detached(t)
		defer cancel()
		must(t, run.Close(ctx, in.Job))
	})
	got, err := run.Run(withTimeout(t), in)
	must(t, err)
	return got
}

type streamReplay struct {
	stdout     []byte
	code       int
	hold       time.Duration
	leadingMiB int
}

func replayOnAdapters(t *testing.T, f runFixture, replay streamReplay) (worker.InvocationResult, worker.InvocationResult) {
	t.Helper()
	// Seed a stale container so this test also reaches the reader before the
	// implementation makes removal of an absent name idempotent.
	f.fake.put(t, "running", runName(f.job.StageRunID))
	// The job is a resume, so Podman and the host fake read this same file.
	stream := filepath.Join(f.fake.root, "turn-true")
	file, err := os.Create(stream)
	must(t, err)
	wantOut := sha256.New()
	output := io.MultiWriter(file, wantOut)
	if replay.leadingMiB > 0 {
		block := strings.Repeat(" ", 1<<20)
		for range replay.leadingMiB {
			_, err = io.WriteString(output, block)
			must(t, err)
		}
		_, err = io.WriteString(output, `{"type":"system"}`+"\n")
		must(t, err)
	}
	_, err = output.Write(replay.stdout)
	must(t, err)
	must(t, file.Close())

	const stderr = "synthetic stderr\n"
	f.fake.put(t, "stderr", stderr)
	f.fake.put(t, "exit-code", strconv.Itoa(replay.code))
	f.fake.put(t, "hold-turn", replay.hold.String())

	// The host adapter runs this local shell fixture, the turn's binary resolved in the fake's dir (onPath).
	// Give both processes the same file so their stream bytes are identical.
	host := "#!/bin/sh\n/bin/cat >/dev/null\n/bin/cat " + stream +
		"\n/bin/cat " + filepath.Join(f.fake.root, "stderr") + " >&2\n"
	if replay.hold > 0 {
		host += "exec /bin/sleep " + strconv.FormatFloat(replay.hold.Seconds(), 'f', -1, 64) + "\n"
	}
	host += "exit " + strconv.Itoa(replay.code) + "\n"
	must(t, fakebin.Write(filepath.Join(f.fake.root, "claude"), []byte(host), 0700))
	in := invocationFor(f.job)
	hostOut, containerOut := sha256.New(), sha256.New()
	hostIn := in
	hostIn.Stdout, hostIn.Runner = hostOut, onPath{Runner: in.Runner, dir: f.fake.root}
	hostResult, err := worker.HostProcess{}.Run(withTimeout(t), hostIn)
	must(t, err)
	in.Stdout = containerOut
	containerResult := runContainerTurn(t, f, in)
	if !bytes.Equal(hostOut.Sum(nil), wantOut.Sum(nil)) || string(hostResult.Stderr) != stderr {
		t.Error("host did not preserve the fixture stdout and stderr")
	}
	if !bytes.Equal(containerOut.Sum(nil), wantOut.Sum(nil)) || string(containerResult.Stderr) != stderr {
		t.Error("container did not preserve the fixture stdout and stderr")
	}
	return hostResult, containerResult
}

// onPath is a runner whose turns name their binary in dir, as a PATH holding dir alone would resolve it, so the
// host process reaches the fixture without the PATH parallel tests share.
type onPath struct {
	worker.Runner
	dir string
}

func (r onPath) Turn(in worker.Invocation) (worker.Turn, error) {
	turn, err := r.Runner.Turn(in)
	if err != nil {
		return nil, err
	}
	return resolvedTurn{Turn: turn, dir: r.dir}, nil
}

type resolvedTurn struct {
	worker.Turn
	dir string
}

func (t resolvedTurn) Command() []string {
	command := slices.Clone(t.Turn.Command())
	if len(command) > 0 {
		command[0] = filepath.Join(t.dir, command[0])
	}
	return command
}

func streamFor(t *testing.T, name, sid, session string) []byte {
	t.Helper()
	raw := read(t, "../../testdata/claude/"+name+".stdout.jsonl")
	return bytes.ReplaceAll(raw, []byte("00000000-0000-4000-8000-0000000000"+sid), []byte(session))
}

// Round 2 AC-2. Identical bytes have identical typed outcomes on both adapters.
// INV-3
func TestClaudeStreamParity(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		for _, name := range []string{"valid", "malformed", "foreign-session", "duplicate-member",
			"non-json-whitespace", "lone-surrogate", "invalid-utf8", "overlong-number", "oversized-event",
			"typed-limit", "bare-429", "rejection-without-reset", "warning", "partial-usage"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := preparedRun(t)
				session := f.job.Spec.Agent.Session.SessionID
				valid := agentTurn(t, f.job, true)
				replay := streamReplay{stdout: valid}
				wantClass, wantReset := contract.FailureClassProtocolError, ""
				wantResult := false
				switch name {
				case "valid":
					wantResult, wantClass = true, ""
					raw := bytes.TrimSuffix(streamFor(t, "resume-ok", "a1", session), []byte("\n"))
					last := bytes.LastIndexByte(raw, '\n')
					var event map[string]json.RawMessage
					must(t, json.Unmarshal(raw[last+1:], &event))
					event["structured_output"] = shipped.ResearchDone[json.RawMessage](t)
					terminal, err := json.Marshal(event)
					must(t, err)
					replay.stdout = append(append(raw[:last+1:last+1], terminal...), '\n')
				case "warning":
					wantClass = ""
					replay.stdout = streamFor(t, "v1-seven-day-warning-ok", "b5", session)
				case "typed-limit", "bare-429", "rejection-without-reset":
					replay.stdout = streamFor(t, "v1-five-hour-429", "b2", session)
					replay.code = 1
					switch name {
					case "typed-limit":
						wantClass = contract.FailureClassLimit
						wantReset = time.Unix(1794188400, 0).UTC().Format(time.RFC3339)
					case "rejection-without-reset":
						replay.stdout = bytes.ReplaceAll(replay.stdout, []byte(`"resetsAt"`), []byte(`"unrecognizedReset"`))
					case "bare-429":
						lines := bytes.Split(replay.stdout, []byte("\n"))
						var filtered [][]byte
						for _, line := range lines {
							if !bytes.Contains(line, []byte(`"type":"rate_limit_event"`)) {
								filtered = append(filtered, line)
							}
						}
						replay.stdout = bytes.Join(filtered, []byte("\n"))
					}
				case "partial-usage":
					replay = streamReplay{stdout: streamFor(t, "killed", "a1", session), code: 137}
				case "malformed":
					replay.stdout = append([]byte("{incomplete\n"), valid...)
				case "foreign-session":
					replay.stdout = append([]byte("{\"type\":\"system\",\"session_id\":\"other-session\"}\n"), valid...)
				case "duplicate-member":
					replay.stdout = append([]byte("{\"type\":\"system\",\"nested\":{\"x\":1,\"\\u0078\":2}}\n"), valid...)
				case "non-json-whitespace":
					replay.stdout = append([]byte("\u00a0"), valid...)
				case "lone-surrogate":
					replay.stdout = append([]byte(`{"type":"system","unknown":"\ud800"}`+"\n"), valid...)
				case "invalid-utf8":
					replay.stdout = append([]byte("{\"type\":\"system\",\"ignored\":\"\xff\"}\n"), valid...)
				case "overlong-number":
					replay.stdout = append([]byte(`{"type":"system","ignored":0.`+strings.Repeat("1", 32)+"}\n"), valid...)
				case "oversized-event":
					replay.leadingMiB = 33
				}
				// A refused line that is no result is skipped, so the valid result after it decides; the
				// non-JSON whitespace prefixes the result itself.
				switch name {
				case "malformed", "foreign-session", "duplicate-member", "lone-surrogate", "invalid-utf8",
					"overlong-number", "oversized-event":
					wantResult, wantClass = true, ""
				}
				host, container := replayOnAdapters(t, f, replay)
				for _, got := range []struct {
					path string
					worker.InvocationResult
				}{{"host", host}, {"container", container}} {
					class, reset := failureEvidence(got.Failure)
					if (got.Result != nil) != wantResult || class != wantClass || reset != wantReset {
						t.Errorf("%s: candidate=%t class=%q reset=%q, want %t, %q, %q",
							got.path, got.Result != nil, class, reset, wantResult, wantClass, wantReset)
					}
				}
				checkReplayEvidence(t, host, container)
				if name == "valid" {
					if got := container.Usage; got.InputTokens != 4 || got.OutputTokens != 74 || got.Partial ||
						optional(got.CostUSD) != "0.0031504" || optional(container.ReportedTotalCostUSD) != "0.0831904" {
						t.Errorf("container lost resumed-turn accounting: usage=%+v, total=%s, change=%s",
							got, optional(container.ReportedTotalCostUSD), optional(got.CostUSD))
					}
				}
				if name == "warning" && (len(container.Warnings) != 1 || container.Warnings[0].Window != "seven_day") {
					t.Errorf("container lost the seven-day warning: %+v", container.Warnings)
				}
				if got := container.Usage; name == "partial-usage" &&
					(!got.Partial || got.InputTokens != 2 || got.OutputTokens != 8 || got.CacheReadTokens != 13445 || got.CacheWriteTokens != 6388) {
					t.Errorf("container lost usage from the killed turn: %+v", got)
				}
			})
		}
	})
}

func failureEvidence(failure *contract.EventPayloadStageRunEndedFailure) (contract.FailureClass, string) {
	if failure == nil {
		return "", ""
	}
	return failure.Class, optional(failure.ResetsAt)
}

func checkReplayEvidence(t *testing.T, host, container worker.InvocationResult) {
	t.Helper()
	for _, field := range []struct {
		name            string
		host, container any
	}{
		{"terminal event", host.TerminalEvent, container.TerminalEvent},
		{"session", host.SessionID, container.SessionID},
		{"result", host.Result, container.Result},
		{"typed failure", host.Failure, container.Failure},
		{"usage", host.Usage, container.Usage},
		{"reported cost", host.ReportedTotalCostUSD, container.ReportedTotalCostUSD},
		{"model", host.ModelReported, container.ModelReported},
		{"warnings", host.Warnings, container.Warnings},
		{"watchdog", host.Watchdog, container.Watchdog},
	} {
		hostJSON, err := json.Marshal(field.host)
		must(t, err)
		containerJSON, err := json.Marshal(field.container)
		must(t, err)
		if !bytes.Equal(hostJSON, containerJSON) {
			t.Errorf("%s differs: host=%s container=%s", field.name, hostJSON, containerJSON)
		}
	}
}

// Round 2 AC-2. A running turn is supervised as events arrive, including
// preserving a complete result when the process does not exit on its own.
func TestClaudeWatchdogParity(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		for _, want := range []worker.Watchdog{worker.WatchdogStall, worker.WatchdogExitGrace, worker.WatchdogWall} {
			t.Run(string(want), func(t *testing.T) {
				t.Parallel()
				f := preparedRun(t)
				job := &f.job
				job.Timeouts.WallS, job.Timeouts.StallS, job.Timeouts.ExitGraceS = 5, 1, 1
				// The held process outlasts the watchdog under test 5x, so host
				// load cannot let it end on its own first.
				replay := streamReplay{hold: 5 * time.Second}
				var wantClass contract.FailureClass
				switch want {
				case worker.WatchdogStall:
					// A non-event must not confirm a session or count as progress.
					replay.stdout = []byte(`{"type":"system","tail":"\ud800","session_id":"` + job.Spec.Agent.Session.SessionID + "\"}\n")
					wantClass = contract.FailureClassStalled
				case worker.WatchdogExitGrace:
					replay.stdout = agentTurn(t, *job, true)
				case worker.WatchdogWall:
					job.Timeouts.WallS, job.Timeouts.StallS = 1, 5
					wantClass = contract.FailureClassBudgetExhausted
				}
				host, container := replayOnAdapters(t, f, replay)
				for _, got := range []struct {
					path string
					worker.InvocationResult
				}{{"host", host}, {"container", container}} {
					class, _ := failureEvidence(got.Failure)
					if got.Watchdog != want || class != wantClass || (got.Result != nil) != (want == worker.WatchdogExitGrace) {
						t.Errorf("%s: watchdog=%q class=%q result=%t, want %q, %q, %t",
							got.path, got.Watchdog, class, got.Result != nil, want, wantClass, want == worker.WatchdogExitGrace)
					}
					if want == worker.WatchdogStall && got.SessionID != nil {
						t.Errorf("%s confirmed a session from a malformed event", got.path)
					}
				}
				checkReplayEvidence(t, host, container)
			})
		}
	})
}
