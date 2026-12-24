package runnertest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// fakeTokenKey is the one line the fake's own token file holds,
// "<fakeTokenKey>=<value>".
const fakeTokenKey = "FARO_FAKE_RUNNER_TOKEN"

// fakeScript is a POSIX sh child process, written fresh under each Fake's own
// root: it speaks the fake protocol fakeReading reads, through a real
// process. It depends on nothing of its environment: every external command
// it runs is named by an absolute path, so a turn with no Env or Inherit
// still starts it.
const fakeScript = `#!/bin/sh
set -eu
dir="${0%/*}"
n=1
while ! /bin/mkdir "$dir/calls/$n" 2>/dev/null; do
    n=$((n + 1))
    [ "$n" -le 100000 ] || exit 97
done
session="$1"
home="$2"
behaviour="$(/bin/cat "$dir/plan/$n/behaviour")"
printf 'SESSION %s\n' "$session"
case "$behaviour" in
    succeed)
        printf 'USAGE 7 11\n'
        printf 'RESULT done\n'
        (umask 077 && printf 'faro fake transcript line\n' >>"$home/$session.transcript")
        ;;
    warn)
        printf 'WARN seven_day 9999999999\n'
        printf 'USAGE 7 11\n'
        printf 'RESULT done\n'
        (umask 077 && printf 'faro fake transcript line\n' >>"$home/$session.transcript")
        ;;
    auth)
        printf 'FAIL auth 401\n'
        ;;
    limit)
        printf 'LIMIT five_hour rejected 9999999999\n'
        printf 'FAIL limit 429\n'
        ;;
    malformed)
        printf 'NOT-A-REAL-EVENT\n'
        ;;
    truncate)
        printf 'USAGE 2 3\n'
        ;;
    hang)
        exec /bin/sleep 600
        ;;
    *)
        exit 98
        ;;
esac
exit 0
`

// Fake is a worker.Runner and a CLI that speaks its own line protocol
// through a real process, written fresh under t.TempDir(): it passes the
// conformance suite exactly as a production Runner adapter does.
// Construction starts no process.
type Fake struct {
	root   string
	script string

	mu      sync.Mutex
	planned int
}

var _ worker.Runner = (*Fake)(nil)
var _ CLI = (*Fake)(nil)

// NewFake returns a fresh Fake, its own script written under t.TempDir().
func NewFake(t *testing.T) *Fake {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"calls", "plan"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(root, "fake-runner")
	if err := fakebin.Write(script, []byte(fakeScript), 0o700); err != nil {
		t.Fatal(err)
	}
	return &Fake{root: root, script: script}
}

