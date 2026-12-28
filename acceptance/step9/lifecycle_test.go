package step9_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

const initialSession = "0193a1b2-c3d4-7e5f-8a9b-000000000009"

func forSession(raw []byte, sentinel string) []byte {
	return withSession(raw, sentinel, initialSession)
}

// AC-3, AC-5. The first terminal candidate is accepted by the CLI but fails
// Faro's result checks. One repair can succeed or exhaust the repair allowance.
// INV-8
func testRepair(t *testing.T) {
	for _, name := range []string{"repaired", "still-invalid", "missing-output", "auth-failure"} {
		t.Run(name, func(t *testing.T) { repairCase(t, name) })
	}
}

func repairCase(t *testing.T, name string) {
	t.Helper()
	first := forSession(fixture(t, "structured-ok"), "a1")
	second := forSession(fixture(t, "resume-ok"), "a1")
	wantClass := contract.FailureClass("")
	wantCalls := 2
	code := 0
	switch name {
	case "repaired":
		second = research(t, second)
	case "missing-output":
		first = changeResult(t, first, func(event map[string]json.RawMessage) { delete(event, "structured_output") })
		second = research(t, second)
	case "still-invalid":
		wantClass = contract.FailureClassInvalidOutput
	case "auth-failure":
		first, code = forSession(fixture(t, "auth-401"), "a9"), 1
		wantCalls, wantClass = 1, contract.FailureClassAuth
	}
	stderr := []byte("fake stderr evidence\n")
	f := fakeClaude(t, replay{stdout: first, stderr: stderr, code: code}, replay{stdout: second})
	cmd, job := jobFixture(t, f, 1)
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
	f.count(t, wantCalls)
	exit := exitRecord(t, job)
	eq(t, "invocation records", len(exit.Invocations), wantCalls)
	checkCapture(t, job, exit.Invocations[0], first, stderr)
	checkOutcome(t, job, state.end, wantClass)
	if wantCalls == 1 {
		return
	}
	firstRecord, repair := exit.Invocations[0], exit.Invocations[1]
	eq(t, "first invocation kind", firstRecord.Kind, contract.InvocationKindInitial)
	eq(t, "repair invocation kind", repair.Kind, contract.InvocationKindRepair)
	eq(t, "repair invocation number", repair.N, 2)
	eq(t, "repair handle exists", repair.SessionID != nil, true)
	eq(t, "repair handle recorded", *repair.SessionID, initialSession)
	eq(t, "repair handle used", flag(t, f.argv(t, 2), "--resume"), flag(t, f.argv(t, 1), "--session-id"))
	eq(t, "repair prompt has typed errors", hasValidatorErrors(f.call(t, 2, "stdin")), true)
	checkCapture(t, job, repair, second, nil)
	if wantClass == contract.FailureClassInvalidOutput {
		eq(t, "validator errors survive exhaustion", len(state.end.Failure.ValidatorErrors) > 0, true)
	}
	eq(t, "reported invocations", len(state.end.Invocations), 2)
	checkCost(t, state.end.Invocations[0].Usage, 2, 74, "0.08004")
	checkCost(t, state.end.Invocations[1].Usage, 4, 74, "0.0031504")
}

// The human-readable repair instructions may surround an array or object.
func hasValidatorErrors(prompt []byte) bool {
	for i, ch := range prompt {
		if ch != '{' {
			continue
		}
		var record struct {
			Path    *string
			Keyword string
		}
		if json.NewDecoder(bytes.NewReader(prompt[i:])).Decode(&record) == nil && record.Path != nil && record.Keyword != "" {
			return true
		}
	}
	return false
}

func checkCost(t *testing.T, usage contract.Usage, in, out int, cost string) {
	t.Helper()
	eq(t, "turn input tokens", usage.InputTokens, in)
	eq(t, "turn output tokens", usage.OutputTokens, out)
	eq(t, "turn cost is present", usage.CostUSD != nil, true)
	got, ok := new(big.Rat).SetString(string(*usage.CostUSD))
	eq(t, "valid exact cost", ok, true)
	want, ok := new(big.Rat).SetString(cost)
	eq(t, "valid exact test cost", ok, true)
	eq(t, "non-overlapping turn cost "+got.FloatString(8), got.Cmp(want), 0)
}

