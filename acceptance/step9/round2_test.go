package step9_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

func testRoundTwo(t *testing.T) {
	t.Run("credential-environment", testCredentialEnvironment)
	t.Run("worker-environment-port", testWorkerEnvironmentPort)
	t.Run("strict-stream", testStrictStream)
	t.Run("confirmed-session", testConfirmedSession)
	t.Run("cost-baseline", testCostBaseline)
	t.Run("cost-writer-recovery", testCostWriterRecovery)
	t.Run("cost-uncommitted-turn", testCostUncommittedTurn)
	t.Run("cost-repair-in-memory", testRepairCostInMemory)
	t.Run("transcript-at-collection", testTranscriptAtCollection)
	t.Run("payload-process", func(t *testing.T) {
		faro := filepath.Join(t.TempDir(), "faro")
		build := exec.CommandContext(t.Context(), "go", "build", "-o", faro, "./acceptance/step9/testdata/payload")
		build.Dir = "../.."
		out, err := build.CombinedOutput()
		if err != nil {
			t.Fatalf("build the fixture payload: %v\n%s", err, out)
		}
		t.Run("killed-capture", func(t *testing.T) { testKilledCapture(t, faro) })
		t.Run("stage-validation-policy", func(t *testing.T) { testStageValidationPolicy(t, faro) })
	})
}

// AC-7. A credential under an unrelated name stays outside the child and its
// saved evidence, even when the fake would echo it to stderr.
func testCredentialEnvironment(t *testing.T) {
	raw := research(t, forSession(fixture(t, "structured-ok"), "a1"))
	f := fakeClaude(t, replay{stdout: raw})
	const canary = "synthetic-step9-credential-canary"
	t.Setenv("FARO_STEP9_CANARY_CREDENTIAL", canary)
	cmd, job := jobFixture(t, f, 1)
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
	checkOutcome(t, job, state.end, "")
	if string(f.call(t, 1, "canary")) != "absent" {
		t.Error("fake CLI received the parent credential variable")
	}
	must(t, filepath.WalkDir(string(job.Paths.RunDir), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		if bytes.Contains(read(t, path), []byte(canary)) {
			t.Errorf("parent credential canary reached run file %s", filepath.Base(path))
		}
		return nil
	}))
}

