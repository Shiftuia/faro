package step9_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/runnertest"
)

// claudeHook scripts the fake Claude CLI with the recorded captures under
// testdata/claude, each bound to the session its process is started with.
type claudeHook struct {
	f       fakeCLI
	planned int
}

func (c *claudeHook) Script(t *testing.T, turns ...runnertest.Behaviour) {
	t.Helper()
	for _, behaviour := range turns {
		c.planned++
		c.f.plan(t, c.planned, claudeTurn(t, behaviour))
	}
}

func (c *claudeHook) Calls(t *testing.T) int {
	t.Helper()
	calls, err := os.ReadDir(filepath.Join(c.f.root, "calls"))
	must(t, err)
	return len(calls)
}

func (c *claudeHook) TokenFile(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	path := filepath.Join(dir, "account.token")
	write(t, path, []byte("CLAUDE_CODE_OAUTH_TOKEN=step9-conformance-oauth-value\n"))
	return path
}

func claudeTurn(t *testing.T, behaviour runnertest.Behaviour) replay {
	t.Helper()
	const native = "{\"type\":\"native\"}\n"
	switch behaviour {
	case runnertest.Succeed:
		return replay{stdout: research(t, sessionBound(t, "structured-ok")), bindSession: true, transcript: native}
	case runnertest.Warn:
		return replay{stdout: research(t, sessionBound(t, "v1-seven-day-warning-ok")), bindSession: true, transcript: native}
	case runnertest.Auth:
		return replay{stdout: sessionBound(t, "auth-401"), bindSession: true, code: 1}
	case runnertest.Limit:
		return replay{stdout: sessionBound(t, "v1-five-hour-429"), bindSession: true, code: 1}
	case runnertest.Malformed:
		// The capture up to its terminal event: a truncated line among events, and no terminal event after it.
		raw := bytes.TrimSuffix(sessionBound(t, "malformed-midstream"), []byte("\n"))
		return replay{stdout: raw[:bytes.LastIndexByte(raw, '\n')+1], bindSession: true}
	case runnertest.Truncate:
		return replay{stdout: sessionBound(t, "truncated"), bindSession: true}
	case runnertest.Hang:
		first, _, _ := bytes.Cut(sessionBound(t, "structured-ok"), []byte("\n"))
		return replay{stdout: append(first, '\n'), bindSession: true, action: "stall"}
	}
	t.Fatalf("unknown behaviour %q", behaviour)
	return replay{}
}

// sessionBound is a capture whose recorded session the fake replaces with the
// one it was started with.
func sessionBound(t *testing.T, name string) []byte {
	t.Helper()
	raw := fixture(t, name)
	const key = `"session_id":"`
	at := bytes.Index(raw, []byte(key))
	if at < 0 {
		t.Fatalf("capture %s names no session", name)
	}
	rest := raw[at+len(key):]
	end := bytes.IndexByte(rest, '"')
	if end <= 0 {
		t.Fatalf("capture %s has an unterminated session", name)
	}
	return bytes.ReplaceAll(raw, rest[:end], []byte("__FARO_SESSION__"))
}

func TestClaudeCLIPassesTheRunnerSuite(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		runnertest.Run(t, livewait.Bound(t), func(t *testing.T) (worker.Runner, runnertest.CLI) {
			return claudecli.New(), &claudeHook{f: fakeClaude(t)}
		})
	})
}

func TestFakeRunnerPassesTheRunnerSuite(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		runnertest.Run(t, livewait.Bound(t), func(t *testing.T) (worker.Runner, runnertest.CLI) {
			fake := runnertest.NewFake(t)
			return fake, fake
		})
	})
}

// A job whose route names a cli the payload's registry has no runner for
// ends protocol_error, and no CLI process starts.
// INV-3
func TestJobWithoutItsRunnerStartsNoProcess(t *testing.T) {
	requireLinuxRunner(t)
	f := fakeClaude(t, replay{stdout: research(t, forSession(fixture(t, "structured-ok"), "a1"))})
	cmd, job := jobFixture(t, f, 1)
	units := &unitFake{}
	w, state, cmd := startWorkerWith(t, f, cmd, job, units, bind().process, map[contract.CLI]worker.Runner{})
	must(t, w.Handle(f.testContext(t), cmd, 1))
	f.count(t, 0)
	eq(t, "unit starts", units.starts, 1)
	checkOutcome(t, job, state.end, contract.FailureClassProtocolError)
	if d := state.end.Failure.Detail; d == nil || !strings.Contains(strings.ToLower(*d), "runner") {
		t.Error("worker did not explain the missing runner")
	}
	exit := exitRecord(t, job)
	if exit.Failure == nil || exit.Failure.Class != contract.FailureClassProtocolError || len(exit.Invocations) != 0 {
		t.Fatalf("exit.json = %+v, want protocol_error with no invocation", exit)
	}
}
