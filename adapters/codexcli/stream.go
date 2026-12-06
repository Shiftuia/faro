package codexcli

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// codexStreamLineSkipped is the WARN message for a stream line this reading skipped. It carries
// only a reason, never the line's own bytes, which may hold anything.
const codexStreamLineSkipped = "codex_stream_line_skipped"

// maxLineBytes bounds the line held to be read as one event: what the strict decoder takes.
const maxLineBytes = decode.DefaultMaxMessageBytes

// stream takes the CLI's standard output as it arrives: it hands the bytes on as they are, reads
// each complete line as one event, and tells the watchdogs when the process last said something.
type stream struct {
	activity chan struct{}
	keep     io.Writer

	mu      sync.Mutex
	line    []byte
	tooLong bool
	reading reading
	// began is when the process started, heard when its last typed event arrived and terminal
	// when its first terminal one did.
	began, heard, terminal time.Time
}

var _ worker.Clock = (*stream)(nil)

func newStream(thread string, keep io.Writer) *stream {
	return &stream{activity: make(chan struct{}, 1), keep: keep, reading: reading{want: thread}}
}

func (s *stream) Start(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.began, s.heard = now, now
}

func (s *stream) Write(p []byte) (int, error) {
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

// finish reads what the process left without ending its line.
func (s *stream) finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.line) > 0 || s.tooLong {
		s.take()
	}
}

// hold adds to the unfinished line; one too long to hold is dropped, and skipped like any line
// this reading cannot decode.
func (s *stream) hold(part []byte) {
	if s.tooLong || len(s.line)+len(part) > maxLineBytes {
		s.tooLong, s.line = true, nil
		return
	}
	s.line = append(s.line, part...)
}

func (s *stream) take() {
	typed, terminal := s.reading.line(s.line)
	s.line, s.tooLong = s.line[:0], false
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

// Deadline is when the next watchdog fires, and which: the wall budget, or sooner the silence
// before the terminal event or the grace after it.
func (s *stream) Deadline(bounds worker.Limits) (time.Time, worker.Watchdog) {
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

func (s *stream) Activity() <-chan struct{} { return s.activity }

// result is the reading once the process has ended.
func (s *stream) result() *reading {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &s.reading
}

// reading is what the events of one process said. Only typed members count: a message is read by
// classify alone, and only the terminal failure's.
type reading struct {
	// want is the thread a resume must run, empty for a fresh turn.
	want string
	// thread is the thread the first thread.started named; confirmed marks that it did, so the CLI
	// shows that it runs it. foreign marks a second thread or one other than want, malformed a
	// terminal event the strict decoder refused: neither is ever read as a success.
	thread             string
	confirmed, foreign bool
	malformed          bool
	terminals          []terminalEvent
	lastMessage        string
	hasMessage         bool
}

// terminalEvent is a turn.completed or turn.failed event.
type terminalEvent struct {
	completed bool
	usage     json.RawMessage
	message   string
}

// line reads one line. typed reports an event of the protocol, which shows the process is alive,
// and terminal that it ends the turn. A line is an event only once the module's strict decoder has
// accepted it whole; a refused line that reads, the lenient way, as a terminal event still forbids
// success, since a refused terminal event must never be mistaken for none at all.
func (r *reading) line(raw []byte) (typed, terminal bool) {
	if _, err := decode.Object(raw); err != nil {
		switch lenientType(raw) {
		case "turn.completed", "turn.failed":
			r.malformed = true
		default:
			slog.Warn(codexStreamLineSkipped, "reason", "refused")
		}
		return false, false
	}
	event := object(raw)
	switch kind := text(event["type"]); kind {
	case "":
		slog.Warn(codexStreamLineSkipped, "reason", "no_type")
		return false, false
	case "thread.started":
		r.started(text(event["thread_id"]))
	case "item.completed":
		item := object(event["item"])
		if text(item["type"]) == "agent_message" {
			r.lastMessage, r.hasMessage = text(item["text"]), true
		}
	case "turn.completed":
		r.terminals = append(r.terminals, terminalEvent{completed: true, usage: event["usage"]})
		return true, true
	case "turn.failed":
		r.terminals = append(r.terminals, terminalEvent{message: text(object(event["error"])["message"])})
		return true, true
	}
	return true, false
}

func (r *reading) started(thread string) {
	switch {
	case !validThread(thread) || (r.want != "" && thread != r.want) || (r.confirmed && thread != r.thread):
		r.foreign = true
	case !r.confirmed:
		r.thread, r.confirmed = thread, true
	}
}

// terminalEvent is the event that decides how the turn ended: the one of a stream whose every
// thread was this turn's and that ended once.
func (r *reading) terminalEvent() (terminalEvent, bool) {
	if len(r.terminals) != 1 || r.foreign || r.malformed || !r.confirmed {
		return terminalEvent{}, false
	}
	return r.terminals[0], true
}

// accounting is the usage of the process: the terminal event states it, and without one nothing
// is known of the turn, so the zero sum is marked partial.
func (r *reading) accounting() contract.Usage {
	if len(r.terminals) == 1 && r.terminals[0].completed {
		if used, ok := readUsage(r.terminals[0].usage); ok {
			return used
		}
	}
	return contract.Usage{Partial: true}
}

// readUsage reads a turn.completed usage. The CLI counts cached input inside input_tokens; faro
// records it apart, as cache reads. The cost is unknown, never 0: a subscription turn bills none.
func readUsage(raw json.RawMessage) (contract.Usage, bool) {
	fields := object(raw)
	ok := true
	count := func(name string, required bool) int {
		value, present := fields[name]
		if !present || string(value) == "null" {
			ok = ok && !required
			return 0
		}
		n, err := strconv.Atoi(string(value))
		ok = ok && err == nil && n >= 0
		return n
	}
	input, cached, output := count("input_tokens", true), count("cached_input_tokens", false), count("output_tokens", true)
	out := contract.Usage{InputTokens: max(input-cached, 0), CacheReadTokens: cached, OutputTokens: output}
	if _, present := fields["reasoning_output_tokens"]; present {
		n := count("reasoning_output_tokens", false)
		out.ReasoningTokens = contract.UsageReasoningTokens(&n)
	}
	return out, ok
}

// lenientType reads a refused line's "type" member the lenient way, only to tell a refused
// terminal event from everything else.
func lenientType(raw []byte) string {
	var probe struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return ""
	}
	return probe.Type
}

// object reads a JSON object by its members' exact names, nil for anything else.
func object(raw []byte) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// text reads a JSON string, empty for anything else.
func text(raw json.RawMessage) string {
	var out string
	if json.Unmarshal(raw, &out) != nil {
		return ""
	}
	return out
}