// AC-1. Malformed or foreign events are skipped before dispatch or accounting: a valid terminal event after them
// still decides, and their usage never counts.
// INV-3
func testStrictStream(t *testing.T) {
	const foreign = "00000000-0000-4000-8000-0000000000a2"
	valid := forSession(fixture(t, "structured-ok"), "a1")
	partial := forSession(fixture(t, "killed"), "a1")
	assistant := []byte(`{"type":"assistant","session_id":"` + foreign +
		`","message":{"id":"foreign-message","usage":{"input_tokens":991,"output_tokens":997,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n")
	for _, row := range []struct {
		name string
		raw  []byte
	}{
		{"duplicate-type-before-valid-terminal", append([]byte("{\"type\":\"result\",\"type\":\"assistant\"}\n"), valid...)},
		{"duplicate-nested-member-before-valid-terminal", append([]byte("{\"type\":\"assistant\",\"message\":{\"id\":\"one\",\"id\":\"two\"}}\n"), valid...)},
		{"foreign-assistant-before-valid-terminal", append(bytes.Clone(assistant), valid...)},
		{"foreign-unknown-event-before-valid-terminal", append([]byte(`{"type":"future_event","session_id":"`+foreign+`"}`+"\n"), valid...)},
		{"foreign-assistant-before-partial-end", append(bytes.Clone(partial), assistant...)},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := fakeClaude(t, replay{stdout: row.raw})
			in := invocation(t, f)
			got, err := bind().run(f.testContext(t), in)
			must(t, err)
			if row.name != "foreign-assistant-before-partial-end" {
				if got.Failure != nil || got.Result == nil {
					t.Errorf("a skipped line before a valid terminal: failure %+v, candidate %t; want success", got.Failure, got.Result != nil)
				}
				if got.Usage.InputTokens >= 991 || got.Usage.OutputTokens >= 997 {
					t.Errorf("a foreign event's usage counted: %+v", got.Usage)
				}
				return
			}
			if got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError || got.Result != nil {
				t.Error("a partial stream with a foreign event must end protocol_error")
			}
			eq(t, "local partial input tokens", got.Usage.InputTokens, 2)
			eq(t, "local partial output tokens", got.Usage.OutputTokens, 8)
		})
	}
	t.Run("foreign-events-do-not-extend-stall-deadline", func(t *testing.T) {
		init, _, found := bytes.Cut(valid, []byte("\n"))
		eq(t, "fixture init line", found, true)
		f := fakeClaude(t, replay{stdout: append(bytes.Clone(init), '\n'), heartbeat: assistant, action: "wall"})
		in := invocation(t, f)
		in.Job.Timeouts.WallS, in.Job.Timeouts.StallS = 3, 1
		got, err := bind().run(f.testContext(t), in)
		must(t, err)
		eq(t, "watchdog with only foreign activity", got.Watchdog, "stall")
		eq(t, "foreign activity contributed no tokens", got.Usage.InputTokens, 0)
	})
}

// AC-3. A SIGKILL between the first bytes and process completion leaves both
// private raw streams readable in the run directory.
func testKilledCapture(t *testing.T, faro string) {
	stdout := []byte("{\"type\":\"future_event\"}\n{unfinished")
	stderr := []byte("stderr before kill\x00\n")
	f := fakeClaude(t, replay{stdout: stdout, stderr: stderr, action: "hold"})
	cmd, job := jobFixture(t, f, 1)
	units := &unitFake{payload: func(ctx context.Context, runDir string) error {
		payload := exec.CommandContext(ctx, faro, "worker", "exec", runDir)
		must(t, payload.Start())
		defer func() {
			if payload.ProcessState == nil {
				_ = payload.Process.Kill()
				_ = payload.Wait()
			}
		}()
		waitForFile(t, filepath.Join(f.root, "calls", "1", "holding"))
		pid, err := strconv.Atoi(string(f.call(t, 1, "pid")))
		must(t, err)
		defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
		streams := []struct {
			name string
			raw  []byte
		}{{"inv-1.stdout", stdout}, {"inv-1.stderr", stderr}}
		// Poll the output for asynchronous pipe draining. The fake stays held
		// throughout, so the deadline only bounds a failing assertion.
		livewait.Poll(t.Context(), livewait.Bound(t), func() bool {
			a, _ := os.ReadFile(filepath.Join(runDir, streams[0].name))
			b, _ := os.ReadFile(filepath.Join(runDir, streams[1].name))
			return bytes.Equal(a, stdout) && bytes.Equal(b, stderr)
		})
		must(t, payload.Process.Kill())
		var exit *exec.ExitError
		if err := payload.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Fatalf("payload did not die by SIGKILL, wait returned %v", err)
		}
		for _, stream := range streams {
			path := filepath.Join(runDir, stream.name)
			info, err := os.Stat(path)
			if err != nil {
				t.Errorf("raw stream %s missing after payload SIGKILL: %v", stream.name, err)
				continue
			}
			eq(t, stream.name+" permissions", info.Mode().Perm(), 0600)
			eq(t, stream.name+" saved bytes", string(read(t, path)), string(stream.raw))
		}
		return nil
	}}
	_, state, _ := runWorker(t, f, cmd, job, units)
	checkOutcome(t, job, state.end, contract.FailureClassLost)
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	livewait.Until(t, "fake CLI synchronization file "+filepath.Base(path), func() bool {
		_, err := os.Stat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("waiting for fake CLI synchronization file %s: %v", filepath.Base(path), err)
		}
		return err == nil
	})
}

// AC-5. An explicit exact decimal baseline works with an empty account home.
// An unknown start keeps a null delta while still reporting the terminal total.
// INV-8
func testCostBaseline(t *testing.T) {
	for _, row := range []struct {
		name string
		base *contract.Decimal
		want string
	}{
		{name: "known", base: decimalPointer("0.08004"), want: "0.0031504"},
		{name: "unknown"},
	} {
		t.Run(row.name, func(t *testing.T) {
			raw := research(t, forSession(fixture(t, "resume-ok"), "a1"))
			f := fakeClaude(t, replay{stdout: raw})
			cmd, job := jobFixture(t, f, 1)
			job.Spec.Agent.Session = contract.AgentSpecSession{
				Mode: contract.AgentSpecSessionModeResume, SessionID: initialSession, PreviousTotalCostUSD: row.base,
			}
			_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
			checkOutcome(t, job, state.end, "")
			eq(t, "recorded invocation count", len(state.end.Invocations), 1)
			inv := state.end.Invocations[0]
			if row.want == "" {
				eq(t, "cost delta for unknown start", inv.Usage.CostUSD == nil, true)
			} else if inv.Usage.CostUSD == nil {
				t.Error("cost delta is null despite the known job.v1 baseline")
			} else {
				checkCost(t, inv.Usage, 4, 74, row.want)
			}
			checkReportedTotal(t, inv, "0.0831904")
			checkNoAccountWrites(t, f)
		})
	}
}

func decimalPointer(value string) *contract.Decimal {
	out := contract.Decimal(value)
	return &out
}

// AC-5. Discard a resumed invocation before its evidence reaches the writer.
// The next invocation receives the same committed baseline and charges the
// cumulative increase across both turns.
// INV-8
func testCostUncommittedTurn(t *testing.T) {
	first := forSession(fixture(t, "resume-ok"), "a1")
	second := changeResult(t, first, func(event map[string]json.RawMessage) {
		event["total_cost_usd"] = json.RawMessage("0.09")
	})
	f := fakeClaude(t, replay{stdout: first}, replay{stdout: second})
	in := invocation(t, f)
	in.Job.Spec.Agent.Session = contract.AgentSpecSession{
		Mode: contract.AgentSpecSessionModeResume, SessionID: initialSession, PreviousTotalCostUSD: decimalPointer("0.08004"),
	}
	_, err := bind().run(f.testContext(t), in)
	must(t, err)
	f.count(t, 1)
	retry := invocation(t, f)
	retry.Job.Spec.Agent.Session = in.Job.Spec.Agent.Session
	got, err := bind().run(f.testContext(t), retry)
	must(t, err)
	f.count(t, 2)
	checkNoAccountWrites(t, f)
	if got.Usage.CostUSD == nil {
		t.Error("resumed charge missing after discarding the uncommitted turn")
	} else {
		checkCost(t, got.Usage, 4, 74, "0.00996")
	}
}

// AC-5. A repair reuses the first turn's total without writing to the account.
// INV-8
func testRepairCostInMemory(t *testing.T) {
	first := forSession(fixture(t, "structured-ok"), "a1")
	second := research(t, forSession(fixture(t, "resume-ok"), "a1"))
	f := fakeClaude(t, replay{stdout: first}, replay{stdout: second})
	cmd, job := jobFixture(t, f, 1)
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
	checkOutcome(t, job, state.end, "")
	f.count(t, 2)
	eq(t, "invocations after repair", len(state.end.Invocations), 2)
	initial, repair := state.end.Invocations[0], state.end.Invocations[1]
	checkNoAccountWrites(t, f)
	checkReportedTotal(t, initial, "0.08004")
	checkReportedTotal(t, repair, "0.0831904")
	checkCost(t, initial.Usage, 2, 74, "0.08004")
	checkCost(t, repair.Usage, 4, 74, "0.0031504")
}

func checkReportedTotal(t *testing.T, inv contract.Invocation, want string) {
	t.Helper()
	if inv.ReportedTotalCostUSD == nil {
		t.Errorf("terminal total absent from invocation %d", inv.N)
		return
	}
	eq(t, "terminal cumulative total", string(*inv.ReportedTotalCostUSD), want)
}

func checkNoAccountWrites(t *testing.T, f fakeCLI) {
	t.Helper()
	entries, err := os.ReadDir(f.home)
	must(t, err)
	for _, entry := range entries {
		if entry.Name() != "projects" {
			t.Errorf("runner wrote %s in the account home", entry.Name())
		}
	}
	projects, err := os.ReadDir(filepath.Join(f.home, "projects"))
	must(t, err)
	eq(t, "account project entries without a native transcript", len(projects), 0)
}

// AC-6. The end report hashes the file at collection and keeps the append
// interval observed when the invocation ended.
func testTranscriptAtCollection(t *testing.T) {
	const prefix = "{\"type\":\"old\"}\n"
	const invocationBytes = "{\"type\":\"invocation\"}\n"
	const afterExit = "{\"type\":\"after_exit\"}\n"
	raw := research(t, forSession(fixture(t, "structured-ok"), "a1"))
	f := fakeClaude(t, replay{stdout: raw, transcript: invocationBytes})
	cmd, job := jobFixture(t, f, 1)
	path := transcriptFile(f, job, initialSession)
	must(t, os.MkdirAll(filepath.Dir(path), 0700))
	write(t, path, []byte(prefix))
	units := &unitFake{}
	units.payload = func(ctx context.Context, runDir string) error {
		if err := units.worker.Exec(ctx, runDir); err != nil {
			return err
		}
		eq(t, "transcript just after invocation", string(read(t, path)), prefix+invocationBytes)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return err
		}
		_, err = file.WriteString(afterExit)
		return errors.Join(err, file.Close())
	}
	_, state, _ := runWorker(t, f, cmd, job, units)
	checkOutcome(t, job, state.end, "")
	got := state.end.Transcript
	eq(t, "collected transcript exists", got != nil, true)
	eq(t, "transcript path", string(got.Path), path)
	full := []byte(prefix + invocationBytes + afterExit)
	if got.SHA256 != hash(full) || got.Bytes != len(full) {
		t.Errorf("collection reported stale transcript hash/size: got %s and %d bytes, want %s and %d bytes",
			got.SHA256, got.Bytes, hash(full), len(full))
	}
	eq(t, "append start", got.OffsetStart, len(prefix))
	eq(t, "append end", got.OffsetEnd, len(prefix+invocationBytes))
}

func transcriptFile(_ fakeCLI, job contract.Job, session string) string {
	project := strings.NewReplacer("/", "-", ".", "-").Replace(string(job.Paths.Workspace))
	return filepath.Join(string(job.Paths.RunDir), "cli", "projects", project, session+".jsonl")
}

func blockedResult(t *testing.T, raw []byte) []byte {
	t.Helper()
	return changeResult(t, raw, func(event map[string]json.RawMessage) {
		event["structured_output"] = encode(t, blockedBody(t))
	})
}

func blockedBody(t *testing.T) map[string]any {
	t.Helper()
	body := parseObject(t, shipped.ResearchDone[json.RawMessage](t))
	body["status"] = "blocked"
	body["question"] = map[string]any{
		"text": "Which direction should the research take?", "default_option": "cancel",
		"options": []map[string]string{{"id": "continue", "label": "Continue"}},
	}
	return body
}