// Script makes the Fake's next planned process behave as given, one each, in
// the order Turn's processes start.
func (f *Fake) Script(t *testing.T, turns ...Behaviour) {
	t.Helper()
	for _, behaviour := range turns {
		f.mu.Lock()
		f.planned++
		n := f.planned
		f.mu.Unlock()
		dir := filepath.Join(f.root, "plan", strconv.Itoa(n))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "behaviour"), []byte(behaviour), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Calls is how many turn processes have started.
func (f *Fake) Calls(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// NamesOwnSessions is false: the fake's CLI runs the session its caller names.
func (f *Fake) NamesOwnSessions() bool { return false }

// TokenFile is a fresh, valid, owner-only token file of the fake's account.
func (f *Fake) TokenFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "account.token")
	if err := os.WriteFile(path, []byte(fakeTokenKey+"=fake-runner-token-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Secrets validates and reads the fake's own account token file: an
// existing owner-only 0600 regular file, never a symlink, holding exactly
// one <fakeTokenKey>=<value> line.
func (f *Fake) Secrets(path string) ([]worker.Secret, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("runnertest: token_file %s does not exist", path)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("runnertest: token_file %s is not a regular file", path)
	}
	if info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("runnertest: token_file %s must be mode 0600", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("runnertest: token_file %s cannot be read", path)
	}
	content := strings.TrimSuffix(string(raw), "\n")
	key, value, ok := strings.Cut(content, "=")
	if !ok || key != fakeTokenKey || value == "" {
		return nil, fmt.Errorf("runnertest: token_file %s must hold %s=<value>", path, fakeTokenKey)
	}
	return []worker.Secret{{Name: fakeTokenKey, Value: value}}, nil
}

// Transcript reads the record ref points at as it is now, keeping the
// offsets of what the run appended; nil when it is not the session's own
// record under the run's own CLI directory, or cannot be read any more.
func (f *Fake) Transcript(job contract.Job, ref contract.TranscriptRef, session string) *contract.TranscriptRef {
	agent := job.Spec.Agent
	if agent == nil || session == "" {
		return nil
	}
	home := filepath.Join(string(job.Paths.RunDir), "cli")
	if string(ref.Path) != fakeTranscriptPath(home, session) {
		return nil
	}
	now := fakeTranscriptRef(home, session, int64(ref.OffsetEnd))
	if now != nil {
		now.OffsetStart, now.OffsetEnd = ref.OffsetStart, ref.OffsetEnd
	}
	return now
}

// Turn plans in's CLI process, or says why it will not start one. Refused
// before any process starts.
func (f *Fake) Turn(in worker.Invocation) (worker.Turn, error) {
	agent := in.Job.Spec.Agent
	if agent == nil {
		return nil, fmt.Errorf("runnertest: %w: a %s job has no agent", worker.ErrRefused, in.Job.Kind)
	}
	if agent.OutputMode != contract.OutputModeNative {
		return nil, fmt.Errorf("runnertest: %w: unsupported output mode %q", worker.ErrRefused, agent.OutputMode)
	}
	if len(agent.McpServers) > 0 {
		return nil, fmt.Errorf("runnertest: %w: the fake gives a turn no MCP servers", worker.ErrRefused)
	}
	home := filepath.Join(string(in.Job.Paths.RunDir), "cli")
	workspace := filepath.Clean(string(in.Job.Paths.TurnDir()))
	session := agent.Session.SessionID
	var sessionFallback bool
	switch agent.Session.Mode {
	case contract.AgentSpecSessionModeNew:
		if session == "" {
			handle, err := fakeHandle()
			if err != nil {
				return nil, fmt.Errorf("runnertest: %w", err)
			}
			session = handle
		}
	case contract.AgentSpecSessionModeResume:
		if in.Job.Attempt > 1 && !fakeHasTranscript(home, session) {
			handle, err := fakeHandle()
			if err != nil {
				return nil, fmt.Errorf("runnertest: %w", err)
			}
			session, sessionFallback = handle, true
		}
	default:
		return nil, fmt.Errorf("runnertest: %w: unknown session mode %q", worker.ErrRefused, agent.Session.Mode)
	}
	return &fakeTurn{
		script: f.script, session: session, home: home, workspace: workspace,
		sessionFallback: sessionFallback,
		output:          agent.Result.ID,
		limits:          fakeLimits(in),
		stdin:           in.Stdin, stdout: in.Stdout, stderr: in.Stderr,
		transcriptBefore: fakeTranscriptSize(fakeTranscriptPath(home, session)),
	}, nil
}

// fakeLimits is the watchdogs of one turn, from the job's own timeouts.
func fakeLimits(in worker.Invocation) worker.Limits {
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	timeouts := in.Job.Timeouts
	limits := worker.Limits{
		Wall:      in.Wall,
		Stall:     seconds(timeouts.StallS),
		ExitGrace: seconds(timeouts.ExitGraceS),
		StopGrace: seconds(timeouts.StopGraceS),
	}
	if limits.Wall <= 0 {
		limits.Wall = seconds(timeouts.WallS)
	}
	return limits
}

// fakeTurn is one CLI process the Fake has planned for an invocation.
type fakeTurn struct {
	script           string
	session          string
	home, workspace  string
	sessionFallback  bool
	output           contract.OutputContract
	limits           worker.Limits
	stdin            []byte
	stdout, stderr   io.Writer
	transcriptBefore int64
}

var _ worker.Turn = (*fakeTurn)(nil)

func (t *fakeTurn) Command() []string { return []string{t.script, t.session, t.home} }
func (t *fakeTurn) Env() []string     { return nil }
func (t *fakeTurn) Inherit() []string { return nil }
func (t *fakeTurn) Workspace() string { return t.workspace }

// Mounts is empty: the fake's token is read by value, never kept in a home the CLI refreshes.
func (t *fakeTurn) Mounts() []string { return nil }

// Run sets cmd's stdin, stdout, stderr, process group and WaitDelay,
// supervises it under the job's watchdogs, and reads the fake protocol into
// a typed result.
func (t *fakeTurn) Run(ctx context.Context, cmd *exec.Cmd) (worker.InvocationResult, error) {
	var stdoutBuf, stderrBuf bytes.Buffer
	keepOut, keepErr := t.stdout, t.stderr
	if keepOut == nil {
		keepOut = &stdoutBuf
	}
	if keepErr == nil {
		keepErr = &stderrBuf
	}
	events := newFakeStream(t.session, keepOut)
	cmd.Stdin = bytes.NewReader(t.stdin)
	cmd.Stdout, cmd.Stderr = events, keepErr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = t.limits.ExitGrace
	fired, err := worker.Supervise(ctx, cmd, events, t.limits)
	if err != nil {
		return worker.InvocationResult{Watchdog: fired}, fmt.Errorf("runnertest: %w", err)
	}
	events.Finish()

	read := events.Reading()
	out := worker.InvocationResult{
		Stdout: stdoutBuf.Bytes(), Stderr: stderrBuf.Bytes(),
		ExitCode: worker.ExitCode(cmd.ProcessState), TerminalEvent: read.terminalSeen,
		Warnings: read.warnings, LimitWindows: read.limitWindows, Watchdog: fired,
	}
	if t.sessionFallback {
		fallback := contract.InvocationSessionFallbackSessionMissing
		out.SessionFallback = &fallback
	}
	out.Result, out.Failure = read.outcome(t.output, fired, out.ExitCode, ctx.Err() != nil)
	if read.confirmed {
		session := t.session
		out.SessionID = &session
		out.Transcript = fakeTranscriptRef(t.home, t.session, t.transcriptBefore)
	}
	out.Usage = read.usage()
	return out, nil
}

func fakeTranscriptPath(home, session string) string {
	return filepath.Join(home, session+".transcript")
}

func fakeTranscriptSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

func fakeHasTranscript(home, session string) bool {
	info, err := os.Lstat(fakeTranscriptPath(home, session))
	return err == nil && info.Mode().IsRegular()
}

// fakeTranscriptRef points at the fake's own transcript as it is now, whole,
// with the bytes added since it was before bytes long; nil for anything else
// but a regular file beneath home that has not shrunk.
func fakeTranscriptRef(home, session string, before int64) *contract.TranscriptRef {
	path := fakeTranscriptPath(home, session)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < before {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(raw)
	return &contract.TranscriptRef{
		Path: contract.AbsPath(path), SHA256: contract.SHA256(hex.EncodeToString(sum[:])),
		Bytes: len(raw), OffsetStart: int(before), OffsetEnd: len(raw),
	}
}

// fakeHandle issues a session handle that identifies nothing of faro's.
func fakeHandle() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("runnertest: session handle: %w", err)
	}
	return fmt.Sprintf("fake-%x", b[:]), nil
}