func checkOutcome(t *testing.T, job contract.Job, end contract.EventPayloadStageRunEnded, want contract.FailureClass) {
	t.Helper()
	if want != "" {
		eq(t, "terminal state", end.State, contract.TerminalStageRunStateFailed)
		eq(t, "failure present", end.Failure != nil, true)
		eq(t, "terminal failure class", end.Failure.Class, want)
		eq(t, "terminal result absent", end.Result == nil, true)
		assertNoResult(t, job)
		return
	}
	eq(t, "terminal state", end.State, contract.TerminalStageRunStateSucceeded)
	eq(t, "successful result present", end.Result != nil && end.Failure == nil, true)
	eq(t, "result schema", end.Result.Schema, shipped.ResearchSchema)
	wantBody := parseObject(t, shipped.ResearchDone[json.RawMessage](t))
	eq(t, "result body", string(encode(t, end.Result.Body)), string(encode(t, wantBody)))
}

// AC-4, AC-6. A fresh worker resumes with only the persisted handle. The fake's
// native transcript contains bytes from before the execution and bytes it adds.
func testResume(t *testing.T) {
	first := research(t, forSession(fixture(t, "structured-ok"), "a1"))
	second := research(t, forSession(fixture(t, "resume-ok"), "a1"))
	const prefix = "{\"type\":\"previous\"}\n"
	const addition = "{\"type\":\"resumed\"}\n"
	f := fakeClaude(t, replay{stdout: first}, replay{stdout: second, transcript: addition})
	cmd, job := jobFixture(t, f, 1)
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
	checkOutcome(t, job, state.end, "")
	eq(t, "missing transcript is null", state.end.Transcript == nil, true)

	var saved contract.RunManifest
	must(t, json.Unmarshal(read(t, runFile(job, "manifest.json")), &saved))
	eq(t, "persisted handle exists", saved.StageRun.SessionID != nil, true)
	sid := *saved.StageRun.SessionID
	eq(t, "persisted handle is native selector", sid, flag(t, f.argv(t, 1), "--session-id"))
	eq(t, "persisted invocation exists", len(saved.StageRun.Invocations), 1)
	eq(t, "persisted invocation handle exists", saved.StageRun.Invocations[0].SessionID != nil, true)
	eq(t, "persisted invocation handle", *saved.StageRun.Invocations[0].SessionID, sid)

	cmd, job = jobFixture(t, f, 2)
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: sid}
	mangled := strings.NewReplacer("/", "-", ".", "-").Replace(string(job.Paths.Workspace))
	path := filepath.Join(string(job.Paths.RunDir), "cli", "projects", mangled, sid+".jsonl")
	must(t, os.MkdirAll(filepath.Dir(path), 0700))
	write(t, path, []byte(prefix))
	_, state, _ = runWorker(t, f, cmd, job, &unitFake{})
	checkOutcome(t, job, state.end, "")
	f.count(t, 2)
	eq(t, "persisted resume selector", flag(t, f.argv(t, 2), "--resume"), sid)
	eq(t, "fresh selector absent on resume", slices.Contains(f.argv(t, 2), "--session-id"), false)
	eq(t, "resumed invocation count", len(state.end.Invocations), 1)
	eq(t, "resumed invocation kind", state.end.Invocations[0].Kind, contract.InvocationKindResume)
	checkTranscript(t, state.end.Transcript, path, prefix, addition)
}

func checkTranscript(t *testing.T, got *contract.TranscriptRef, path, prefix, addition string) {
	t.Helper()
	eq(t, "native transcript path", got != nil, true)
	eq(t, "native transcript file", string(got.Path), path)
	eq(t, "native transcript bytes", string(read(t, path)), prefix+addition)
	eq(t, "transcript hash", got.SHA256, hash([]byte(prefix+addition)))
	eq(t, "transcript file size", got.Bytes, len(prefix+addition))
	eq(t, "offset starts after previous bytes", got.OffsetStart, len(prefix))
	eq(t, "offset ends after appended bytes", got.OffsetEnd, len(prefix+addition))
}

// AC-8. The prepared prompt reaches the process verbatim, in stage order.
func testPrompt(t *testing.T) {
	raw := research(t, forSession(fixture(t, "structured-ok"), "a1"))
	f := fakeClaude(t, replay{stdout: raw})
	cmd, job := jobFixture(t, f, 1)
	prev := contract.FailureClassTransient
	job.Spec.Agent.Inputs.PreviousFailure = &prev
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
	checkOutcome(t, job, state.end, "")
	prompt := read(t, runFile(job, "prompt.md"))
	eq(t, "prompt stdin", string(f.call(t, 1, "stdin")), string(prompt))
	eq(t, "started prompt hash exists", state.record.PromptSHA256 != nil, true)
	eq(t, "started prompt hash", *state.record.PromptSHA256, hash(prompt))
	unread := string(prompt)
	for _, item := range []string{"# Stage execute", "Pinned role instruction.", job.Spec.Agent.Guidance,
		job.Spec.Agent.Task.BriefMD, job.Spec.Agent.Task.Acceptance[0].Text, "previous_failure", "transient"} {
		_, rest, found := strings.Cut(unread, item)
		eq(t, "ordered prompt fragment "+item, found, true)
		unread = rest
	}
}

