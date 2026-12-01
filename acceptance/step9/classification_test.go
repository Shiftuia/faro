package step9_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

type fixtureCase struct {
	name, sid string
	code      int
	class     contract.FailureClass
	terminal  bool
	body      bool
	status    int
	reset     int64
	warning   int64
}

// AC-1, AC-2. Only typed fields can prove success or a retryable failure.
// INV-3
func testFixtures(t *testing.T) {
	rows := []fixtureCase{
		{name: "structured-ok", sid: "a1", terminal: true, body: true},
		{name: "resume-ok", sid: "a1", terminal: true, body: true},
		{name: "tool-use-ok", sid: "a1", terminal: true, body: true},
		{name: "impossible-schema-ok", sid: "b1", terminal: true, body: true, warning: 1796263200},
		{name: "killed", sid: "a1", code: 137, class: contract.FailureClassProtocolError},
		{name: "truncated", sid: "a1", class: contract.FailureClassProtocolError},
		{name: "sigterm", sid: "a7", code: 143, class: contract.FailureClassProtocolError},
		{name: "sigint", sid: "a8", terminal: true, class: contract.FailureClassProtocolError},
		{name: "malformed-midstream", sid: "a1", class: contract.FailureClassProtocolError},
		{name: "auth-401", sid: "a9", code: 1, terminal: true, class: contract.FailureClassAuth, status: 401},
		{name: "v1-five-hour-429", sid: "b2", code: 1, terminal: true, class: contract.FailureClassLimit, status: 429, reset: 1794188400},
		{name: "v1-auth-403-cloudflare", sid: "b3", code: 1, terminal: true, class: contract.FailureClassAuth, status: 403},
		{name: "v1-org-disabled-403", sid: "b4", code: 1, terminal: true, class: contract.FailureClassAuth, status: 403},
		{name: "v1-seven-day-warning-ok", sid: "b5", terminal: true, warning: 1793844000},
		{name: "bad-schema", code: 1, class: contract.FailureClassProtocolError},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			input := replay{code: row.code}
			if row.name == "bad-schema" {
				input.stderr = read(t, "../../testdata/claude/bad-schema.stderr")
			} else {
				input.stdout = fixture(t, row.name)
			}
			checkFixture(t, row, input)
		})
	}
	t.Run("warning-with-structured-output", func(t *testing.T) {
		raw := changeResult(t, fixture(t, "v1-seven-day-warning-ok"), func(event map[string]json.RawMessage) {
			event["structured_output"] = example[json.RawMessage](t, "result.research.done")
		})
		checkFixture(t, fixtureCase{sid: "b5", terminal: true, body: true, warning: 1793844000}, replay{stdout: raw})
	})
	t.Run("typed-reset-with-conflicting-text", testTypedReset)
	t.Run("unknown-terminal-shapes", testUnknownShapes)
	t.Run("valid-result-with-failing-exit-and-unfamiliar-subtype", func(t *testing.T) {
		raw := changeResult(t, fixture(t, "structured-ok"), func(event map[string]json.RawMessage) {
			event["subtype"] = json.RawMessage(`"future_success_label"`)
		})
		checkFixture(t, fixtureCase{sid: "a1", code: 1, terminal: true, body: true}, replay{stdout: raw, code: 1})
	})
}

func checkFixture(t *testing.T, row fixtureCase, input replay) {
	t.Helper()
	f := fakeClaude(t, input)
	in := invocation(t, f)
	if row.sid != "" {
		in.Job.Spec.Agent.Session.SessionID = "00000000-0000-4000-8000-0000000000" + row.sid
	}
	if row.name == "resume-ok" {
		in.Job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeResume
	}
	got, err := bind().run(f.testContext(t), in, "claude", "subscription")
	must(t, err)
	f.count(t, 1)
	eq(t, "exit code", got.ExitCode, row.code)
	eq(t, "stdout", string(got.Stdout), string(input.stdout))
	eq(t, "stderr", string(got.Stderr), string(input.stderr))
	eq(t, "structured candidate exists", got.Result != nil, row.body)
	if row.class == "" {
		eq(t, "terminal result event", got.TerminalEvent, row.terminal)
		eq(t, "unexpected failure", got.Failure == nil, true)
	} else {
		if got.Failure == nil {
			t.Fatalf("missing typed %s failure", row.class)
		}
		eq(t, "failure class", got.Failure.Class, row.class)
		if row.terminal {
			eq(t, "terminal result event", got.TerminalEvent, true)
		}
		if row.status > 0 {
			eq(t, "HTTP status exists", got.Failure.HTTPStatus != nil, true)
			eq(t, "HTTP status", *got.Failure.HTTPStatus, row.status)
		}
		checkReset(t, got.Failure.ResetsAt, row.reset)
	}
	if row.body {
		changeResult(t, input.stdout, func(event map[string]json.RawMessage) {
			var body map[string]any
			must(t, json.Unmarshal(event["structured_output"], &body))
			eq(t, "structured body", string(encode(t, got.Result.Body)), string(encode(t, body)))
		})
	}
	checkReset(t, got.sevenDayReset, row.warning)
	if row.name == "killed" {
		eq(t, "partial usage", got.Usage.Partial, true)
		eq(t, "partial input tokens", got.Usage.InputTokens, 2)
		eq(t, "partial output tokens", got.Usage.OutputTokens, 8)
		eq(t, "partial cache read tokens", got.Usage.CacheReadTokens, 13445)
		eq(t, "partial cache creation tokens", got.Usage.CacheWriteTokens, 6388)
	}
	if row.name == "resume-ok" {
		eq(t, "resume selector", flag(t, f.argv(t, 1), "--resume"), in.Job.Spec.Agent.Session.SessionID)
		eq(t, "turn input tokens", got.Usage.InputTokens, 4)
		eq(t, "turn output tokens", got.Usage.OutputTokens, 74)
	}
}

