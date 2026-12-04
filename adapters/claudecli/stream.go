package claudecli

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// claudeStreamLineSkipped is the WARN message for a stream line this reading skipped: one it
// could not read as an event, or an event that may not decide anything about a session that is
// not its own. It carries only a reason, never the line's own bytes, which may hold anything.
const claudeStreamLineSkipped = "claude_stream_line_skipped"

// maxLineBytes bounds the line that is held to be read as one event: what the
// strict decoder takes, so a longer one is no event.
const maxLineBytes = decode.DefaultMaxMessageBytes

// Stream takes the CLI's standard output as it arrives: it hands the bytes on
// as they are, then reads each complete line as one event, and tells the
// watchdogs when the process last said something.
type Stream struct {
	// activity holds a token after an event that moves a deadline.
	activity chan struct{}
	// keep takes every byte before it is read.
	keep io.Writer

	mu sync.Mutex
	// line is the unfinished line, dropped once it is too long. It and reading are
	// the caller's again once the process has been waited for.
	line    []byte
	tooLong bool
	reading Reading
	// began is when the process started, heard when its last typed event arrived
	// and terminal when its first terminal one did.
	began    time.Time
	heard    time.Time
	terminal time.Time
}

var _ worker.Clock = (*Stream)(nil)

// NewStream returns a reader of session's stream, keeping every byte to keep.
func NewStream(session string, keep io.Writer) *Stream {
	return &Stream{
		activity: make(chan struct{}, 1),
		keep:     keep,
		reading: Reading{
			session: session, limits: map[string]window{}, usage: map[string]tokens{}, windowIndex: map[string]int{},
		},
	}
}

// Start sets the clocks of a process that is about to start.
func (s *Stream) Start(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.began, s.heard = now, now
}

func (s *Stream) Write(p []byte) (int, error) {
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

// Finish reads what the process left without ending its line. Nothing left
// after a final newline is no line; whitespace is one.
func (s *Stream) Finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.line) == 0 && !s.tooLong {
		return
	}
	s.take()
}

// hold adds to the unfinished line. One too long to hold is dropped for memory safety: nothing of
// it survives for take to read, so it is skipped exactly like any other line this reading cannot
// decode.
func (s *Stream) hold(part []byte) {
	if s.tooLong || len(s.line)+len(part) > maxLineBytes {
		s.tooLong, s.line = true, nil
		return
	}
	s.line = append(s.line, part...)
}

