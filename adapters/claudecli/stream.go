package claudecli

import (
	"encoding/json"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// claudeStreamLineSkipped is the WARN message for a stream line this reading skipped: one it
// could not read as an event, or an event that may not decide anything about a session that is
// not its own. It carries only a reason, never the line's own bytes, which may hold anything.
const claudeStreamLineSkipped = "claude_stream_line_skipped"

// newReading returns an empty reading of session's stream.
func newReading(session string) *Reading {
	return &Reading{session: session, limits: map[string]window{}, usage: map[string]tokens{}, windowIndex: map[string]int{}}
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
	// waits are the tool calls the CLI sent heartbeats for.
	waits waits
	// needsAuth are the MCP servers the CLI reported it could not use without signing in again.
	needsAuth []string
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

// line reads one line. progress reports an event of the protocol that shows the
// turn moved on, and terminal that it is the one that ends the turn. A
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
// skipped. Neither path ever reads the line's own bytes into a log. A tool
// call's heartbeat is no progress: the CLI sends one for as long as the call
// runs, hung or not.
func (r *Reading) line(raw []byte) (progress, terminal bool) {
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
			r.reportServers(event["mcp_servers"])
		}
	case "assistant":
		r.message(object(event["message"]))
	case "user":
		r.waits.finish(object(event["message"]))
	case "tool_progress":
		if string(event["heartbeat"]) == "true" {
			r.waits.beat(event)
			return false, false
		}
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
	if decode.IsQuotaName(name) {
		entry := contract.LimitWindow{
			Window: name, Status: limitWindowStatus(state.status), ResetsAt: limitWindowReset(state.reset),
			UsedPct: usedPct(info["utilization"], object(info["unifiedWindows"])[name]),
		}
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

// usedPct is the share of a window used in percent, rounded to one decimal: 100 times the event's own utilization,
// else its unifiedWindows entry's. nil when the CLI gave neither or a value no share can be (negative, over 1000%).
func usedPct(own json.RawMessage, unified json.RawMessage) *contract.Decimal {
	raw := own
	if absent(raw) {
		raw = object(unified)["utilization"]
	}
	if absent(raw) {
		return nil
	}
	var share float64
	if json.Unmarshal(raw, &share) != nil || share < 0 || share > maxUtilization {
		return nil
	}
	pct := contract.Decimal(strconv.FormatFloat(math.Round(share*1000)/10, 'f', -1, 64))
	return &pct
}

// maxUtilization is the largest share the contract's used_pct holds (1000 %), as a fraction.
const maxUtilization = 10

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

// reportServers keeps the servers the init event names as needing a sign-in.
func (r *Reading) reportServers(raw json.RawMessage) {
	var servers []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if json.Unmarshal(raw, &servers) != nil {
		return
	}
	for _, s := range servers {
		if s.Status == "needs-auth" {
			r.needsAuth = append(r.needsAuth, s.Name)
		}
	}
}

// reportModel keeps the first model the stream names that a record can hold.
func (r *Reading) reportModel(model string) {
	if r.model == "" && worker.Printable(model, 64) && !strings.Contains(model, " ") {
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

// terminalEvent is the event that decides how the process ended: the last result
// of a stream in which every session named was this one, trailing empty results
// aside. A turn that handed work to the background and resumed ends in more than
// one. The CLI may then emit empty results after the real one (task 4331), which
// decide nothing and are logged; a stream of empty results only is decided by its
// last, which carries no output.
func (r *Reading) terminalEvent() (map[string]json.RawMessage, bool) {
	if len(r.results) == 0 || r.foreign {
		return nil, false
	}
	decided := r.decidingResult()
	if decided < 0 {
		return r.results[len(r.results)-1], true
	}
	for range len(r.results) - 1 - decided {
		slog.Warn(claudeStreamLineSkipped, "reason", "empty_trailing_result")
	}
	return r.results[decided], true
}

// decidingResult is the index of the last result that is not an empty one, -1
// when every result is empty.
func (r *Reading) decidingResult() int {
	decided := len(r.results) - 1
	for decided >= 0 && emptyResult(r.results[decided]) {
		decided--
	}
	return decided
}

// emptyResult reports a clean success that did no turn, states no text and carries
// no structured output: the CLI's bookkeeping after the turn's real result. An
// error result with the same bare fields is a failure and decides the turn.
func emptyResult(event map[string]json.RawMessage) bool {
	reason := event["terminal_reason"]
	clean := string(event["is_error"]) == "false" && absent(event["api_error_status"]) &&
		(absent(reason) || text(reason) == "completed")
	return clean && string(event["num_turns"]) == "0" && text(event["result"]) == "" && absent(event["structured_output"])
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
// marked partial. This session's last terminal event is evidence of what was spent
// even in a stream that decides nothing.
func (r *Reading) Accounting() (contract.Usage, string) {
	var total string
	if len(r.results) > 0 {
		// The cost is the session's running total, so the last result with output states it all;
		// an empty trailing one may omit or zero it.
		costed := r.decidingResult()
		if costed < 0 {
			costed = len(r.results) - 1
		}
		total = string(r.results[costed]["total_cost_usd"])
		event := r.results[len(r.results)-1]
		// A result's usage covers one turn, so with several only the messages sum to the process.
		if used, ok := readTokens(event["usage"]); ok && len(r.results) == 1 {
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
