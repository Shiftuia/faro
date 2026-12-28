package worker

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract/decode"
)

// RuntimeEnv names all a CLI child takes from the host: what a program needs to run, and nothing
// that can carry a credential, choose an account or choose a provider. It is the Inherit of every
// Runner adapter's turn; an adapter whose account is a home directory sets HOME itself.
var RuntimeEnv = []string{
	"HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "PATH", "SHELL", "TERM", "TMPDIR", "TZ", "USER",
}

// InvocationLimits are the watchdogs of the process in's turn runs: the job's own timeouts, and
// the wall budget in has left, or the job's whole one.
func InvocationLimits(in Invocation) Limits {
	seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
	t := in.Job.Timeouts
	limits := Limits{Wall: in.Wall, Stall: seconds(t.StallS), ExitGrace: seconds(t.ExitGraceS), StopGrace: seconds(t.StopGraceS)}
	if limits.Wall <= 0 {
		limits.Wall = seconds(t.WallS)
	}
	return limits
}

// CLIStream is a CLI adapter's reading of one process's standard output: it takes the bytes, tells
// the watchdogs when the turn last moved on, and reads what is left of the last line at the end.
type CLIStream interface {
	io.Writer
	Clock
	Finish()
}

// CLIRun is one CLI process to run: what it reads, where its streams go and its watchdogs.
type CLIRun struct {
	Stdin []byte
	// Stdout and Stderr, when non-nil, take the process's streams as they arrive instead of the
	// result keeping them.
	Stdout, Stderr io.Writer
	Limits         Limits
}

// RunCLI sets cmd's stdin, stdout, stderr, process group and WaitDelay, supervises it under
// run.Limits and returns what the process left: its streams when run named no destination, its
// exit status and the watchdog that fired. open builds the adapter's stream over the destination
// of the process's standard output; the adapter reads its events from it afterwards. An error
// means there is no finished process to report on, and the result then names only the watchdog,
// so that a container host can end its container. cmd's path, args, env and dir are the host's to
// set, before RunCLI is called.
func RunCLI(ctx context.Context, cmd *exec.Cmd, run CLIRun, open func(keep io.Writer) CLIStream) (InvocationResult, error) {
	var stdoutBuf, stderrBuf bytes.Buffer
	keepOut, keepErr := run.Stdout, run.Stderr
	if keepOut == nil {
		keepOut = &stdoutBuf
	}
	if keepErr == nil {
		keepErr = &stderrBuf
	}
	events := open(keepOut)
	said := NewLineTail(keepErr, func(line []byte) bool { return len(bytes.TrimSpace(line)) > 0 })
	cmd.Stdin = bytes.NewReader(run.Stdin)
	cmd.Stdout, cmd.Stderr = events, said
	// The CLI leads its own process group, so that what it starts ends with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// How long the streams may stay open after the process has gone.
	cmd.WaitDelay = run.Limits.ExitGrace
	fired, err := Supervise(ctx, cmd, events, run.Limits)
	if err != nil {
		return InvocationResult{Watchdog: fired}, err
	}
	events.Finish()
	return InvocationResult{
		Stdout: stdoutBuf.Bytes(), Stderr: stderrBuf.Bytes(), ExitCode: ExitCode(cmd.ProcessState), Watchdog: fired,
		StderrLine: string(said.Last()),
	}, nil
}

// maxTailLineBytes bounds the line a LineTail holds: a longer one is log noise.
const maxTailLineBytes = 16 << 10

// LineTail passes a stream on to keep, unchanged, and holds the last line match accepts, so that a
// stream is read once, in bounded memory, whatever size it grows to.
type LineTail struct {
	keep  io.Writer
	match func(line []byte) bool

	mu            sync.Mutex
	partial, last []byte
	tooLong       bool
}

var _ io.Writer = (*LineTail)(nil)

// NewLineTail returns a tail keeping every byte to keep.
func NewLineTail(keep io.Writer, match func(line []byte) bool) *LineTail {
	return &LineTail{keep: keep, match: match}
}