// take reads the line held so far, and starts the next.
func (s *Stream) take() {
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

// Deadline is when the next watchdog fires, and which: the wall budget, or
// sooner the silence before the terminal event or the grace after it.
func (s *Stream) Deadline(bounds worker.Limits) (time.Time, worker.Watchdog) {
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

// Activity is a token after every event that moves a deadline, for
// Supervise's own wait loop.
func (s *Stream) Activity() <-chan struct{} { return s.activity }

// Reading is this stream's reading of the process's events, once it has
// ended.
func (s *Stream) Reading() *Reading {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &s.reading
}

// Reading is what the events of one process said. Only typed members count: no
// text of the CLI or its model decides anything. A line that is refused adds
// nothing but the mark it leaves.
type Reading struct {
	session string
	// malformed marks a stream whose terminal event the strict decoder refused, or whose refused
	// line reads, the lenient way, as a result; foreign one with a result naming another session,
	// or naming none. Neither is ever read as a success. Every other unreadable or foreign line is
	// only skipped, with a warning: it decides nothing either way.
	malformed bool
	foreign   bool
	// confirmed marks that an event named this session: the CLI runs it.
	confirmed bool
	// results are the terminal events of this session.
	results []map[string]json.RawMessage
	// limits is the latest state of each usage window the CLI reported.
	limits map[string]window
	// warned are the windows it warned about, in the order it first did.
	warned []worker.Warning
	model  string
	// usage is each message's, as far as the stream showed it.
	usage map[string]tokens
	// windows is every usage window with a name the runner can keep verbatim:
	// last state per name, in first-seen order. windowIndex is each name's
	// position in windows.
	windows     []contract.LimitWindow
	windowIndex map[string]int
}

// window is the state of one usage window; reset is zero when the event named none.
type window struct {
	status string
	reset  int64
}

// line reads one line. typed reports an event of the protocol, which shows the
// process is alive, and terminal that it is the one that ends the turn. A
// line is read as an event at all only once the module's one strict decoder
// has accepted it whole: no non-JSON whitespace (plain ASCII JSON whitespace
// around it aside), no lone surrogate escape, no duplicate member at any
// depth, no overlong number, nothing but valid UTF-8. A blank line is a line
// like any other: the decoder refuses it too. A line the strict decoder
// refuses still forbids success when it reads, the lenient way, as a
// result, since a refused terminal event must never be mistaken for none at
// all; any other refused line is skipped, with a warning, and decides
// nothing. The same goes for an event naming another session's id, or none
// at all for a result: a result still forbids success, anything else is
// skipped. Neither path ever reads the line's own bytes into a log.
func (r *Reading) line(raw []byte) (typed, terminal bool) {
	if _, err := decode.Object(raw); err != nil {
		if lenientType(raw) == "result" {
			r.malformed = true
		} else {
			slog.Warn(claudeStreamLineSkipped, "reason", "refused")
		}
		return false, false
	}
	event := object(raw)
	kind := text(event["type"])
	if kind == "" {
		slog.Warn(claudeStreamLineSkipped, "reason", "no_type")
		return false, false
	}
	// Whatever its type, an event that names a session must name this one, and the
	// terminal one must name it.
	session, named := event["session_id"]
	if (named && text(session) != r.session) || (!named && kind == "result") {
		if kind != "result" {
			slog.Warn(claudeStreamLineSkipped, "reason", "foreign_session")
			return false, false
		}
		r.foreign = true
		return false, false
	}
	r.confirmed = r.confirmed || named
	switch kind {
	case "result":
		r.results = append(r.results, event)
		return true, true
	case "rate_limit_event":
		r.rateLimit(object(event["rate_limit_info"]))
	case "system":
		if text(event["subtype"]) == "init" {
			r.reportModel(text(event["model"]))
		}
	case "assistant":
		r.message(object(event["message"]))
	}
	return true, false
}

func (r *Reading) rateLimit(info map[string]json.RawMessage) {
	name := text(info["rateLimitType"])
	if name == "" {
		return
	}
	state := window{status: text(info["status"]), reset: unixSeconds(info["resetsAt"])}
	r.limits[name] = state
	if validLimitWindowName(name) {
		entry := contract.LimitWindow{Window: name, Status: limitWindowStatus(state.status), ResetsAt: limitWindowReset(state.reset)}
		if i, ok := r.windowIndex[name]; ok {
			r.windows[i] = entry
		} else {
			r.windowIndex[name] = len(r.windows)
			r.windows = append(r.windows, entry)
		}
	}
	if state.status != "allowed_warning" || state.reset == 0 {
		return
	}
	warning := worker.Warning{Window: name, ResetsAt: instant(state.reset)}
	for i := range r.warned {
		if r.warned[i].Window == name {
			r.warned[i] = warning
			return
		}
	}
	r.warned = append(r.warned, warning)
}

// validLimitWindowName reports a name the runner can keep verbatim: 1 to 64
// bytes, each a lowercase ASCII letter, digit or underscore.
func validLimitWindowName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		valid := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
		if !valid {
			return false
		}
	}
	return true
}

// limitWindowStatus reads a rate_limit_event status, nil for any value this
// build does not know.
func limitWindowStatus(status string) *contract.LimitWindowStatus {
	switch contract.LimitWindowStatus(status) {
	case contract.LimitWindowStatusAllowed, contract.LimitWindowStatusAllowedWarning, contract.LimitWindowStatusRejected:
		known := contract.LimitWindowStatus(status)
		return &known
	default:
		return nil
	}
}

// limitWindowReset turns a reset read as whole seconds into the contract's
// timestamp, nil for one the event named none.
func limitWindowReset(seconds int64) *contract.Timestamp {
	if seconds == 0 {
		return nil
	}
	at := instant(seconds)
	return &at
}

// LimitWindows are the usage windows this stream reported, each with its
// last state, in first-seen order; a name the runner could not keep
// verbatim is dropped.
func (r *Reading) LimitWindows() []contract.LimitWindow { return r.windows }

// Warnings are the usage windows the stream warned about, in the order it
// first did.
func (r *Reading) Warnings() []worker.Warning { return r.warned }

// Confirmed reports that an event named the session this reading was built
// for: the CLI showed that it ran it.
func (r *Reading) Confirmed() bool { return r.confirmed }

// HasTerminalEvent reports that the stream carried at least one event shaped
// like this session's terminal one, whether or not it is the one TerminalEvent
// accepts as deciding the turn.
func (r *Reading) HasTerminalEvent() bool { return len(r.results) > 0 }

// message takes the usage of an assistant message. One message arrives in several
// events, each with what it has used so far.
func (r *Reading) message(message map[string]json.RawMessage) {
	if model := text(message["model"]); model != "<synthetic>" {
		r.reportModel(model)
	}
	id := text(message["id"])
	used, ok := readTokens(message["usage"])
	if id == "" || !ok {
		return
	}
	r.usage[id] = r.usage[id].atLeast(used)
}