func checkReset(t *testing.T, got *contract.Timestamp, seconds int64) {
	t.Helper()
	eq(t, "typed reset is present", got != nil, seconds != 0)
	if seconds != 0 {
		at, err := time.Parse(time.RFC3339Nano, string(*got))
		must(t, err)
		eq(t, "typed reset (Unix seconds)", at.Unix(), seconds)
	}
}

func testTypedReset(t *testing.T) {
	raw := fixture(t, "v1-five-hour-429")
	changed := bytes.ReplaceAll(raw, []byte("1794188400"), []byte("1794192000"))
	checkFixture(t, fixtureCase{sid: "b2", code: 1, class: contract.FailureClassLimit, status: 429, reset: 1794192000}, replay{stdout: changed, code: 1})
}

func testUnknownShapes(t *testing.T) {
	for _, name := range []string{"missing-is-error", "unknown-api-error", "text-only-429", "wrong-session"} {
		t.Run(name, func(t *testing.T) {
			base := "structured-ok"
			if name == "text-only-429" {
				base = "v1-five-hour-429"
			}
			raw := changeResult(t, fixture(t, base), func(event map[string]json.RawMessage) {
				switch name {
				case "missing-is-error":
					delete(event, "is_error")
				case "unknown-api-error":
					event["is_error"] = json.RawMessage("true")
					event["api_error_status"] = json.RawMessage("418")
					event["terminal_reason"] = json.RawMessage(`"api_error"`)
				case "wrong-session":
					event["session_id"] = json.RawMessage(`"00000000-0000-4000-8000-0000000000a2"`)
				}
			})
			sid := "a1"
			if name == "text-only-429" {
				raw = bytes.ReplaceAll(raw, []byte(`"resetsAt"`), []byte(`"unrecognizedReset"`))
				sid = "b2"
			}
			checkFixture(t, fixtureCase{sid: sid, class: contract.FailureClassProtocolError}, replay{stdout: raw})
		})
	}
}

func changeResult(t *testing.T, raw []byte, change func(map[string]json.RawMessage)) []byte {
	t.Helper()
	lines := bytes.Split(raw, []byte("\n"))
	for i, line := range lines {
		var event map[string]json.RawMessage
		if json.Unmarshal(line, &event) != nil || string(event["type"]) != `"result"` {
			continue
		}
		change(event)
		lines[i] = encode(t, event)
		return bytes.Join(lines, []byte("\n"))
	}
	t.Fatal("fixture has no result event")
	return nil
}

func invocation(t *testing.T, f fakeCLI) worker.Invocation {
	t.Helper()
	_, job := jobFixture(t, f, 1)
	must(t, os.MkdirAll(string(job.Paths.Workspace), 0700))
	must(t, os.MkdirAll(filepath.Join(string(job.Paths.RunDir), "cli"), 0700))
	return worker.Invocation{
		Job:   job,
		Env:   map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
		Stdin: []byte("Fixture prompt on stdin.\n"),
	}
}

// AC-7. Runner selection and credential policy must reject independently.
func testRunnerIdentity(t *testing.T) {
	for _, row := range []struct{ name, runner, mode string }{
		{"supported", "claude", "subscription"},
		{"credential-mode-as-runner", "subscription", "subscription"},
		{"runner-as-credential-mode", "claude", "claude"},
	} {
		t.Run(row.name, func(t *testing.T) {
			input := withSession(fixture(t, "structured-ok"), "a1", "__FARO_SESSION__")
			f := fakeClaude(t, replay{stdout: input, bindSession: true})
			in := invocation(t, f)
			in.Job.Spec.Agent.Session.SessionID = ""
			got, err := bind().run(f.testContext(t), in, row.runner, row.mode)
			if errors.Is(err, errRunnerUnavailable) {
				t.Fatal(err)
			}
			if row.name != "supported" {
				if err == nil && (got.Failure == nil || got.Failure.Class != contract.FailureClassProtocolError) {
					t.Fatal("unsupported runner or credential mode was accepted")
				}
				f.count(t, 0)
				return
			}
			must(t, err)
			f.count(t, 1)
			args := f.argv(t, 1)
			eq(t, "structured candidate accepted", got.Result != nil && got.Failure == nil, true)
			eq(t, "resume handle issued", got.session != nil && *got.session != "", true)
			eq(t, "issued handle used at launch", flag(t, args, "--session-id"), *got.session)
			eq(t, "output mode", flag(t, args, "--output-format"), "stream-json")
			eq(t, "verbose", slices.Contains(args, "--verbose"), true)
			eq(t, "config directory", string(f.call(t, 1, "home")), filepath.Join(string(in.Job.Paths.RunDir), "cli"))
			eq(t, "cwd", string(f.call(t, 1, "cwd")), filepath.Clean(string(in.Job.Paths.Workspace)))
			eq(t, "prompt on stdin", string(f.call(t, 1, "stdin")), string(in.Stdin))
			schema := parseObject(t, []byte(flag(t, args, "--json-schema")))
			wire := parseObject(t, read(t, "../../contracts/wire/result.research.v1.json"))
			eq(t, "native schema is the research wire", string(encode(t, schema)), string(encode(t, wire)))
			if slices.Contains(args, "--resume") {
				t.Fatal("fresh launch also used --resume")
			}
		})
	}
}
