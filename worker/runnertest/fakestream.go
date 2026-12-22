package runnertest

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// fakeStream reads the fake CLI's own line protocol from its standard output
// as it arrives, keeping every byte to keep and telling the watchdogs when
// the process last said something. It is the fake runner's whole analogue of
// a real CLI's stream-json reader.
type fakeStream struct {
	activity chan struct{}
	keep     io.Writer

	mu       sync.Mutex
	line     []byte
	reading  fakeReading
	began    time.Time
	heard    time.Time
	terminal time.Time
}

var _ worker.Clock = (*fakeStream)(nil)

func newFakeStream(session string, keep io.Writer) *fakeStream {
	return &fakeStream{activity: make(chan struct{}, 1), keep: keep, reading: fakeReading{session: session}}
}

func (s *fakeStream) Start(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.began, s.heard = now, now
}

func (s *fakeStream) Write(p []byte) (int, error) {
	if n, err := s.keep.Write(p); err != nil {
		return n, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for rest := p; ; {
		n := bytes.IndexByte(rest, '\n')
		if n < 0 {
			s.line = append(s.line, rest...)
			return len(p), nil
		}
		s.line = append(s.line, rest[:n]...)
		s.take()
		rest = rest[n+1:]
	}
}

func (s *fakeStream) Finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.line) > 0 {
		s.take()
	}
}

func (s *fakeStream) take() {
	typed, terminal := s.reading.line(s.line)
	s.line = s.line[:0]
	if !typed {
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

func (s *fakeStream) Deadline(bounds worker.Limits) (time.Time, worker.Watchdog) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, cause := s.began.Add(bounds.Wall), worker.WatchdogWall
	next, other := s.heard.Add(bounds.Stall), worker.WatchdogStall
	if !s.terminal.IsZero() {
		next, other = s.terminal.Add(bounds.ExitGrace), worker.WatchdogExitGrace
	}
	if next.Before(at) {
		return next, other
	}
	return at, cause
}

func (s *fakeStream) Activity() <-chan struct{} { return s.activity }

func (s *fakeStream) Reading() *fakeReading {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &s.reading
}

// fakeReading is what the fake CLI's own lines said, in Faro's words: a
// session name, usage, a warned or rejected window, and the terminal
// success or failure. A line this protocol does not recognize is malformed,
// exactly as a real CLI's stream would be.
type fakeReading struct {
	session      string
	confirmed    bool
	malformed    bool
	terminalSeen bool
	resultStatus string
	failClass    contract.FailureClass
	httpStatus   *int
	usageInput   int
	usageOutput  int
	limitWindows []contract.LimitWindow
	warnings     []worker.Warning
}

// line reads one line of the fake protocol. typed reports a recognized line,
// and terminal that it is the one that ends the turn.
func (r *fakeReading) line(raw []byte) (typed, terminal bool) {
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		r.malformed = true
		return false, false
	}
	switch fields[0] {
	case "SESSION":
		if len(fields) != 2 || fields[1] != r.session {
			r.malformed = true
			return false, false
		}
		r.confirmed = true
		return true, false
	case "USAGE":
		input, output, ok := twoInts(fields[1:])
		if !ok {
			r.malformed = true
			return false, false
		}
		r.usageInput, r.usageOutput = input, output
		return true, false
	case "WARN":
		if len(fields) != 3 {
			r.malformed = true
			return false, false
		}
		resets, ok := resetTimestamp(fields[2])
		if !ok {
			r.malformed = true
			return false, false
		}
		r.warnings = append(r.warnings, worker.Warning{Window: fields[1], ResetsAt: *resets})
		status := contract.LimitWindowStatusAllowedWarning
		r.limitWindows = append(r.limitWindows, contract.LimitWindow{Window: fields[1], Status: &status, ResetsAt: resets})
		return true, false
	case "LIMIT":
		if len(fields) != 4 {
			r.malformed = true
			return false, false
		}
		resets, ok := resetTimestamp(fields[3])
		if !ok {
			r.malformed = true
			return false, false
		}
		status := contract.LimitWindowStatus(fields[2])
		r.limitWindows = append(r.limitWindows, contract.LimitWindow{Window: fields[1], Status: &status, ResetsAt: resets})
		return true, false
	case "RESULT":
		if len(fields) != 2 {
			r.malformed = true
			return false, false
		}
		r.resultStatus, r.terminalSeen = fields[1], true
		return true, true
	case "FAIL":
		if len(fields) != 3 {
			r.malformed = true
			return false, false
		}
		status, err := strconv.Atoi(fields[2])
		if err != nil {
			r.malformed = true
			return false, false
		}
		r.failClass, r.httpStatus, r.terminalSeen = contract.FailureClass(fields[1]), &status, true
		return true, true
	default:
		r.malformed = true
		return false, false
	}
}

func twoInts(fields []string) (a, b int, ok bool) {
	if len(fields) != 2 {
		return 0, 0, false
	}
	x, errX := strconv.Atoi(fields[0])
	y, errY := strconv.Atoi(fields[1])
	return x, y, errX == nil && errY == nil
}

func resetTimestamp(field string) (*contract.Timestamp, bool) {
	seconds, err := strconv.ParseInt(field, 10, 64)
	if err != nil {
		return nil, false
	}
	at := contract.Timestamp(time.Unix(seconds, 0).UTC().Format(time.RFC3339))
	return &at, true
}

// outcome is the fake protocol's analogue of a real CLI's typed
// classification: only its own terminal fields, or a fired watchdog, ever
// decide it.
func (r *fakeReading) outcome(
	output contract.OutputContract, fired worker.Watchdog, exit int, interrupted bool,
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	if r.terminalSeen && !r.malformed {
		if r.failClass != "" {
			failed := fakeFailure(r.failClass, exit)
			failed.HTTPStatus = r.httpStatus
			if r.failClass == contract.FailureClassLimit {
				failed.ResetsAt = r.rejectedReset()
			}
			return nil, failed
		}
		return &contract.EventPayloadStageRunEndedResult{
			Schema: output,
			Body:   map[string]any{"status": r.resultStatus}, RoutingKey: contract.StageOutcome(r.resultStatus),
		}, nil
	}
	switch fired {
	case worker.WatchdogStall:
		return nil, fakeFailure(contract.FailureClassStalled, exit)
	case worker.WatchdogWall:
		return nil, fakeFailure(contract.FailureClassBudgetExhausted, exit)
	case worker.WatchdogExitGrace, "":
		if interrupted {
			return nil, nil
		}
	}
	return nil, fakeFailure(contract.FailureClassProtocolError, exit)
}

func fakeFailure(class contract.FailureClass, exit int) *contract.EventPayloadStageRunEndedFailure {
	code := contract.Int64(exit)
	detail := "fake CLI " + string(class) + ", exit " + strconv.Itoa(exit)
	return &contract.EventPayloadStageRunEndedFailure{
		Detail: &detail,
		Class:  class, ExitCode: &code, ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{},
	}
}

// rejectedReset is the reset of this reading's rejected window, nil without
// one.
func (r *fakeReading) rejectedReset() *contract.Timestamp {
	for _, w := range r.limitWindows {
		if w.Status != nil && *w.Status == contract.LimitWindowStatusRejected {
			return w.ResetsAt
		}
	}
	return nil
}

// usage is this reading's accumulated token usage, partial unless a terminal
// line was reached.
func (r *fakeReading) usage() contract.Usage {
	return contract.Usage{InputTokens: r.usageInput, OutputTokens: r.usageOutput, Partial: !r.terminalSeen}
}