// reportModel keeps the first model the stream names that a record can hold.
func (r *Reading) reportModel(model string) {
	if r.model == "" && Printable(model, 64) && !strings.Contains(model, " ") {
		r.model = model
	}
}

// ModelKey is the first model the stream reported, nil when it named none.
func (r *Reading) ModelKey() *contract.Key {
	if r.model == "" {
		return nil
	}
	key := contract.Key(r.model)
	return &key
}

// terminalEvent is the event that decides how the turn ended: the only one of a
// stream in which every session named was this one.
func (r *Reading) terminalEvent() (map[string]json.RawMessage, bool) {
	if len(r.results) != 1 || r.foreign {
		return nil, false
	}
	return r.results[0], true
}

// tokens is the token usage of a turn or of one message.
type tokens struct {
	input, output, cacheRead, cacheWrite int
	reasoning                            *int
}

func readTokens(raw json.RawMessage) (tokens, bool) {
	usage := object(raw)
	ok := true
	count := func(raw json.RawMessage, required bool) int {
		if absent(raw) {
			ok = ok && !required
			return 0
		}
		n, err := strconv.Atoi(string(raw))
		ok = ok && err == nil && n >= 0
		return n
	}
	out := tokens{
		input:      count(usage["input_tokens"], true),
		output:     count(usage["output_tokens"], true),
		cacheRead:  count(usage["cache_read_input_tokens"], false),
		cacheWrite: count(usage["cache_creation_input_tokens"], false),
	}
	if thinking := object(usage["output_tokens_details"])["thinking_tokens"]; !absent(thinking) {
		n := count(thinking, false)
		out.reasoning = &n
	}
	return out, ok
}

// atLeast keeps of each count the larger of two reports of the same message.
func (t tokens) atLeast(other tokens) tokens {
	out := tokens{
		input:      max(t.input, other.input),
		output:     max(t.output, other.output),
		cacheRead:  max(t.cacheRead, other.cacheRead),
		cacheWrite: max(t.cacheWrite, other.cacheWrite),
		reasoning:  t.reasoning,
	}
	if other.reasoning != nil && (out.reasoning == nil || *other.reasoning > *out.reasoning) {
		out.reasoning = other.reasoning
	}
	return out
}

func (t tokens) plus(other tokens) tokens {
	add := func(a, b int) int {
		if a > math.MaxInt-b {
			return math.MaxInt
		}
		return a + b
	}
	out := tokens{
		input:      add(t.input, other.input),
		output:     add(t.output, other.output),
		cacheRead:  add(t.cacheRead, other.cacheRead),
		cacheWrite: add(t.cacheWrite, other.cacheWrite),
		reasoning:  t.reasoning,
	}
	if other.reasoning != nil {
		sum := *other.reasoning
		if out.reasoning != nil {
			sum = add(sum, *out.reasoning)
		}
		out.reasoning = &sum
	}
	return out
}

func (t tokens) usage(partial bool) contract.Usage {
	return contract.Usage{
		InputTokens: t.input, OutputTokens: t.output,
		CacheReadTokens: t.cacheRead, CacheWriteTokens: t.cacheWrite,
		ReasoningTokens: contract.UsageReasoningTokens(t.reasoning), Partial: partial,
	}
}

// Accounting is the usage of the process, and the cumulative cost its terminal
// event reports for the session, empty without one. The terminal event states the
// turn's usage; without it the messages seen so far are summed and the sum is
// marked partial. This session's one terminal event is evidence of what was spent
// even in a stream that decides nothing.
func (r *Reading) Accounting() (contract.Usage, string) {
	var total string
	if len(r.results) == 1 {
		event := r.results[0]
		total = string(event["total_cost_usd"])
		if used, ok := readTokens(event["usage"]); ok {
			return used.usage(false), total
		}
	}
	var sum tokens
	for _, used := range r.usage {
		sum = sum.plus(used)
	}
	return sum.usage(true), total
}

// lenientType reads a refused line's "type" member the lenient way, encoding/json alone, only to
// tell a refused result from everything else: a refused result still forbids success, and nothing
// else about a refused line's bytes is ever read.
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

func absent(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// Printable reports a string of 1 to limit bytes without control characters.
func Printable(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r < ' ' || (r >= 0x7f && r <= 0x9f)
	})
}

// lastSecond is the last instant a timestamp can name.
var lastSecond = time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC).Unix()

// unixSeconds reads an instant stated as whole seconds, zero for anything else.
func unixSeconds(raw json.RawMessage) int64 {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n <= 0 || n > lastSecond {
		return 0
	}
	return n
}

func instant(seconds int64) contract.Timestamp {
	return contract.Timestamp(time.Unix(seconds, 0).UTC().Format(time.RFC3339))
}