func assertReaped(t *testing.T, f fakeCLI) {
	t.Helper()
	pid, err := strconv.Atoi(string(f.call(t, 1, "pid")))
	must(t, err)
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("fake process %d was not reaped, signal probe: %v", pid, err)
	}
}

// AC-9, L-4. The payload runs without a daemon watchdog or a real unit manager.
func testWatchdogs(t *testing.T) {
	t.Run("tool-heartbeats", testToolHeartbeatsStall)
	for _, data := range []struct {
		action string
		class  contract.FailureClass
	}{
		{"stall", contract.FailureClassStalled}, {"wall", contract.FailureClassBudgetExhausted}, {"exit_grace", ""},
	} {
		t.Run(data.action, func(t *testing.T) {
			input := replay{action: data.action, stderr: []byte("stderr is not a CLI event\n")}
			if data.action == "wall" {
				lines := bytes.Split(forSession(fixture(t, "structured-ok"), "a1"), []byte("\n"))
				input.stdout = append(bytes.Clone(lines[0]), '\n')
				input.heartbeat = append(bytes.Clone(lines[1]), '\n')
			}
			if data.action == "exit_grace" {
				input.stdout = research(t, forSession(fixture(t, "structured-ok"), "a1"))
			}
			f := fakeClaude(t, input)
			cmd, job := jobFixture(t, f, 1)
			job.Timeouts = contract.JobTimeouts{WallS: 3, StallS: 1, ExitGraceS: 1, StopGraceS: 1, ResumeMinS: 1}
			units := &unitFake{}
			_, state, cmd := runWorker(t, f, cmd, job, units)
			eq(t, "unit runtime backstop covers wall budget", units.spec.RuntimeMax >= 3*time.Second, true)
			eq(t, "watchdog cause", exitRecord(t, job).Watchdog, data.action)
			if data.action == "wall" {
				eq(t, "events continued before wall watchdog", bytes.Count(read(t, runFile(job, "inv-1.stdout")), []byte("\n")) > 1, true)
			}
			checkOutcome(t, job, state.end, data.class)
			f.count(t, 1)
			assertReaped(t, f)
			if data.action == "stall" {
				recoverStalled(t, f, cmd, job)
			}
		})
	}
	t.Run("unit-backstop", func(t *testing.T) {
		f := fakeClaude(t)
		cmd, job := jobFixture(t, f, 1)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{backstop: true})
		checkOutcome(t, job, state.end, contract.FailureClassBudgetExhausted)
		f.count(t, 0)
	})
}

// The fake's wall action repeats a line past both deadlines. This SDKToolProgressMessage
// is from the documented shape because the recorded tool-use turn has no heartbeat.
func testToolHeartbeatsStall(t *testing.T) {
	beat := forSession(fixture(t, "documented-tool-heartbeat"), "a1")
	f := fakeClaude(t, replay{action: "wall", heartbeat: beat})
	cmd, job := jobFixture(t, f, 1)
	job.Timeouts.WallS, job.Timeouts.StallS = 5, 1
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
	f.count(t, 1)
	assertReaped(t, f)
	got := read(t, runFile(job, "inv-1.stdout"))
	eq(t, "repeated tool heartbeats", bytes.Count(got, beat) > 1, true)
	eq(t, "watchdog before the wall budget", exitRecord(t, job).Watchdog, "stall")
	checkOutcome(t, job, state.end, contract.FailureClassStalled)
	if d := state.end.Failure.Detail; d == nil || !strings.Contains(*d, "Read") || !strings.Contains(*d, "30") {
		t.Error("stall detail must identify the running Read call and its 30 seconds of waiting")
	}
}

func recoverStalled(t *testing.T, f fakeCLI, cmd contract.CommandRecord, job contract.Job) {
	t.Helper()
	// Give a fresh collector the same on-disk evidence with no applied end.
	// X-38: the typed failure the payload left is collected, not replaced by
	// the restart.
	units := &unitFake{}
	units.view.State = "inactive"
	w, state, cmd := startWorker(t, f, cmd, job, units)
	must(t, w.Handle(f.testContext(t), cmd, 2))
	checkOutcome(t, job, state.end, contract.FailureClassStalled)
	eq(t, "restart drained previous unit", units.stops, 1)
	eq(t, "restart launched no unit", units.starts, 0)
	f.count(t, 1)
}