func (t *LineTail) Write(p []byte) (int, error) {
	n, err := t.keep.Write(p)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range p[:n] {
		if b == '\n' {
			if !t.tooLong && t.match(t.partial) {
				t.last = append(t.last[:0], t.partial...)
			}
			t.partial, t.tooLong = t.partial[:0], false
			continue
		}
		if len(t.partial) >= maxTailLineBytes {
			t.tooLong = true
			continue
		}
		t.partial = append(t.partial, b)
	}
	return n, err
}

// Last is the last line match accepted, a line the stream never ended included; nil without one.
func (t *LineTail) Last() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.tooLong && len(t.partial) > 0 && t.match(t.partial) {
		return bytes.Clone(t.partial)
	}
	return bytes.Clone(t.last)
}

// maxLineBytes bounds the line held to be read as one event: what the strict decoder takes, so a
// longer one is no event.
const maxLineBytes = decode.DefaultMaxMessageBytes

// LineStream is the CLIStream of a CLI that writes one JSON event per line: it hands the bytes on
// as they are, reads each complete line through read, and tells the watchdogs when the turn last
// moved on and when it ended.
type LineStream struct {
	activity chan struct{}
	keep     io.Writer
	read     func(line []byte) (progress, terminal bool)

	mu      sync.Mutex
	line    []byte
	tooLong bool
	// began is when the process started, heard when its last event of progress arrived and
	// terminal when its first terminal one did.
	began, heard, terminal time.Time
}

var _ CLIStream = (*LineStream)(nil)

// NewLineStream returns a stream keeping every byte to keep. read takes one line at a time, under
// the stream's lock, and reports whether the turn moved on (an event of the protocol, other than
// one that only says the process is alive) and whether that event ends the turn. A line too long
// to hold is read as the empty line.
func NewLineStream(keep io.Writer, read func(line []byte) (progress, terminal bool)) *LineStream {
	return &LineStream{activity: make(chan struct{}, 1), keep: keep, read: read}
}

// Start sets the clocks of a process that is about to start.
func (s *LineStream) Start(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.began, s.heard = now, now
}

func (s *LineStream) Write(p []byte) (int, error) {
	// Bytes that could not be kept are not read either.
	if n, err := s.keep.Write(p); err != nil {
		return n, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for rest := p; ; {
		n := bytes.IndexByte(rest, '\n')
		if n < 0 {
			s.hold(rest)
			return len(p), nil
		}
		s.hold(rest[:n])
		s.take()
		rest = rest[n+1:]
	}
}

// Finish reads what the process left without ending its line. Nothing left after a final newline
// is no line; whitespace is one.
func (s *LineStream) Finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.line) == 0 && !s.tooLong {
		return
	}
	s.take()
}

// hold adds to the unfinished line. One too long to hold is dropped for memory safety: nothing of
// it survives for take to read, so it is skipped like any line the reading cannot decode.
func (s *LineStream) hold(part []byte) {
	if s.tooLong || len(s.line)+len(part) > maxLineBytes {
		s.tooLong, s.line = true, nil
		return
	}
	s.line = append(s.line, part...)
}

// take reads the line held so far, and starts the next.
func (s *LineStream) take() {
	progress, terminal := s.read(s.line)
	s.line, s.tooLong = s.line[:0], false
	if !progress {
		return
	}
	s.heard = time.Now()
	if terminal && s.terminal.IsZero() {
		s.terminal = s.heard
	}
	select {
	case s.activity <- struct{}{}:
	default:
	}
}

// Deadline is when the next watchdog fires, and which: the wall budget, or sooner the silence
// before the terminal event or the grace after it.
func (s *LineStream) Deadline(bounds Limits) (time.Time, Watchdog) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, cause := s.began.Add(bounds.Wall), WatchdogWall
	next, other := s.heard.Add(bounds.Stall), WatchdogStall
	if !s.terminal.IsZero() {
		next, other = s.terminal.Add(bounds.ExitGrace), WatchdogExitGrace
	}
	if next.Before(at) {
		return next, other
	}
	return at, cause
}

// Activity is a token after every event that moves a deadline, for Supervise's own wait loop.
func (s *LineStream) Activity() <-chan struct{} { return s.activity }
